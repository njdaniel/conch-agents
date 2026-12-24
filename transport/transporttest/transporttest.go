// Package transporttest checks that a core.Transport behaves as Conch does. It
// runs against the in-memory server and is meant to run against a real one, so
// it holds only what a healthy Conch can show.
package transporttest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/njdaniel/conch-agents/core"
)

// Conch is a server that a test can arrange, as its operator and the people on
// it would. No method may return until its effect can be seen. A method that
// fails must stop the test.
//
// The server may hold more than the test puts there, such as an operator who
// is a member of every channel.
type Conch interface {
	AddPrincipal(name string, kind core.Kind) int64
	AddChannel(name string) int64
	RenameChannel(channelID int64, name string)
	Join(channelID, principalID int64)
	Leave(channelID, principalID int64)
	AddNet(channelID int64) int64
	JoinNet(netID, principalID int64, monitor bool)

	// Grant replaces an agent's permissions in a channel, in Conch's words. An
	// agent also needs the capabilities messages.read and messages.post, which
	// a real server must be told separately.
	Grant(agentID, channelID int64, permissions ...string)
	// LimitRate limits an agent's use of a capability.
	LimitRate(agentID int64, capability string, most int, window time.Duration)
	Connect(agentID int64) core.Transport
	// Revoke ends the credentials that Connect has given an agent.
	Revoke(agentID int64)

	Post(channelID, authorID int64, a core.Audience, text string) int64
	PostReply(channelID, authorID, rootID int64, text string) int64
	Edit(messageID int64, text string)
	Remove(messageID int64)
}

// GuestHost is a Conch that admits guests. Without it, Run skips the tests of
// them, because Conch has had no guests since 2026-10-30. The limits that the
// tests check still matter: records of earlier guests remain.
type GuestHost interface {
	Conch
	// AddGuest adds a person who may see only what is posted to one channel
	// from now on.
	AddGuest(channelID int64, name string) int64
	// ConvertGuest makes a guest an ordinary person, who keeps their bound.
	ConvertGuest(guestID int64)
}

// ReplyLoser is a Conch that can also lose its answers, for example through a
// proxy. Without it, Run skips the test that a reply is never retried.
type ReplyLoser interface {
	Conch
	// LoseReplies stores each reply from now on, but keeps the answer from the
	// client: it never comes (TransportTimeout), the connection breaks
	// (TransportUnavailable), or it is garbled (TransportBadResponse).
	LoseReplies(kind core.TransportErrorKind)
}

// Run runs the suite. start returns a new server for each test, and stops it
// with t.Cleanup if it needs stopping. Two servers must never have the same
// instance and community.
func Run(t *testing.T, start func(*testing.T) Conch) {
	for _, test := range []struct {
		name string
		run  func(*testing.T, *world)
	}{
		{"identity", identity},
		{"resolve", resolve},
		{"messages", messages},
		{"pages", pages},
		{"recent", recent},
		{"edited and removed", editedAndRemoved},
		{"members", members},
		{"guests", guests},
		{"converted guest", convertedGuest},
		{"author who left", authorWhoLeft},
		{"not a member", notAMember},
		{"not granted", notGranted},
		{"revoked", revoked},
		{"rate limit on posts", rateLimitPosts},
		{"rate limit on reads", rateLimitReads},
		{"threads", threads},
		{"whispers", whispers},
		{"whisper grants", whisperGrants},
		{"nets", nets},
		{"reply never widens", replyNeverWidens},
		{"whisper reader left", whisperReaderLeft},
		{"reply refused", replyRefused},
		{"renamed", renamed},
		{"recreated", recreated},
		{"cancelled", cancelled},
		{"concurrent", concurrent},
	} {
		t.Run(test.name, func(t *testing.T) { test.run(t, newWorld(t, start(t))) })
	}
	for _, kind := range []core.TransportErrorKind{core.TransportTimeout, core.TransportUnavailable, core.TransportBadResponse} {
		t.Run("lost reply "+kind.String(), func(t *testing.T) { lostReply(t, newWorld(t, start(t)), kind) })
	}
	t.Run("another server's scope", func(t *testing.T) {
		a, b := newWorld(t, start(t)), newWorld(t, start(t))
		if a.scope.Instance == b.scope.Instance && a.scope.Community == b.scope.Community {
			t.Fatal("start returned two servers with the same instance and community")
		}
		trigger := b.get(b.post("over there"))
		a.post("over here")
		wantAll(t, calls(a.agent, trigger), core.TransportNotFound)
		a.wantNewest("over here")
		b.wantNewest("over there")
	})
}

// world is one channel with an agent under test, a second agent that sees what
// is really there, and two people.
type world struct {
	t            *testing.T
	conch        Conch
	channel      int64
	agentID      int64
	witnessID    int64
	alice, bob   int64
	agent, other core.Transport // agentID's and witnessID's
	scope        core.Scope
}

func newWorld(t *testing.T, c Conch) *world {
	w := &world{t: t, conch: c}
	w.channel = c.AddChannel("table")
	w.agentID = c.AddPrincipal("agent", core.KindAgent)
	w.witnessID = c.AddPrincipal("witness", core.KindAgent)
	w.alice = c.AddPrincipal("alice", core.KindHuman)
	w.bob = c.AddPrincipal("bob", core.KindHuman)
	for _, id := range []int64{w.agentID, w.witnessID, w.alice, w.bob} {
		c.Join(w.channel, id)
	}
	for _, id := range []int64{w.agentID, w.witnessID} {
		c.Grant(id, w.channel, "read", "post", "post_net", "whisper", "whisper_agent")
	}
	w.agent, w.other = c.Connect(w.agentID), c.Connect(w.witnessID)
	w.scope = w.resolve(w.agent, "table")
	w.resolve(w.other, "table")
	return w
}

func (w *world) resolve(tr core.Transport, name string) core.Scope {
	w.t.Helper()
	s, err := tr.Resolve(ctx(w.t), name)
	if err != nil {
		w.t.Fatalf("Resolve: %v", err)
	}
	return s
}

// guests skips the test if the server has none.
func (w *world) guests() GuestHost {
	w.t.Helper()
	g, ok := w.conch.(GuestHost)
	if !ok {
		w.t.Skip("this server admits no guests")
	}
	return g
}

// post posts to the whole channel as alice.
func (w *world) post(text string) int64 {
	return w.conch.Post(w.channel, w.alice, core.ChannelAudience, text)
}

func (w *world) whisper(author int64, text string, to ...int64) (int64, core.Audience) {
	w.t.Helper()
	a, err := core.WhisperAudience(append(to, author)...)
	if err != nil {
		w.t.Fatal(err)
	}
	return w.conch.Post(w.channel, author, a, text), a
}

// get reads one message as the agent.
func (w *world) get(id int64) core.Event {
	w.t.Helper()
	e, err := w.agent.Event(ctx(w.t), w.scope, id)
	if err != nil {
		w.t.Fatalf("Event(%d): %v", id, err)
	}
	if e == nil || e.ID != id {
		w.t.Fatalf("Event(%d) = %v", id, e)
	}
	return *e
}

func (w *world) reply(to core.Event, text string) int64 {
	w.t.Helper()
	id, err := w.agent.Reply(ctx(w.t), to, core.Reply{Text: text})
	if err != nil {
		w.t.Fatalf("Reply: %v", err)
	}
	return id
}

// newest returns the newest message that tr can see.
func (w *world) newest(tr core.Transport) core.Event {
	w.t.Helper()
	es, err := tr.Recent(ctx(w.t), w.scope, 1)
	if err != nil || len(es) != 1 {
		w.t.Fatalf("Recent(1) = %d events, %v", len(es), err)
	}
	return es[0]
}

// wantNewest checks, through the witness, that nothing was posted to the
// channel after a message.
func (w *world) wantNewest(text string) {
	w.t.Helper()
	if e := w.newest(w.other); e.Text != text {
		w.t.Errorf("newest message is %v, which isn't the expected one", e)
	}
}

// wantHidden checks that tr can't see a message by any route.
func (w *world) wantHidden(tr core.Transport, id int64) {
	w.t.Helper()
	_, err := tr.Event(ctx(w.t), w.scope, id)
	wantKind(w.t, "Event", err, core.TransportNotFound)
	p, err := tr.Events(ctx(w.t), w.scope, 0)
	if err != nil {
		w.t.Fatal(err)
	}
	recent, err := tr.Recent(ctx(w.t), w.scope, 100)
	if err != nil {
		w.t.Fatal(err)
	}
	for _, e := range append(p.Events, recent...) {
		if e.ID == id {
			w.t.Errorf("message %d is visible", id)
		}
	}
}

func ctx(t *testing.T) context.Context { return t.Context() }

func wantKind(t *testing.T, call string, err error, kind core.TransportErrorKind) {
	t.Helper()
	var te *core.TransportError
	if !errors.As(err, &te) || te.Kind != kind {
		t.Errorf("%s: error %v, want %v", call, err, kind)
	}
}

// calls makes every call that names a channel, and returns the errors.
func calls(tr core.Transport, to core.Event) map[string]func(context.Context) error {
	return map[string]func(context.Context) error{
		"Events":  func(c context.Context) error { _, err := tr.Events(c, to.Scope, 0); return err },
		"Event":   func(c context.Context) error { _, err := tr.Event(c, to.Scope, to.ID); return err },
		"Recent":  func(c context.Context) error { _, err := tr.Recent(c, to.Scope, 10); return err },
		"Members": func(c context.Context) error { _, err := tr.Members(c, to.Scope); return err },
		"Reply": func(c context.Context) error {
			_, err := tr.Reply(c, to, core.Reply{Text: "must not be posted"})
			return err
		},
	}
}

func wantAll(t *testing.T, calls map[string]func(context.Context) error, kind core.TransportErrorKind) {
	t.Helper()
	for name, call := range calls {
		wantKind(t, name, call(ctx(t)), kind)
	}
}

func ids(es []core.Event) []int64 {
	out := make([]int64, len(es))
	for i, e := range es {
		out[i] = e.ID
	}
	return out
}

func identity(t *testing.T, w *world) {
	p, err := w.agent.Identity(ctx(t))
	if err != nil || p.ID != w.agentID || p.Kind != core.KindAgent {
		t.Errorf("Identity = %v, %v", p, err)
	}
}

func resolve(t *testing.T, w *world) {
	if err := w.scope.Validate(); err != nil {
		t.Errorf("the scope is invalid: %v", err)
	}
	if w.scope.ChannelID != w.channel || w.scope.Audience != core.ChannelAudience {
		t.Errorf("Resolve = %+v, want channel %d and everyone in it", w.scope, w.channel)
	}
	w.conch.AddChannel("private")
	for _, name := range []string{"private", "missing", ""} { // one answer for all
		s, err := w.agent.Resolve(ctx(t), name)
		wantKind(t, "Resolve", err, core.TransportNotFound)
		if s != (core.Scope{}) {
			t.Errorf("a refused Resolve returned %+v", s)
		}
	}
}

func messages(t *testing.T, w *world) {
	first := w.post("one")
	second := w.conch.Post(w.channel, w.witnessID, core.ChannelAudience, "two")
	elsewhere := w.conch.AddChannel("elsewhere")
	w.conch.Join(elsewhere, w.agentID)
	w.conch.Join(elsewhere, w.alice)
	w.conch.Grant(w.agentID, elsewhere, "read")
	other := w.conch.Post(elsewhere, w.alice, core.ChannelAudience, "elsewhere")

	p, err := w.agent.Events(ctx(t), w.scope, first-1)
	if err != nil || !slices.Equal(ids(p.Events), []int64{first, second}) || p.NextAfter != 0 {
		t.Fatalf("Events = %v %v, %v", ids(p.Events), p, err)
	}
	e := p.Events[0]
	if e.Scope != w.scope || e.Text != "one" || e.ThreadRootID != 0 || e.Removed || e.CreatedAt.IsZero() || !e.EditedAt.IsZero() {
		t.Errorf("wrong first event: %v", e)
	}
	if e.Author.ID != w.alice || e.Author.Kind != core.KindHuman || e.Author.Guest || e.Author.HistoryAfter != nil {
		t.Errorf("author = %v, want alice", e.Author)
	}
	if a := p.Events[1].Author; a.ID != w.witnessID || a.Kind != core.KindAgent {
		t.Errorf("author = %v, want an agent", a)
	}
	if got := w.get(second); got.Text != "two" || got.Author.ID != w.witnessID {
		t.Errorf("wrong event: %v", got)
	}

	if p, err = w.agent.Events(ctx(t), w.scope, first); err != nil || !slices.Equal(ids(p.Events), []int64{second}) {
		t.Errorf("Events after the first = %v, %v", ids(p.Events), err)
	}
	if p, err = w.agent.Events(ctx(t), w.scope, other); err != nil || len(p.Events) != 0 || p.NextAfter != 0 {
		t.Errorf("Events after the last = %v, %v", p, err)
	}
	_, err = w.agent.Events(ctx(t), w.scope, -1)
	wantKind(t, "Events after -1", err, core.TransportRejected)
	for _, id := range []int64{other, other + 1000, 0, -1} {
		_, err := w.agent.Event(ctx(t), w.scope, id)
		wantKind(t, fmt.Sprintf("Event(%d)", id), err, core.TransportNotFound)
	}
}

func pages(t *testing.T, w *world) {
	var want []int64
	for i := range 230 {
		if i%10 == 0 {
			w.whisper(w.alice, "not for the agent", w.bob) // must not cut a page short
		}
		want = append(want, w.post("message"))
	}
	var got []int64
	for after := want[0] - 1; ; {
		p, err := w.agent.Events(ctx(t), w.scope, after)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, ids(p.Events)...)
		if p.NextAfter == 0 {
			break
		}
		if p.NextAfter <= after || len(p.Events) == 0 || p.NextAfter < p.Events[len(p.Events)-1].ID {
			t.Fatalf("after %d, a page of %d events continues at %d", after, len(p.Events), p.NextAfter)
		}
		after = p.NextAfter
	}
	if !slices.Equal(got, want) {
		t.Errorf("read %d messages, want each of %d once and in order", len(got), len(want))
	}
}

func recent(t *testing.T, w *world) {
	var want []int64
	for range 5 {
		want = append(want, w.post("message"))
	}
	w.whisper(w.alice, "not for the agent", w.bob) // must not take a place
	got, err := w.agent.Recent(ctx(t), w.scope, 3)
	if err != nil || !slices.Equal(ids(got), want[2:]) {
		t.Errorf("Recent(3) = %v, %v, want %v", ids(got), err, want[2:])
	}
	for _, limit := range []int{-1, 0, 101} {
		_, err := w.agent.Recent(ctx(t), w.scope, limit)
		wantKind(t, fmt.Sprintf("Recent(%d)", limit), err, core.TransportRejected)
	}
}

func editedAndRemoved(t *testing.T, w *world) {
	id := w.post("before")
	w.conch.Edit(id, "after")
	e := w.get(id)
	if e.Text != "after" || !e.EditedAt.After(e.CreatedAt) || e.Removed {
		t.Errorf("edited message: %v, edited at %v", e, e.EditedAt)
	}

	reply := w.conch.PostReply(w.channel, w.bob, id, "a reply")
	w.conch.Remove(id)
	e = w.get(id)
	if !e.Removed || strings.Contains(e.Text, "after") || strings.Contains(e.Text, "before") || !e.EditedAt.IsZero() {
		t.Errorf("a removed message still shows what it said: %v", e)
	}
	if e.Author.ID != w.alice || e.Scope != w.scope {
		t.Errorf("a removed message lost its place: %v", e)
	}
	// The thread stays readable, but nobody can add to it.
	for _, to := range []core.Event{e, w.get(reply)} {
		_, err := w.agent.Reply(ctx(t), to, core.Reply{Text: "no"})
		wantKind(t, "Reply to a removed thread", err, core.TransportNotFound)
	}
	w.wantNewest("a reply")
}

// members reads the member list by id.
func (w *world) members() map[int64]core.Principal {
	w.t.Helper()
	list, err := w.agent.Members(ctx(w.t), w.scope)
	if err != nil {
		w.t.Fatal(err)
	}
	byID := map[int64]core.Principal{}
	for _, m := range list {
		if _, twice := byID[m.ID]; twice {
			w.t.Errorf("member %d is listed twice", m.ID)
		}
		byID[m.ID] = m
	}
	return byID
}

func members(t *testing.T, w *world) {
	outsider := w.conch.AddPrincipal("outsider", core.KindHuman)
	byID := w.members()
	for id, kind := range map[int64]core.Kind{w.alice: core.KindHuman, w.bob: core.KindHuman, w.agentID: core.KindAgent, w.witnessID: core.KindAgent} {
		if m := byID[id]; m.ID != id || m.Kind != kind || m.Name == "" || m.Guest || m.HistoryAfter != nil {
			t.Errorf("member %d = %v, want an unlimited %v", id, m, kind)
		}
	}
	if _, listed := byID[outsider]; listed {
		t.Error("someone outside the channel is listed")
	}
	w.conch.Leave(w.channel, w.bob)
	if _, listed := w.members()[w.bob]; listed {
		t.Error("someone who left is listed")
	}
}

func guests(t *testing.T, w *world) {
	root := w.post("before the guest")
	guest := w.guests().AddGuest(w.channel, "visitor")
	oldThread := w.conch.PostReply(w.channel, w.alice, root, "new reply in the old thread")
	greeting := w.conch.Post(w.channel, guest, core.ChannelAudience, "hello")

	byID := w.members()
	g := byID[guest]
	if g.Kind != core.KindHuman || !g.Guest || g.HistoryAfter == nil || *g.HistoryAfter != root {
		t.Fatalf("guest = %v, want one bounded at %d", g, root)
	}
	hello := w.get(greeting)
	if a := hello.Author; a.ID != guest || !a.Guest || a.HistoryAfter == nil || *a.HistoryAfter != root {
		t.Errorf("the guest's message doesn't carry their limits: %v", a)
	}
	for id, want := range map[int64]bool{root: false, oldThread: false, greeting: true} {
		e := w.get(id)
		if g.CanSee(e) != want || !byID[w.alice].CanSee(e) {
			t.Errorf("guest sees message %d: %v, want %v", id, !want, want)
		}
	}
}

// The bound outlasts the visit, so it applies to people who aren't guests.
func convertedGuest(t *testing.T, w *world) {
	root := w.post("before the guest")
	guest := w.guests().AddGuest(w.channel, "visitor")
	w.guests().ConvertGuest(guest)
	greeting := w.get(w.conch.Post(w.channel, guest, core.ChannelAudience, "hello"))

	members, err := w.agent.Members(ctx(t), w.scope)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(members, func(p core.Principal) bool { return p.ID == guest })
	if i < 0 {
		t.Fatal("the converted guest isn't listed")
	}
	for from, p := range map[string]core.Principal{"Members": members[i], "Event": greeting.Author} {
		if p.ID != guest || p.Kind != core.KindHuman || p.Guest || p.HistoryAfter == nil || *p.HistoryAfter != root {
			t.Errorf("%s: %v, want a person who isn't a guest, bounded at %d", from, p, root)
		}
		if p.CanSee(w.get(root)) || !p.CanSee(greeting) {
			t.Errorf("%s: the bound is not applied", from)
		}
	}
}

func authorWhoLeft(t *testing.T, w *world) {
	id := w.post("goodbye")
	if a := w.get(id).Author; a.ID != w.alice || a.Kind != core.KindHuman {
		t.Errorf("author = %v, want a person while they are here", a)
	}
	w.conch.Leave(w.channel, w.alice)
	if a := w.get(id).Author; a.ID != w.alice || a.Kind != 0 {
		t.Errorf("author = %v, want only an id, because the member list doesn't describe them", a)
	}
}

func notAMember(t *testing.T, w *world) {
	trigger := w.get(w.post("hello"))
	w.conch.Leave(w.channel, w.agentID)
	wantAll(t, calls(w.agent, trigger), core.TransportNotFound)
	_, err := w.agent.Resolve(ctx(t), "table")
	wantKind(t, "Resolve", err, core.TransportNotFound)
	w.wantNewest("hello")
}

func notGranted(t *testing.T, w *world) {
	trigger := w.get(w.post("hello"))
	w.conch.Grant(w.agentID, w.channel, "read")
	_, err := w.agent.Reply(ctx(t), trigger, core.Reply{Text: "no"})
	wantKind(t, "Reply without post", err, core.TransportForbidden)
	if e := w.get(trigger.ID); e.Text != "hello" {
		t.Error("an agent that may read can't")
	}

	w.conch.Grant(w.agentID, w.channel, "whisper") // neither read nor post
	wantAll(t, calls(w.agent, trigger), core.TransportForbidden)
	w.wantNewest("hello")
}

func revoked(t *testing.T, w *world) {
	trigger := w.get(w.post("hello"))
	w.conch.Revoke(w.agentID)
	wantAll(t, calls(w.agent, trigger), core.TransportUnauthorized)
	_, err := w.agent.Identity(ctx(t))
	wantKind(t, "Identity", err, core.TransportUnauthorized)
	_, err = w.agent.Resolve(ctx(t), "table")
	wantKind(t, "Resolve", err, core.TransportUnauthorized)
	w.wantNewest("hello")
}

func wantLimited(t *testing.T, call string, err error, window time.Duration) {
	t.Helper()
	wantKind(t, call, err, core.TransportRateLimited)
	var te *core.TransportError
	if errors.As(err, &te) && (te.RetryAfter <= 0 || te.RetryAfter > window) {
		t.Errorf("%s: retry after %v, want more than nothing and at most %v", call, te.RetryAfter, window)
	}
}

func rateLimitPosts(t *testing.T, w *world) {
	trigger := w.get(w.post("hello"))
	w.conch.LimitRate(w.agentID, "messages.post", 2, time.Hour)
	w.reply(trigger, "one")
	w.reply(trigger, "two")
	_, err := w.agent.Reply(ctx(t), trigger, core.Reply{Text: "three"})
	wantLimited(t, "Reply", err, time.Hour)
	w.wantNewest("two")
	w.get(trigger.ID) // reading has its own limit
}

func rateLimitReads(t *testing.T, w *world) {
	w.post("hello")
	const most = 5
	w.conch.LimitRate(w.agentID, "messages.read", most, time.Hour)
	// A client may need more than one request for each call.
	for range most + 1 {
		if _, err := w.agent.Events(ctx(t), w.scope, 0); err != nil {
			wantLimited(t, "Events", err, time.Hour)
			return
		}
	}
	t.Errorf("%d reads were allowed, over a limit of %d", most+1, most)
}

func threads(t *testing.T, w *world) {
	root := w.post("root")
	inside := w.conch.PostReply(w.channel, w.bob, root, "inside")
	if e := w.get(inside); e.ThreadRootID != root || e.Scope != w.scope {
		t.Errorf("reply = %v in thread %d, want thread %d", e, e.ThreadRootID, root)
	}
	// Threads have one level, so answering a reply stays in the same thread.
	for _, to := range []int64{root, inside} {
		id := w.reply(w.get(to), "answer")
		e := w.get(id)
		if e.ThreadRootID != root || e.Scope != w.scope || e.Author.ID != w.agentID || e.Text != "answer" {
			t.Errorf("answer to %d = %v in thread %d", to, e, e.ThreadRootID)
		}
		if id <= inside {
			t.Errorf("answer has id %d, below the message it answers", id)
		}
	}
	w.wantNewest("answer")
}

func whispers(t *testing.T, w *world) {
	w.post("open")
	private, _ := w.whisper(w.alice, "not for the agent", w.bob)
	id, audience := w.whisper(w.alice, "for the agent", w.agentID)
	w.wantHidden(w.agent, private)
	w.wantHidden(w.other, id)

	e := w.get(id)
	if e.Scope.Audience != audience || e.Scope.ChannelID != w.channel {
		t.Fatalf("scope = %+v, want %s", e.Scope, audience)
	}
	answer := w.reply(e, "answer")
	if got := w.get(answer); got.Scope != e.Scope || got.ThreadRootID != id {
		t.Errorf("answer has scope %+v in thread %d, want %+v in %d", got.Scope, got.ThreadRootID, e.Scope, id)
	}
	w.wantHidden(w.other, answer)
	w.wantNewest("open")

	// Knowing the id of a hidden message is not enough to answer it.
	forged := core.Event{ID: private, Scope: w.scope}
	_, err := w.agent.Reply(ctx(t), forged, core.Reply{Text: "no"})
	wantKind(t, "Reply to a hidden message", err, core.TransportNotFound)
}

func whisperGrants(t *testing.T, w *world) {
	person, _ := w.whisper(w.alice, "to one agent", w.agentID)
	agents, _ := w.whisper(w.alice, "to two agents", w.agentID, w.witnessID)
	toPerson, toAgents := w.get(person), w.get(agents)

	w.conch.Grant(w.agentID, w.channel, "read", "post", "post_net")
	_, err := w.agent.Reply(ctx(t), toPerson, core.Reply{Text: "no"})
	wantKind(t, "Reply without whisper", err, core.TransportForbidden)

	w.conch.Grant(w.agentID, w.channel, "read", "post", "whisper")
	w.reply(toPerson, "yes")
	_, err = w.agent.Reply(ctx(t), toAgents, core.Reply{Text: "no"})
	wantKind(t, "Reply without whisper_agent", err, core.TransportForbidden)
	w.wantNewest("to two agents")
}

func nets(t *testing.T, w *world) {
	net := w.conch.AddNet(w.channel)
	audience, err := core.NetAudience(net)
	if err != nil {
		t.Fatal(err)
	}
	w.conch.JoinNet(net, w.alice, false)
	early := w.conch.Post(w.channel, w.alice, audience, "before the agent joined")
	w.conch.JoinNet(net, w.agentID, false)
	later := w.conch.Post(w.channel, w.alice, audience, "with the agent")
	w.conch.JoinNet(net, w.witnessID, true)

	// Readers are fixed when a message is posted.
	w.wantHidden(w.agent, early)
	w.wantHidden(w.other, later)
	e := w.get(later)
	if e.Scope.Audience != audience {
		t.Fatalf("scope = %+v, want %s", e.Scope, audience)
	}
	answer := w.reply(e, "answer")
	if got := w.get(answer); got.Scope != e.Scope || got.ThreadRootID != later {
		t.Errorf("answer has scope %+v in thread %d", got.Scope, got.ThreadRootID)
	}
	w.wantHidden(w.other, answer) // it goes to those who could see the thread

	w.conch.Grant(w.agentID, w.channel, "read", "post", "whisper")
	_, err = w.agent.Reply(ctx(t), e, core.Reply{Text: "no"})
	wantKind(t, "Reply without post_net", err, core.TransportForbidden)

	// A monitor reads, but may not speak.
	open := w.conch.Post(w.channel, w.alice, audience, "with the monitor")
	heard, err := w.other.Event(ctx(t), w.scope, open)
	if err != nil {
		t.Fatal(err)
	}
	_, err = w.other.Reply(ctx(t), *heard, core.Reply{Text: "no"})
	wantKind(t, "Reply as a monitor", err, core.TransportForbidden)
	w.wantNewest("with the monitor")
}

// replyNeverWidens covers a trap. Conch gives a reply the audience of the
// thread's first message, limited to who is in the channel now. That can be
// wider than the trigger's, so a client must compare them before it posts.
//
// That comparison can't help on a net, whose audience is only its id. Someone
// who saw the thread's first message, left the net and came back gets the
// reply without having seen the trigger. Conch doesn't say who can read a net
// message, so a client can't prevent it.
func replyNeverWidens(t *testing.T, w *world) {
	root, _ := w.whisper(w.alice, "to all three", w.witnessID, w.agentID)
	w.conch.Leave(w.channel, w.witnessID)
	id := w.conch.PostReply(w.channel, w.alice, root, "now that they have left")
	trigger := w.get(id)
	if want, _ := core.WhisperAudience(w.alice, w.agentID); trigger.Scope.Audience != want {
		t.Fatalf("audience = %s, want %s", trigger.Scope.Audience, want)
	}
	// Someone who left doesn't make the thread unanswerable.
	answer := w.reply(trigger, "answer")
	if got := w.get(answer); got.Scope != trigger.Scope {
		t.Errorf("answer has scope %+v, want %+v", got.Scope, trigger.Scope)
	}

	w.conch.Join(w.channel, w.witnessID)
	_, err := w.agent.Reply(ctx(t), trigger, core.Reply{Text: "for alice only"})
	wantKind(t, "Reply after a reader came back", err, core.TransportRejected)
	w.wantNewest("to all three")

	// A trigger that claims a narrower audience than its thread has.
	open := w.get(w.post("open"))
	open.Scope.Audience = trigger.Scope.Audience
	_, err = w.agent.Reply(ctx(t), open, core.Reply{Text: "for alice only"})
	wantKind(t, "Reply to a mislabelled event", err, core.TransportRejected)
	w.wantNewest("open")
}

// Conch would post this one to those who are left. That is no leak, but it is
// not the trigger's audience either, so the contract of Reply refuses it.
func whisperReaderLeft(t *testing.T, w *world) {
	root, _ := w.whisper(w.alice, "to all three", w.witnessID, w.agentID)
	trigger := w.get(root)
	w.conch.Leave(w.channel, w.witnessID)
	_, err := w.agent.Reply(ctx(t), trigger, core.Reply{Text: "no"})
	wantKind(t, "Reply to a whisper whose reader left", err, core.TransportRejected)
	if e := w.newest(w.agent); e.ID != root {
		t.Errorf("message %d was posted", e.ID)
	}
}

// lostReply checks that a client never posts twice. After an error it can't
// know whether the reply was posted, so it must leave it at that.
func lostReply(t *testing.T, w *world, kind core.TransportErrorKind) {
	c, ok := w.conch.(ReplyLoser)
	if !ok {
		t.Skip("this server can't lose replies")
	}
	trigger := w.get(w.post("hello"))
	c.LoseReplies(kind)
	id, err := w.agent.Reply(ctx(t), trigger, core.Reply{Text: "answer"})
	wantKind(t, "Reply", err, kind)
	if id != 0 {
		t.Errorf("a failed Reply returned id %d", id)
	}
	p, err := w.other.Events(ctx(t), w.scope, trigger.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Events) != 1 || p.Events[0].Text != "answer" {
		t.Errorf("%d messages after the trigger, want exactly the one answer", len(p.Events))
	}
}

func replyRefused(t *testing.T, w *world) {
	trigger := w.get(w.post("hello"))
	for name, text := range map[string]string{"empty": "", "blank": " \n\t", "huge": strings.Repeat("a", 1<<20)} {
		_, err := w.agent.Reply(ctx(t), trigger, core.Reply{Text: text})
		wantKind(t, "Reply that is "+name, err, core.TransportRejected)
	}
	elsewhere := w.conch.AddChannel("elsewhere")
	w.conch.Join(elsewhere, w.agentID)
	w.conch.Join(elsewhere, w.alice)
	w.conch.Grant(w.agentID, elsewhere, "read", "post")
	other := w.conch.Post(elsewhere, w.alice, core.ChannelAudience, "elsewhere")
	for name, to := range map[string]core.Event{
		"nothing":                      {Scope: w.scope},
		"a missing message":            {ID: other + 1000, Scope: w.scope},
		"a message in another channel": {ID: other, Scope: w.scope},
	} {
		_, err := w.agent.Reply(ctx(t), to, core.Reply{Text: "no"})
		wantKind(t, "Reply to "+name, err, core.TransportNotFound)
	}
	_, err := w.agent.Reply(ctx(t), core.Event{ID: trigger.ID}, core.Reply{Text: "no"})
	wantKind(t, "Reply without a scope", err, core.TransportRejected)
	for name, change := range map[string]func(*core.Event){ // ids can be used again after a restore
		"author": func(e *core.Event) { e.Author.ID = w.bob },
		"time":   func(e *core.Event) { e.CreatedAt = e.CreatedAt.Add(time.Second) },
		"thread": func(e *core.Event) { e.ThreadRootID = e.ID - 1 },
	} {
		w.post("before")
		e := w.get(w.post("hello"))
		change(&e)
		_, err := w.agent.Reply(ctx(t), e, core.Reply{Text: "no"})
		wantKind(t, "Reply to a message with another "+name, err, core.TransportRejected)
	}
	w.wantNewest("hello")
}

func renamed(t *testing.T, w *world) {
	id := w.post("hello")
	w.conch.RenameChannel(w.channel, "renamed")
	_, err := w.agent.Resolve(ctx(t), "table")
	wantKind(t, "Resolve the old name", err, core.TransportNotFound)
	if s := w.resolve(w.agent, "renamed"); s != w.scope {
		t.Errorf("a new name changed the scope from %+v to %+v", w.scope, s)
	}
	if e := w.get(id); e.Text != "hello" {
		t.Errorf("wrong event: %v", e)
	}
}

func recreated(t *testing.T, w *world) {
	trigger := w.get(w.post("in the first channel"))
	w.conch.RenameChannel(w.channel, "archive")
	second := w.conch.AddChannel("table")
	for _, id := range []int64{w.agentID, w.witnessID, w.alice} {
		w.conch.Join(second, id)
	}
	w.conch.Grant(w.witnessID, second, "read", "post")
	w.conch.Post(second, w.alice, core.ChannelAudience, "in the second channel")
	// Being refused in the new channel says nothing about the old one.
	wantAll(t, calls(w.agent, trigger), core.TransportScopeChanged)
	w.conch.Grant(w.agentID, second, "read", "post")

	// The old scope must reach neither channel through the reused name.
	check := func() {
		t.Helper()
		wantAll(t, calls(w.agent, trigger), core.TransportScopeChanged)
	}
	check()
	s := w.resolve(w.agent, "table")
	if s.ChannelID != second || s == w.scope {
		t.Errorf("Resolve = %+v, want channel %d", s, second)
	}
	check()

	w.scope = w.resolve(w.other, "table")
	w.wantNewest("in the second channel")
	w.scope = w.resolve(w.other, "archive")
	w.wantNewest("in the first channel")
}

func cancelled(t *testing.T, w *world) {
	trigger := w.get(w.post("hello"))
	c, cancel := context.WithCancel(ctx(t))
	cancel()
	all := calls(w.agent, trigger)
	all["Identity"] = func(c context.Context) error { _, err := w.agent.Identity(c); return err }
	all["Resolve"] = func(c context.Context) error { _, err := w.agent.Resolve(c, "table"); return err }
	for name, call := range all {
		var te *core.TransportError
		if err := call(c); !errors.As(err, &te) {
			t.Errorf("%s with a cancelled context: error %v, want a *core.TransportError", name, err)
		}
	}
	w.wantNewest("hello")
}

func concurrent(t *testing.T, w *world) {
	trigger := w.get(w.post("hello"))
	const workers, each = 4, 5
	var mu sync.Mutex
	posted := map[int64]bool{}
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for range each {
				id, err := w.agent.Reply(ctx(t), trigger, core.Reply{Text: "answer"})
				if err != nil {
					t.Errorf("Reply: %v", err)
				}
				mu.Lock()
				posted[id] = true
				mu.Unlock()
				for name, call := range map[string]func() error{
					"Events":  func() error { _, err := w.agent.Events(ctx(t), w.scope, 0); return err },
					"Members": func() error { _, err := w.agent.Members(ctx(t), w.scope); return err },
					"Resolve": func() error { _, err := w.agent.Resolve(ctx(t), "table"); return err },
				} {
					if err := call(); err != nil {
						t.Errorf("%s: %v", name, err)
					}
				}
			}
		})
	}
	wg.Wait()
	p, err := w.agent.Events(ctx(t), w.scope, trigger.ID)
	if err != nil || len(p.Events) != workers*each || len(posted) != workers*each {
		t.Fatalf("%d events and %d ids after %d replies, %v", len(p.Events), len(posted), workers*each, err)
	}
	for _, e := range p.Events {
		if !posted[e.ID] {
			t.Errorf("Reply didn't return %d", e.ID)
		}
	}
}
