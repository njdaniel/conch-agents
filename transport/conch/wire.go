package conch

import (
	"bytes"
	"encoding/json"
	"io"
	"time"

	"github.com/njdaniel/conch-agents/core"
)

// The parts of Conch's JSON that this library uses. Conch's documentation and
// fixtures are the contract. Fields that aren't here are ignored. A pointer is a
// field that must be there: without it the answer is refused, not guessed at.

// maxDepth is far deeper than anything this library reads.
const maxDepth = 16

// flatten replaces each value nested deeper than that with a zero, in place.
// Conch passes on payloads of any depth, and encoding/json refuses a whole
// answer because of one, so a single message could block its channel.
func flatten(b []byte) []byte {
	out, depth, inString := b[:0], 0, false
	for i := 0; i < len(b); i++ {
		c := b[i]
		wasDeep := depth > maxDepth
		switch {
		case inString && c == '\\' && i+1 < len(b):
			if !wasDeep {
				out = append(out, c)
			}
			i++
			c = b[i]
		case c == '"':
			inString = !inString
		case inString:
		case c == '{' || c == '[':
			if depth++; depth == maxDepth+1 {
				out = append(out, '0')
			}
		case c == '}' || c == ']':
			depth--
		}
		if !wasDeep && depth <= maxDepth {
			out = append(out, c)
		}
	}
	return out
}

// decode reads one object.
func decode(body []byte, out any) error {
	if json.Unmarshal(flatten(body), out) != nil {
		return fail(core.TransportBadResponse)
	}
	return nil
}

// decodeList reads an object that holds a list, and gives each item to f as it
// is read. A hostile answer can hold millions of tiny items, which would take
// far more memory than the answer itself. next is the object's next_after.
func decodeList[T any](body []byte, name string, f func(T) error) (next int64, err error) {
	bad := fail(core.TransportBadResponse)
	d := json.NewDecoder(bytes.NewReader(flatten(body)))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return 0, bad
	}
	found := false
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return 0, bad
		}
		switch key {
		case name:
			if t, err := d.Token(); found || err != nil || t != json.Delim('[') {
				return 0, bad
			}
			found = true
			for d.More() {
				var item T
				if d.Decode(&item) != nil {
					return 0, bad
				}
				if err := f(item); err != nil {
					return 0, err
				}
			}
			if _, err := d.Token(); err != nil {
				return 0, bad
			}
		case "next_after":
			if d.Decode(&next) != nil {
				return 0, bad
			}
		default:
			var ignored json.RawMessage
			if d.Decode(&ignored) != nil {
				return 0, bad
			}
		}
	}
	if _, err := d.Token(); err != nil || !found {
		return 0, bad
	}
	if _, err := d.Token(); err != io.EOF {
		return 0, bad
	}
	return next, nil
}

type wireError struct {
	Code string `json:"code"`
}

type wireWhoAmI struct {
	ID    *int64          `json:"id"`
	Kind  *string         `json:"kind"`
	Name  *string         `json:"name"`
	Class string          `json:"identity_class"`
	Guest json.RawMessage `json:"guest"`
}

func (w wireWhoAmI) principal() (core.Principal, error) {
	if w.ID == nil || *w.ID <= 0 || w.Kind == nil || w.Name == nil || *w.Name == "" {
		return core.Principal{}, fail(core.TransportBadResponse)
	}
	kind, err := core.ParseKind(*w.Kind)
	if err != nil {
		return core.Principal{}, fail(core.TransportBadResponse)
	}
	return core.Principal{ID: *w.ID, Kind: kind, Name: *w.Name, Guest: w.Class == "guest" || present(w.Guest)}, nil
}

type wireChannel struct {
	ID   *int64  `json:"id"`
	Name *string `json:"name"`
}

// findChannel returns the id of the channel with a name, or noChannel.
func findChannel(body []byte, name string) (int64, error) {
	bad := fail(core.TransportBadResponse)
	var found int64
	_, err := decodeList(body, "channels", func(c wireChannel) error {
		if c.ID == nil || *c.ID <= 0 || c.Name == nil || *c.Name == "" {
			return bad
		}
		if *c.Name == name {
			if found != 0 {
				return bad // names are unique
			}
			found = *c.ID
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	// As a part of an address, these two would lead to another route.
	if found == 0 || name == "." || name == ".." {
		return 0, noChannel
	}
	return found, nil
}

type wireMember struct {
	ID           *int64          `json:"principal_id"`
	Kind         string          `json:"kind"`
	Name         string          `json:"name"`
	HistoryAfter int64           `json:"history_after"`
	Guest        json.RawMessage `json:"guest"`
}

func readMembers(body []byte) ([]core.Principal, error) {
	seen := map[int64]bool{}
	out := []core.Principal{}
	_, err := decodeList(body, "members", func(m wireMember) error {
		if m.ID == nil || *m.ID <= 0 || seen[*m.ID] || m.HistoryAfter < 0 {
			return fail(core.TransportBadResponse)
		}
		seen[*m.ID] = true
		p := core.Principal{ID: *m.ID, Name: m.Name, Guest: present(m.Guest)}
		// Conch may leave the kind out. That one, and a kind we don't know, stay
		// zero, which counts as neither a person nor an agent.
		p.Kind, _ = core.ParseKind(m.Kind)
		if m.HistoryAfter > 0 {
			p.HistoryAfter = &m.HistoryAfter
		}
		out = append(out, p)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

type wireMessages struct {
	list []wireMessage
	next int64 // where the next page starts, or zero
}

func readMessages(body []byte, limit int) (w wireMessages, err error) {
	w.next, err = decodeList(body, "messages", func(m wireMessage) error {
		if len(w.list) == limit {
			return fail(core.TransportBadResponse)
		}
		w.list = append(w.list, m)
		return nil
	})
	if err == nil && w.next < 0 {
		err = fail(core.TransportBadResponse)
	}
	if err != nil {
		return wireMessages{}, err
	}
	return w, nil
}

const messageSchema = "conch.message.v2"

type wireMessage struct {
	Schema       string          `json:"schema"`
	ID           *int64          `json:"id"`
	ChannelID    *int64          `json:"channel_id"`
	AuthorID     *int64          `json:"author_id"`
	CreatedAt    *time.Time      `json:"created_at"`
	Body         *string         `json:"body"`
	ThreadRootID int64           `json:"thread_root_id"`
	EditedAt     time.Time       `json:"edited_at"`
	Removed      bool            `json:"removed"`
	Audience     json.RawMessage `json:"audience"`
}

// event converts a message in s's channel. The author has only an id. If the
// audience is of a kind that this library doesn't know, so has the event.
func (m wireMessage) event(s core.Scope) (core.Event, error) {
	bad := fail(core.TransportBadResponse)
	if m.Schema != messageSchema || m.ID == nil || *m.ID <= 0 || m.ChannelID == nil || *m.ChannelID <= 0 {
		return core.Event{}, bad
	}
	if *m.ChannelID != s.ChannelID {
		return core.Event{}, fail(core.TransportScopeChanged)
	}
	if m.AuthorID == nil || *m.AuthorID <= 0 || m.CreatedAt == nil || m.CreatedAt.IsZero() || m.Body == nil ||
		m.ThreadRootID < 0 || m.ThreadRootID >= *m.ID {
		return core.Event{}, bad
	}
	audience, known, err := parseAudience(m.Audience, *m.AuthorID)
	if err != nil {
		return core.Event{}, err
	}
	if !known {
		return core.Event{ID: *m.ID}, nil
	}
	s.Audience = audience
	return core.Event{
		ID: *m.ID, Scope: s, Author: core.Principal{ID: *m.AuthorID}, CreatedAt: *m.CreatedAt, Text: *m.Body,
		ThreadRootID: m.ThreadRootID, EditedAt: m.EditedAt, Removed: m.Removed,
	}, nil
}

// parseAudience takes only a missing audience for the whole channel. known is
// false for a kind that Conch has added since.
func parseAudience(raw json.RawMessage, author int64) (a core.Audience, known bool, err error) {
	if len(raw) == 0 {
		return core.ChannelAudience, true, nil
	}
	bad := fail(core.TransportBadResponse)
	var w struct {
		Kind         string  `json:"kind"`
		NetID        int64   `json:"net_id"`
		PrincipalIDs []int64 `json:"principal_ids"`
	}
	if json.Unmarshal(raw, &w) != nil || w.Kind == "" { // also for null
		return "", false, bad
	}
	switch w.Kind {
	case "net":
		if w.PrincipalIDs != nil {
			return "", false, bad
		}
		a, err = core.NetAudience(w.NetID)
	case "principals":
		includesAuthor := false
		for _, id := range w.PrincipalIDs {
			includesAuthor = includesAuthor || id == author
		}
		if !includesAuthor || w.NetID != 0 {
			return "", false, bad
		}
		a, err = core.WhisperAudience(w.PrincipalIDs...)
	default:
		return "", false, nil
	}
	if err != nil {
		return "", false, bad
	}
	return a, true, nil
}

type wirePost struct {
	Body         string `json:"body"`
	ThreadRootID int64  `json:"thread_root_id"`
}

type wirePosted struct {
	Message *wireMessage `json:"message"`
}

func present(raw json.RawMessage) bool { return len(raw) > 0 && !bytes.Equal(raw, []byte("null")) }
