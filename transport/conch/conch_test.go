package conch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/internal/conchsrc"
	"github.com/njdaniel/conch-agents/secret"
	"github.com/njdaniel/conch-agents/transport/memory"
	"github.com/njdaniel/conch-agents/transport/transporttest"
)

func token(t *testing.T, value string) secret.Secret {
	t.Helper()
	t.Setenv("CONCH_TEST_TOKEN", value)
	s, err := secret.FromEnv("CONCH_TEST_TOKEN")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func connect(t *testing.T, server, tok string) *Client {
	t.Helper()
	c, err := New(Config{Server: server, Token: token(t, tok), Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// overHTTP is the in-memory Conch behind its REST API, under a path.
type overHTTP struct {
	*memory.Server
	t   *testing.T
	url string
}

func (o overHTTP) Connect(id int64) core.Transport { return connect(o.t, o.url, o.Token(id)) }

func TestSuite(t *testing.T) {
	var mu sync.Mutex
	routes := map[string]bool{}
	transporttest.Run(t, func(t *testing.T) transporttest.Conch {
		s := memory.New("http://unused.example", "unused")
		h := httptest.NewServer(http.StripPrefix("/c/play", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			parts := strings.Split(r.URL.Path, "/")
			if len(parts) > 3 {
				parts[3] = "{channel}"
			}
			mu.Lock()
			routes[r.Method+" "+strings.Join(parts, "/")] = true
			mu.Unlock()
			s.ServeHTTP(w, r)
		})))
		t.Cleanup(h.Close)
		return overHTTP{s, t, h.URL + "/c/play/"}
	})

	want := []string{
		"GET /v1/channels",
		"GET /v1/channels/{channel}/members",
		"GET /v1/whoami",
		"GET /v2/channels/{channel}/messages",
		"POST /v2/channels/{channel}/messages",
	}
	if got := slices.Sorted(maps.Keys(routes)); !slices.Equal(got, want) {
		t.Errorf("routes called: %q, want %q", got, want)
	}
	doc, err := os.ReadFile("../../docs/COMPATIBILITY.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range want {
		if !strings.Contains(string(doc), "| `"+r+"` |") {
			t.Errorf("COMPATIBILITY.md doesn't list %s", r)
		}
	}
}

// stub is a Conch whose answers a test writes by hand. The channel "lab" is 7.
type stub struct {
	mu       sync.Mutex
	answers  map[string]string // by method and path
	status   map[string]int
	header   http.Header
	requests []string
	posts    []string
}

const (
	messagesRoute = "GET /v2/channels/lab/messages"
	membersRoute  = "GET /v1/channels/lab/members"
	postRoute     = "POST /v2/channels/lab/messages"
	channelsRoute = "GET /v1/channels"
	whoAmIRoute   = "GET /v1/whoami"
)

func newStub(t *testing.T) (*stub, *Client, core.Scope) {
	t.Helper()
	s := &stub{status: map[string]int{}, header: http.Header{}, answers: map[string]string{
		channelsRoute: `{"channels":[{"id":7,"name":"lab"}]}`,
		membersRoute:  `{"members":[{"principal_id":3,"name":"ana","kind":"human"},{"principal_id":4,"name":"bot","kind":"agent"}]}`,
		messagesRoute: `{"messages":[]}`,
		whoAmIRoute:   `{"id":4,"kind":"agent","name":"bot"}`,
	}}
	h := httptest.NewServer(s)
	t.Cleanup(h.Close)
	c := connect(t, h.URL, "good")
	scope, err := c.Resolve(t.Context(), "lab")
	if err != nil {
		t.Fatal(err)
	}
	return s, c, scope
}

func (s *stub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	route := r.Method + " " + r.URL.EscapedPath()
	s.requests = append(s.requests, route+"?"+r.URL.RawQuery)
	if r.Method == http.MethodPost {
		b, _ := io.ReadAll(r.Body)
		s.posts = append(s.posts, string(b))
	}
	maps.Copy(w.Header(), s.header)
	if st := s.status[route]; st != 0 {
		w.WriteHeader(st)
	}
	_, _ = io.WriteString(w, s.answers[route])
}

func (s *stub) set(route, answer string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answers[route] = answer
}

func message(id int64, more string) string {
	return fmt.Sprintf(`{"schema":"conch.message.v2","id":%d,"channel_id":7,"author_id":3,"created_at":"2026-12-01T10:00:00.000Z","body":"hi"%s}`, id, more)
}

func page(next int64, ms ...string) string {
	return fmt.Sprintf(`{"messages":[%s],"next_after":%d}`, strings.Join(ms, ","), next)
}

func wantKind(t *testing.T, err error, kind core.TransportErrorKind) {
	t.Helper()
	te, ok := errors.AsType[*core.TransportError](err)
	if !ok || te.Kind != kind {
		t.Errorf("error %v, want %v", err, kind)
	}
}

func TestStrangeMessages(t *testing.T) {
	bad := core.TransportBadResponse
	good := message(5, "")
	for name, tt := range map[string]struct {
		answer string
		want   core.TransportErrorKind // zero if it is readable
	}{
		"new fields":            {strings.Replace(good, "{", `{"new":{"a":[1]},`, 1), 0},
		"payload":               {message(5, `,"payload":{"schema":"conch.file_attachment.v1","data":{"file_ids":[1]}}`), 0},
		"another schema":        {strings.Replace(good, "message.v2", "message.v3", 1), bad},
		"no schema":             {strings.Replace(good, "schema", "x", 1), bad},
		"no id":                 {strings.Replace(good, `"id"`, `"x"`, 1), bad},
		"no channel":            {strings.Replace(good, "channel_id", "x", 1), bad},
		"no author":             {strings.Replace(good, "author_id", "x", 1), bad},
		"no time":               {strings.Replace(good, "created_at", "x", 1), bad},
		"no body":               {strings.Replace(good, "body", "x", 1), bad},
		"id is text":            {strings.Replace(good, `"id":5`, `"id":"5"`, 1), bad},
		"zero author":           {strings.Replace(good, `"author_id":3`, `"author_id":0`, 1), bad},
		"thread of itself":      {message(5, `,"thread_root_id":5`), bad},
		"another channel":       {strings.Replace(good, `"channel_id":7`, `"channel_id":8`, 1), core.TransportScopeChanged},
		"null audience":         {message(5, `,"audience":null`), bad},
		"empty audience":        {message(5, `,"audience":{}`), bad},
		"audience is text":      {message(5, `,"audience":"net"`), bad},
		"net without id":        {message(5, `,"audience":{"kind":"net"}`), bad},
		"net with people":       {message(5, `,"audience":{"kind":"net","net_id":1,"principal_ids":[3,4]}`), bad},
		"whisper without ids":   {message(5, `,"audience":{"kind":"principals"}`), bad},
		"whisper to nobody":     {message(5, `,"audience":{"kind":"principals","principal_ids":[3]}`), bad},
		"whisper, author apart": {message(5, `,"audience":{"kind":"principals","principal_ids":[4,9]}`), bad},
	} {
		t.Run(name, func(t *testing.T) {
			s, c, scope := newStub(t)
			s.set(messagesRoute, page(0, tt.answer))
			p, err := c.Events(t.Context(), scope, 0)
			_, recentErr := c.Recent(t.Context(), scope, 10)
			_, eventErr := c.Event(t.Context(), scope, 5)
			if tt.want != 0 {
				wantKind(t, err, tt.want)
				wantKind(t, recentErr, tt.want)
				wantKind(t, eventErr, tt.want)
				return
			}
			if err != nil || recentErr != nil || eventErr != nil || len(p.Events) != 1 || p.Events[0].Scope != scope {
				t.Errorf("Events = %v, %v; %v; %v", p, err, recentErr, eventErr)
			}
		})
	}
}

// A new kind of audience must not be taken for the whole channel, and must not
// block the messages after it either.
func TestUnknownAudience(t *testing.T) {
	s, c, scope := newStub(t)
	s.set(messagesRoute, page(0, message(5, `,"audience":{"kind":"moon","moon_id":1}`), message(6, "")))
	p, err := c.Events(t.Context(), scope, 0)
	if err != nil || len(p.Events) != 2 || p.Events[0] != (core.Event{ID: 5}) || p.Events[1].Text != "hi" {
		t.Fatalf("Events = %v, %v, want only an id for the first", p, err)
	}
	s.set(messagesRoute, page(0, message(5, `,"audience":{"kind":"moon"}`)))
	_, err = c.Reply(t.Context(), core.Event{ID: 5, Scope: scope}, core.Reply{Text: "no"})
	wantKind(t, err, core.TransportRejected)
	if len(s.posts) != 0 {
		t.Error("something was posted")
	}
}

func TestStrangePages(t *testing.T) {
	for name, answer := range map[string]string{
		"doesn't advance":     page(3, message(4, "")),
		"points back":         page(1, message(4, "")),
		"points too far":      page(9, message(4, "")),
		"empty, but has more": page(9),
		"negative":            page(-1, message(4, "")),
		"message before":      page(0, message(3, "")),
		"out of order":        page(0, message(6, ""), message(5, "")),
		"repeated":            page(0, message(6, ""), message(6, "")),
		"no list":             `{}`,
		"null":                `null`,
		"not JSON":            `<html>`,
		"cut short":           `{"messages":[`,
	} {
		t.Run(name, func(t *testing.T) {
			s, c, scope := newStub(t)
			s.set(messagesRoute, answer)
			p, err := c.Events(t.Context(), scope, 3)
			wantKind(t, err, core.TransportBadResponse)
			if p.Events != nil || p.NextAfter != 0 {
				t.Errorf("an error came with %v", p)
			}
		})
	}
	s, c, scope := newStub(t)
	s.set(messagesRoute, page(0, message(5, ""), message(6, ""))) // desc must come newest first
	_, err := c.Recent(t.Context(), scope, 10)
	wantKind(t, err, core.TransportBadResponse)
	_, err = c.Event(t.Context(), scope, 5) // more than was asked for
	wantKind(t, err, core.TransportBadResponse)
}

func TestStrangeLists(t *testing.T) {
	bad := core.TransportBadResponse
	for name, tt := range map[string]struct {
		route, answer string
		want          core.TransportErrorKind
	}{
		"no members":          {membersRoute, `{}`, bad},
		"member without id":   {membersRoute, `{"members":[{"name":"ana","kind":"human"}]}`, bad},
		"member twice":        {membersRoute, `{"members":[{"principal_id":3},{"principal_id":3}]}`, bad},
		"negative bound":      {membersRoute, `{"members":[{"principal_id":3,"history_after":-1}]}`, bad},
		"bound is text":       {membersRoute, `{"members":[{"principal_id":3,"history_after":"9"}]}`, bad},
		"too large":           {membersRoute, `{"members":[], "x":"` + strings.Repeat("a", maxResponse) + `"}`, bad},
		"no channels":         {channelsRoute, `{}`, bad},
		"channel without id":  {channelsRoute, `{"channels":[{"name":"lab"}]}`, bad},
		"two of one name":     {channelsRoute, `{"channels":[{"id":7,"name":"lab"},{"id":8,"name":"lab"}]}`, bad},
		"name now elsewhere":  {channelsRoute, `{"channels":[{"id":8,"name":"lab"},{"id":7,"name":"old"}]}`, core.TransportScopeChanged},
		"name no longer used": {channelsRoute, `{"channels":[{"id":7,"name":"new"}]}`, core.TransportNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			s, c, scope := newStub(t)
			s.set(messagesRoute, page(0, message(5, "")))
			s.set(tt.route, tt.answer)
			_, err := c.Members(t.Context(), scope)
			wantKind(t, err, tt.want)
			_, err = c.Events(t.Context(), scope, 0)
			wantKind(t, err, tt.want)
			_, err = c.Reply(t.Context(), core.Event{ID: 5, Scope: scope}, core.Reply{Text: "no"})
			wantKind(t, err, tt.want)
			if len(s.posts) != 0 {
				t.Error("something was posted")
			}
		})
	}
}

// An empty page names no channel, so only the channel list can show that the
// name now means another one.
func TestEmptyPageOfAnotherChannel(t *testing.T) {
	s, c, scope := newStub(t)
	s.set(channelsRoute, `{"channels":[{"id":8,"name":"lab"}]}`)
	_, err := c.Events(t.Context(), scope, 0)
	wantKind(t, err, core.TransportScopeChanged)
	_, err = c.Recent(t.Context(), scope, 1)
	wantKind(t, err, core.TransportScopeChanged)
}

func TestMemberWithoutKind(t *testing.T) {
	s, c, scope := newStub(t)
	s.set(membersRoute, `{"members":[{"principal_id":3},{"principal_id":4,"kind":"robot"}]}`)
	ps, err := c.Members(t.Context(), scope)
	if err != nil || len(ps) != 2 || ps[0].Kind != 0 || ps[1].Kind != 0 {
		t.Errorf("Members = %v, %v, want neither people nor agents", ps, err)
	}
}

func TestStrangeIdentity(t *testing.T) {
	s, c, _ := newStub(t)
	for _, answer := range []string{`{}`, `{"kind":"agent","name":"bot"}`, `{"id":4,"name":"bot"}`, `{"id":4,"kind":"agent"}`,
		`{"id":4,"kind":"robot","name":"bot"}`, `{"id":0,"kind":"agent","name":"bot"}`} {
		s.set(whoAmIRoute, answer)
		p, err := c.Identity(t.Context())
		wantKind(t, err, core.TransportBadResponse)
		if p != (core.Principal{}) {
			t.Errorf("an error came with %v", p)
		}
	}
}

func TestRefusals(t *testing.T) {
	for _, tt := range []struct {
		status int
		body   string
		want   core.TransportErrorKind
	}{
		{400, `{"code":"invalid_request"}`, core.TransportRejected},
		{401, `{"code":"unauthorized"}`, core.TransportUnauthorized},
		{401, ``, core.TransportUnauthorized},
		{403, `{"code":"forbidden"}`, core.TransportForbidden},
		{403, `{"code":"channel_announcement_only"}`, core.TransportForbidden},
		{403, `{"code":"bot_route"}`, core.TransportBotProfile},
		{404, `{"code":"channel_not_found"}`, core.TransportNotFound},
		{404, `404 page not found`, core.TransportBadResponse},
		{409, `{"code":"channel_archived"}`, core.TransportRejected},
		{413, `{"code":"request_too_large"}`, core.TransportRejected},
		{429, `{"code":"rate_limited"}`, core.TransportRateLimited},
		{500, `{"code":"internal_error"}`, core.TransportUnavailable},
		{502, `<html>`, core.TransportUnavailable},
		{302, ``, core.TransportBadResponse},
	} {
		t.Run(fmt.Sprint(tt.status, tt.body), func(t *testing.T) {
			s, c, scope := newStub(t)
			s.set(messagesRoute, page(0, message(5, "")))
			s.header.Set("Retry-After", "7")
			s.status[postRoute], s.answers[postRoute] = tt.status, tt.body
			_, err := c.Reply(t.Context(), core.Event{ID: 5, Scope: scope}, core.Reply{Text: "answer"})
			wantKind(t, err, tt.want)
			if want := []string{`{"body":"answer","thread_root_id":5}`}; !slices.Equal(s.posts, want) {
				t.Errorf("posted %q, want exactly %q", s.posts, want)
			}
			if te, ok := errors.AsType[*core.TransportError](err); ok && (te.RetryAfter == 7*time.Second) != (tt.status == 429) {
				t.Errorf("retry after %v", te.RetryAfter)
			}
			s.status[messagesRoute], s.answers[messagesRoute] = tt.status, tt.body
			_, err = c.Events(t.Context(), scope, 0)
			wantKind(t, err, tt.want)
		})
	}
}

func TestStrangeAnswerToAPost(t *testing.T) {
	for _, answer := range []string{``, `{}`, `{"message":null}`, `{"message":{"id":6}}`,
		`{"message":` + message(6, "") + `}`, `{"message":` + message(6, `,"thread_root_id":4`) + `}`} {
		s, c, scope := newStub(t)
		s.set(messagesRoute, page(0, message(5, "")))
		s.set(postRoute, answer)
		id, err := c.Reply(t.Context(), core.Event{ID: 5, Scope: scope}, core.Reply{Text: "answer"})
		wantKind(t, err, core.TransportBadResponse)
		if id != 0 || len(s.posts) != 1 {
			t.Errorf("%s: id %d after %d posts", answer, id, len(s.posts))
		}
	}
}

// These need a thread that is fine, around a message that isn't.
func TestReplyChecksTheMessageItself(t *testing.T) {
	s := memory.New("http://unused.example", "unused")
	lab := s.AddChannel("lab")
	ana, eve := s.AddPrincipal("ana", core.KindHuman), s.AddPrincipal("eve", core.KindHuman)
	bot := s.AddPrincipal("bot", core.KindAgent)
	for _, id := range []int64{ana, eve, bot} {
		s.Join(lab, id)
	}
	s.Grant(bot, lab, "read", "post", "whisper")
	h := httptest.NewServer(s)
	defer h.Close()
	c := connect(t, h.URL, s.Token(bot))
	scope, err := c.Resolve(t.Context(), "lab")
	if err != nil {
		t.Fatal(err)
	}

	open := s.Post(lab, ana, core.ChannelAudience, "open")
	removed := s.PostReply(lab, ana, open, "removed")
	s.Remove(removed)
	_, err = c.Reply(t.Context(), core.Event{ID: removed, Scope: scope}, core.Reply{Text: "no"})
	wantKind(t, err, core.TransportNotFound)

	// Eve was away for one message, and is back. The event claims that she saw it.
	all, _ := core.WhisperAudience(ana, eve, bot)
	root := s.Post(lab, ana, all, "for both")
	s.Leave(lab, eve)
	private := s.PostReply(lab, ana, root, "without eve")
	s.Join(lab, eve)
	scope.Audience = all
	_, err = c.Reply(t.Context(), core.Event{ID: private, Scope: scope}, core.Reply{Text: "no"})
	wantKind(t, err, core.TransportRejected)

	es, err := c.Recent(t.Context(), scope, 1)
	if err != nil || len(es) != 1 || es[0].ID != private {
		t.Errorf("newest = %v, %v: something was posted", es, err)
	}
}

func TestPlainHTTPStaysLocal(t *testing.T) {
	if !httpOptions("http", time.Second).LocalOnly || httpOptions("https", time.Second).LocalOnly {
		t.Error("the token could travel unencrypted, or no public server could be used")
	}
}

// A channel full of the largest messages must stay readable.
func TestHugeMessages(t *testing.T) {
	s := memory.New("http://unused.example", "unused")
	lab := s.AddChannel("lab")
	ana, bot := s.AddPrincipal("ana", core.KindHuman), s.AddPrincipal("bot", core.KindAgent)
	s.Join(lab, ana)
	s.Join(lab, bot)
	s.Grant(bot, lab, "read")
	var want []int64
	for range 3 { // any two are too large for one answer
		want = append(want, s.Post(lab, ana, core.ChannelAudience, strings.Repeat("<", 1<<20-100))) // six bytes each in JSON
	}
	h := httptest.NewServer(s)
	defer h.Close()
	c := connect(t, h.URL, s.Token(bot))
	scope, err := c.Resolve(t.Context(), "lab")
	if err != nil {
		t.Fatal(err)
	}
	var got []int64
	for after := int64(0); ; {
		p, err := c.Events(t.Context(), scope, after)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range p.Events {
			got = append(got, e.ID)
		}
		if p.NextAfter <= after {
			break
		}
		after = p.NextAfter
	}
	if !slices.Equal(got, want) {
		t.Errorf("read %v, want %v", got, want)
	}
	if es, err := c.Recent(t.Context(), scope, 100); err != nil || len(es) == 0 || es[len(es)-1].ID != want[2] {
		t.Errorf("Recent = %d messages, %v, want the newest", len(es), err)
	}
}

func TestChannelNamesInAddresses(t *testing.T) {
	for _, name := range []string{"a/b", "a b", "ä?x=1#y", "%2e%2e", "..", "."} {
		s := memory.New("http://unused.example", "unused")
		id, bot := s.AddChannel(name), s.AddPrincipal("bot", core.KindAgent)
		s.Join(id, bot)
		s.Grant(bot, id, "read", "post")
		s.Post(id, bot, core.ChannelAudience, "hello")
		h := httptest.NewServer(s)
		t.Cleanup(h.Close)
		c := connect(t, h.URL, s.Token(bot))
		scope, err := c.Resolve(t.Context(), name)
		if name == "." || name == ".." {
			wantKind(t, err, core.TransportNotFound)
			continue
		}
		if es, err2 := c.Recent(t.Context(), scope, 1); err != nil || err2 != nil || len(es) != 1 {
			t.Errorf("%q: %v, %v, %d messages", name, err, err2, len(es))
		}
	}
}

func TestRedirectKeepsTheToken(t *testing.T) {
	var reached atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Store(true) }))
	defer other.Close()
	for _, status := range []int{301, 302, 303, 307, 308} {
		h := httptest.NewServer(http.RedirectHandler(other.URL, status))
		c := connect(t, h.URL, "SENTINEL")
		_, err := c.Identity(t.Context())
		wantKind(t, err, core.TransportBadResponse)
		h.Close()
	}
	if reached.Load() {
		t.Error("a redirect was followed")
	}
}

func TestTraceCannotSeeTheToken(t *testing.T) {
	_, c, scope := newStub(t)
	seen := false
	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{
		WroteHeaderField: func(string, []string) { seen = true },
		GetConn:          func(string) { seen = true },
	})
	_, _ = c.Identity(ctx)
	_, _ = c.Events(ctx, scope, 0)
	if seen {
		t.Error("a hook in the caller's context saw the request")
	}
}

func TestNothingPrintsTheToken(t *testing.T) {
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		_, _ = fmt.Fprintf(w, `{"code":%q}`, r.Header.Get("Authorization"))
	}))
	defer h.Close()
	c := connect(t, h.URL, "SENTINEL")
	_, err := c.Identity(t.Context())
	for _, out := range []string{fmt.Sprintf("%v %+v %#v", c, c, c), fmt.Sprintf("%v %+v %#v", err, err, err)} {
		if strings.Contains(out, "SENTINEL") {
			t.Error("the token was printed")
		}
	}
}

func TestNew(t *testing.T) {
	good := token(t, "x")
	for server, want := range map[string]error{
		"https://conch.example":        nil,
		"https://conch.example/c/play": nil,
		"https://10.0.0.1/":            nil,
		"http://127.0.0.1:8080":        nil,
		"http://conch.lan":             nil, // every connection is checked
		"http://8.8.8.8":               HTTPSRequired,
		"http://100.64.0.1":            HTTPSRequired,
		"http://169.254.169.254":       ForbiddenAddress,
		"https://169.254.169.254":      ForbiddenAddress,
		"https://conch.example/?x=1":   InvalidServer,
		"https://conch.example/a/../b": InvalidServer,
		"https://conch.example/a//b":   InvalidServer,
		"https://conch.example/%2e%2e": InvalidServer,
		"https://u:p@conch.example":    InvalidServer,
		"conch.example":                InvalidServer,
		"":                             InvalidServer,
	} {
		if _, err := New(Config{Server: server, Token: good, Timeout: time.Second}); err != want {
			t.Errorf("%q: %v, want %v", server, err, want)
		}
	}
	if _, err := New(Config{Server: "https://conch.example", Timeout: time.Second}); err != MissingToken {
		t.Errorf("without a token: %v", err)
	}
	if _, err := New(Config{Server: "https://conch.example", Token: good}); err != InvalidTimeout {
		t.Errorf("without a timeout: %v", err)
	}
}

// Two communities on one server can use the same ids.
func TestPathIsPartOfTheScope(t *testing.T) {
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"channels":[{"id":7,"name":"lab"}]}`)
	}))
	defer h.Close()
	scopes := map[core.Scope]bool{}
	for _, path := range []string{"", "/c/one", "/c/two"} {
		s, err := connect(t, h.URL+path, "x").Resolve(t.Context(), "lab")
		if err != nil || s.Validate() != nil {
			t.Fatalf("%v, %v", s, err)
		}
		scopes[s] = true
	}
	if len(scopes) != 3 || !scopes[core.Scope{Instance: h.URL, Community: core.DefaultCommunity, ChannelID: 7, Audience: core.ChannelAudience}] {
		t.Errorf("scopes = %v", scopes)
	}
}

func TestCancelledWhileWaiting(t *testing.T) {
	h := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer h.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := connect(t, h.URL, "x").Identity(ctx)
	wantKind(t, err, core.TransportTimeout)
	if time.Since(start) > time.Second {
		t.Error("cancelling didn't end the request")
	}
}

func fixture(t *testing.T, name string, out any) {
	t.Helper()
	if err := json.Unmarshal(conchsrc.ReadFile(t, "pkg/schema/testdata/"+name+".json"), out); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func TestConchFixtures(t *testing.T) {
	scope := func(channel int64) core.Scope {
		return core.Scope{Instance: "https://conch.example", Community: "default", ChannelID: channel, Audience: core.ChannelAudience}
	}
	whisper, _ := core.WhisperAudience(3, 4, 7)
	net, _ := core.NetAudience(3)
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	for name, check := range map[string]func(core.Event) bool{
		"message-v2":                   func(e core.Event) bool { return e.ID == 42 && e.Author.ID == 3 && e.Text == "hello, conch" },
		"message-v2-edited":            func(e core.Event) bool { return e.EditedAt.After(e.CreatedAt) },
		"message-v2-edited-attachment": func(e core.Event) bool { return e.EditedAt.Equal(at("2026-07-13T12:36:00.250Z")) },
		"message-v2-guest":             func(e core.Event) bool { return e.Scope.ChannelID == 3 && e.Author.ID == 12 },
		"message-v2-net":               func(e core.Event) bool { return e.Scope.Audience == net },
		"message-v2-whisper":           func(e core.Event) bool { return e.Scope.Audience == whisper },
		"message-v2-reply":             func(e core.Event) bool { return e.ThreadRootID == 42 },
		"message-v2-removed":           func(e core.Event) bool { return e.Removed && e.EditedAt.IsZero() },
		"message-v2-removed-author":    func(e core.Event) bool { return e.Removed },
		"message-v2-removed-reply":     func(e core.Event) bool { return e.Removed && e.ThreadRootID == 4100 },
	} {
		var m wireMessage
		fixture(t, name, &m)
		channel := int64(7)
		if m.ChannelID != nil && *m.ChannelID == 3 {
			channel = 3
		}
		if e, err := m.event(scope(channel)); err != nil || !check(e) {
			t.Errorf("%s = %v, %v", name, e, err)
		}
	}

	var list wireMessages
	fixture(t, "list-messages-response-v2", &list)
	if list.Messages == nil || len(*list.Messages) != 4 || list.NextAfter != 45 {
		t.Errorf("list-messages-response-v2 = %+v", list)
	}
	var posted wirePosted
	fixture(t, "post-message-response-v2", &posted)
	if e, err := posted.Message.event(scope(7)); err != nil || e.ID != 45 {
		t.Errorf("post-message-response-v2 = %v, %v", e, err)
	}
	var sent, want any
	b, _ := json.Marshal(wirePost{Body: "agreed", ThreadRootID: 42})
	_ = json.Unmarshal(b, &sent)
	fixture(t, "post-message-request-v2-reply", &want)
	if fmt.Sprint(sent) != fmt.Sprint(want) {
		t.Errorf("we post %v, and Conch's example is %v", sent, want)
	}

	var members wireMembers
	fixture(t, "list-channel-members-response-v1", &members)
	if ps, err := members.principals(); err != nil || len(ps) != 2 || ps[0].ID != 2 || ps[0].Kind != 0 {
		t.Errorf("list-channel-members-response-v1 = %v, %v", ps, err)
	}
	for name, check := range map[string]func(core.Principal) bool{
		"channel-member-v1-named": func(p core.Principal) bool { return p.Kind == core.KindAgent && !p.Guest && p.HistoryAfter == nil },
		"channel-member-v1-guest": func(p core.Principal) bool {
			return p.Kind == core.KindHuman && p.Guest && p.HistoryAfter != nil && *p.HistoryAfter == 4120
		},
	} {
		var one json.RawMessage
		fixture(t, name, &one)
		var w wireMembers
		if err := json.Unmarshal([]byte(`{"members":[`+string(one)+`]}`), &w); err != nil {
			t.Fatal(err)
		}
		if ps, err := w.principals(); err != nil || !check(ps[0]) {
			t.Errorf("%s = %v, %v", name, ps, err)
		}
	}

	var channels wireChannels
	fixture(t, "list-channels-response", &channels)
	if id, err := channels.find("ops"); err != nil || id != 8 {
		t.Errorf("list-channels-response: ops = %d, %v", id, err)
	}
	for name, guest := range map[string]bool{"whoami-response-v1": false, "whoami-response-v1-guest": true, "whoami-response-v1-operator-auth": false} {
		var w wireWhoAmI
		fixture(t, name, &w)
		if p, err := w.principal(); err != nil || p.Kind != core.KindHuman || p.Guest != guest {
			t.Errorf("%s = %v, %v", name, p, err)
		}
	}
	for name, kind := range map[string]core.TransportErrorKind{
		"error-bot-route": core.TransportBotProfile, "error-channel-announcement-only": core.TransportForbidden,
	} {
		body := conchsrc.ReadFile(t, "pkg/schema/testdata/"+name+".json")
		s, c, scope := newStub(t)
		s.status[messagesRoute], s.answers[messagesRoute] = 403, string(body)
		_, err := c.Events(t.Context(), scope, 0)
		wantKind(t, err, kind)
	}
}
