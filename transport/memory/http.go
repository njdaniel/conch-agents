package memory

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/njdaniel/conch-agents/core"
)

// Token returns a credential for ServeHTTP. Revoke ends it.
func (s *Server) Token(principalID int64) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.principal(principalID)
	return fmt.Sprintf("memory-%d-%d", p.id, p.credential)
}

// ServeHTTP answers the routes of Conch's REST API that this library uses, so
// that a client for a real Conch can be tested without one. Of the faults, only
// Outage and LoseReplies apply here.
//
// Like Conch, and unlike the Transport that Connect returns, it posts a reply
// to whoever Conch would, even if that isn't the audience of the message being
// answered. Checking that is the client's part.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	mux := http.NewServeMux()
	for pattern, handle := range map[string]func(*request) (any, error){
		"GET /v1/whoami":                       (*request).whoAmI,
		"GET /v1/channels":                     (*request).channels,
		"GET /v1/channels/{channel}/members":   (*request).members,
		"GET /v2/channels/{channel}/messages":  (*request).messages,
		"POST /v2/channels/{channel}/messages": (*request).post,
	} {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { s.answer(w, r, handle) })
	}
	mux.ServeHTTP(w, r)
}

type request struct {
	*http.Request
	s    *Server // locked
	me   *principal
	body []byte
}

func (s *Server) answer(w http.ResponseWriter, r *http.Request, handle func(*request) (any, error)) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPost))
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, wireRefusal{"request_too_large"})
		return
	}
	out, lost, err := s.handle(r, body, handle)
	var te *core.TransportError
	switch {
	case lost == core.TransportTimeout:
		<-r.Context().Done()
	case lost == core.TransportUnavailable:
		panic(http.ErrAbortHandler)
	case lost == core.TransportBadResponse:
		_, _ = io.WriteString(w, "{")
	case errors.As(err, &te):
		status := map[core.TransportErrorKind]int{
			core.TransportUnavailable: 503, core.TransportUnauthorized: 401, core.TransportForbidden: 403,
			core.TransportNotFound: 404, core.TransportRejected: 400, core.TransportRateLimited: 429,
		}[te.Kind]
		if te.RetryAfter > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int(te.RetryAfter/time.Second)))
		}
		code := te.Kind.String()
		if err == noChannel {
			code = "channel_not_found"
		} else if te.Kind == core.TransportNotFound {
			code = "thread_not_found" // the only other thing that this can look for
		}
		writeJSON(w, status, wireRefusal{code})
	case r.Method == http.MethodPost:
		writeJSON(w, http.StatusCreated, out)
	default:
		writeJSON(w, http.StatusOK, out)
	}
}

func (s *Server) handle(r *http.Request, body []byte, handle func(*request) (any, error)) (out any, lost core.TransportErrorKind, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.faults[Outage] {
		return nil, 0, refuse(core.TransportUnavailable)
	}
	for _, p := range s.principals {
		if r.Header.Get("Authorization") == fmt.Sprintf("Bearer memory-%d-%d", p.id, p.credential) {
			out, err = handle(&request{r, s, p, body})
			if err == nil && r.Method == http.MethodPost {
				lost = s.lostReply
			}
			return out, lost, err
		}
	}
	return nil, 0, refuse(core.TransportUnauthorized)
}

var noChannel = refuse(core.TransportNotFound)

// channel finds a channel by name, as Conch does. A stranger gets the same
// answer as for a missing one.
func (r *request) channel() (*channel, error) {
	ch := r.s.named(r.PathValue("channel"))
	if ch == nil || ch.members[r.me.id] == nil {
		return nil, noChannel
	}
	return ch, nil
}

func (r *request) whoAmI() (any, error) {
	return struct {
		ID    int64      `json:"id"`
		Kind  string     `json:"kind"`
		Name  string     `json:"name"`
		Guest *wireGuest `json:"guest,omitempty"`
	}{r.me.id, r.me.kind.String(), r.me.name, guestOf(r.me)}, nil
}

func (r *request) channels() (any, error) {
	type item struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	list := []item{}
	for _, ch := range r.s.channels {
		if ch.members[r.me.id] != nil {
			list = append(list, item{ch.id, ch.name})
		}
	}
	return map[string]any{"channels": list}, nil
}

func (r *request) members() (any, error) {
	ch, err := r.channel()
	if err != nil {
		return nil, err
	}
	if err := r.s.allow(r.me, ch, readCapability, "read"); err != nil {
		return nil, err
	}
	type item struct {
		ID           int64      `json:"principal_id"`
		Name         string     `json:"name"`
		Kind         string     `json:"kind"`
		HistoryAfter int64      `json:"history_after,omitempty"`
		Guest        *wireGuest `json:"guest,omitempty"`
	}
	list := []item{}
	for _, p := range r.s.principals {
		if m := ch.members[p.id]; m != nil {
			it := item{ID: p.id, Name: p.name, Kind: p.kind.String(), Guest: guestOf(p)}
			if m.historyAfter != nil {
				it.HistoryAfter = *m.historyAfter
			}
			list = append(list, it)
		}
	}
	return map[string]any{"members": list}, nil
}

func (r *request) messages() (any, error) {
	ch, err := r.channel()
	if err != nil {
		return nil, err
	}
	if err := r.s.allow(r.me, ch, readCapability, "read"); err != nil {
		return nil, err
	}
	q := r.URL.Query()
	number := func(name string, missing int64) int64 {
		if q.Get(name) == "" {
			return missing
		}
		n, err := strconv.ParseInt(q.Get(name), 10, 64)
		if err != nil {
			return -1
		}
		return n
	}
	after, limit := number("after", 0), number("limit", 50)
	desc := q.Get("order") == "desc"
	if after < 0 || limit < 1 || limit > pageSize || desc && q.Has("after") {
		return nil, refuse(core.TransportRejected)
	}
	list, next := []wireMessage{}, int64(0)
	for i := range r.s.messages {
		m := r.s.messages[i]
		if desc {
			m = r.s.messages[len(r.s.messages)-1-i]
		}
		if m.channel != ch || !visible(r.me, m) || m.id <= after {
			continue
		}
		if int64(len(list)) == limit {
			if !desc {
				next = list[limit-1].ID
			}
			break
		}
		list = append(list, r.s.wire(m))
	}
	out := map[string]any{"messages": list}
	if next != 0 {
		out["next_after"] = next
	}
	return out, nil
}

// post accepts only a reply, because the library sends nothing else.
func (r *request) post() (any, error) {
	ch, err := r.channel()
	if err != nil {
		return nil, err
	}
	var in struct {
		Body string `json:"body"`
		Root int64  `json:"thread_root_id"`
	}
	d := json.NewDecoder(strings.NewReader(string(r.body)))
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || in.Root <= 0 {
		return nil, refuse(core.TransportRejected)
	}
	id, err := r.s.reply(r.me, ch, in.Root, "", in.Body)
	if err != nil {
		return nil, err
	}
	return map[string]any{"message": r.s.wire(at(r.s.messages, id))}, nil
}

type wireRefusal struct {
	Code string `json:"code"`
}

type wireGuest struct {
	Handle string `json:"handle"`
}

func guestOf(p *principal) *wireGuest {
	if !p.guest {
		return nil
	}
	return &wireGuest{p.name}
}

type wireAudience struct {
	Kind string  `json:"kind"`
	Net  int64   `json:"net_id,omitempty"`
	IDs  []int64 `json:"principal_ids,omitempty"`
}

type wireMessage struct {
	Schema    string        `json:"schema"`
	ID        int64         `json:"id"`
	ChannelID int64         `json:"channel_id"`
	AuthorID  int64         `json:"author_id"`
	CreatedAt time.Time     `json:"created_at"`
	Body      string        `json:"body"`
	Root      int64         `json:"thread_root_id,omitempty"`
	EditedAt  *time.Time    `json:"edited_at,omitempty"`
	Removed   bool          `json:"removed,omitempty"`
	Audience  *wireAudience `json:"audience,omitempty"`
}

func (s *Server) wire(m *message) wireMessage {
	out := wireMessage{Schema: "conch.message.v2", ID: m.id, ChannelID: m.channel.id, AuthorID: m.author,
		CreatedAt: m.createdAt, Body: m.text, Root: m.root, Removed: m.removed}
	if !m.editedAt.IsZero() {
		out.EditedAt = &m.editedAt
	}
	switch kind, ids := parts(m.audience); kind {
	case "net":
		out.Audience = &wireAudience{Kind: "net", Net: ids[0]}
	case "whisper":
		out.Audience = &wireAudience{Kind: "principals", IDs: ids}
	}
	return out
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
