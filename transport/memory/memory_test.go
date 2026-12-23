package memory_test

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/transport/memory"
	"github.com/njdaniel/conch-agents/transport/transporttest"
)

const origin = "https://conch.example"

func TestTransport(t *testing.T) {
	var n atomic.Int64
	transporttest.Run(t, func(*testing.T) transporttest.Conch {
		return memory.New(origin, fmt.Sprintf("community-%d", n.Add(1)))
	})
}

var _ transporttest.GuestHost = (*memory.Server)(nil) // or the suite would skip guests

// table is a channel with an agent and a person in it.
type table struct {
	*memory.Server
	channel, agent, alice int64
	tr                    core.Transport
	scope                 core.Scope
}

func newTable(t *testing.T, community string) *table {
	s := memory.New(origin, community)
	w := &table{Server: s, channel: s.AddChannel("table")}
	w.agent, w.alice = s.AddPrincipal("agent", core.KindAgent), s.AddPrincipal("alice", core.KindHuman)
	s.Join(w.channel, w.agent)
	s.Join(w.channel, w.alice)
	s.Grant(w.agent, w.channel, "read", "post", "post_net", "whisper")
	w.tr, w.scope = w.connect(t, w.agent)
	return w
}

func (w *table) connect(t *testing.T, id int64) (core.Transport, core.Scope) {
	t.Helper()
	tr := w.Connect(id)
	s, err := tr.Resolve(t.Context(), "table")
	if err != nil {
		t.Fatal(err)
	}
	return tr, s
}

func (w *table) post(text string) int64 {
	return w.Post(w.channel, w.alice, core.ChannelAudience, text)
}

func (w *table) get(t *testing.T, id int64) core.Event {
	t.Helper()
	e, err := w.tr.Event(t.Context(), w.scope, id)
	if err != nil {
		t.Fatal(err)
	}
	return *e
}

// seen returns the ids that a principal can read.
func (w *table) seen(t *testing.T, id int64) []int64 {
	t.Helper()
	tr, s := w.connect(t, id)
	p, err := tr.Events(t.Context(), s, 0)
	if err != nil {
		t.Fatal(err)
	}
	return eventIDs(p.Events)
}

func eventIDs(es []core.Event) []int64 {
	out := []int64{}
	for _, e := range es {
		out = append(out, e.ID)
	}
	return out
}

func wantKind(t *testing.T, err error, kind core.TransportErrorKind) {
	t.Helper()
	var te *core.TransportError
	if !errors.As(err, &te) || te.Kind != kind {
		t.Errorf("error %v, want %v", err, kind)
	}
}

func wantPanic(t *testing.T, name string, f func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Errorf("%s: no panic", name)
		}
	}()
	f()
}

// Conch's own reads apply the history bound to people, which no agent's
// credential can show.
func TestHistoryBound(t *testing.T) {
	w := newTable(t, core.DefaultCommunity)
	early := w.AddGuest(w.channel, "early") // the channel is empty, so the bound is zero
	root := w.post("root")
	late := w.AddGuest(w.channel, "late")
	reply := w.PostReply(w.channel, w.alice, root, "new reply in the old thread")
	fresh := w.post("new thread")

	check := func(who string, id int64, want ...int64) {
		t.Helper()
		if got := w.seen(t, id); !slices.Equal(got, want) {
			t.Errorf("%s sees %v, want %v", who, got, want)
		}
	}
	bound := func(id int64) *int64 {
		t.Helper()
		members, err := w.tr.Members(t.Context(), w.scope)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(members, func(p core.Principal) bool { return p.ID == id })
		return members[i].HistoryAfter
	}
	check("a member", w.alice, root, reply, fresh)
	check("a guest", late, fresh)
	check("a guest from the start", early, root, reply, fresh)
	if b := bound(early); b != nil {
		t.Errorf("a zero bound is listed as %d, but Conch leaves it out", *b)
	}

	w.ConvertGuest(late)
	check("a converted guest", late, fresh)
	if b := bound(late); b == nil || *b != root {
		t.Error("a converted guest lost their bound")
	}

	w.SetHistory(w.channel, early, nil)
	check("a guest without a bound", early)
	after := root
	w.SetHistory(w.channel, w.alice, &after)
	after = 0 // the server has its own copy
	check("a member with a bound", w.alice, fresh)

	// Hidden means unanswerable too.
	tr, s := w.connect(t, late)
	_, err := tr.Reply(t.Context(), core.Event{ID: root, Scope: s}, core.Reply{Text: "no"})
	wantKind(t, err, core.TransportNotFound)
}

func TestRemovedMessageKeepsNoText(t *testing.T) {
	w := newTable(t, core.DefaultCommunity)
	id := w.post("sentinel")
	w.Remove(id)
	e, err := w.tr.Event(t.Context(), w.scope, id)
	if err != nil || !e.Removed || e.Text == "" || strings.Contains(e.Text, "sentinel") {
		t.Errorf("removed message = %v, %v", e, err)
	}
	wantPanic(t, "editing a removed message", func() { w.Edit(id, "back again") })
}

func TestRateLimitWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTable(t, core.DefaultCommunity)
		trigger := w.get(t, w.post("hello"))
		w.LimitRate(w.agent, "messages.post", 1, time.Minute)
		reply := func() error {
			_, err := w.tr.Reply(t.Context(), trigger, core.Reply{Text: "answer"})
			return err
		}
		if err := reply(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20*time.Second + time.Millisecond)
		for range 2 { // a refusal costs nothing, so the delay doesn't grow
			err := reply()
			wantKind(t, err, core.TransportRateLimited)
			var te *core.TransportError
			if errors.As(err, &te) && te.RetryAfter != 40*time.Second {
				t.Errorf("retry after %v, want 40s", te.RetryAfter)
			}
		}
		time.Sleep(40 * time.Second)
		if err := reply(); err != nil {
			t.Errorf("after the delay: %v", err)
		}
	})
}

// Changing a limit doesn't forget what was used under the old one.
func TestLoweredRateLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTable(t, core.DefaultCommunity)
		trigger := w.get(t, w.post("hello"))
		reply := func() error {
			_, err := w.tr.Reply(t.Context(), trigger, core.Reply{Text: "answer"})
			return err
		}
		w.LimitRate(w.agent, "messages.post", 3, time.Minute)
		for range 3 { // at 0, 10 and 20 seconds
			if err := reply(); err != nil {
				t.Fatal(err)
			}
			time.Sleep(10 * time.Second)
		}
		w.LimitRate(w.agent, "messages.post", 1, time.Minute)
		err := reply()
		wantKind(t, err, core.TransportRateLimited)
		// All three uses must expire, and the last does so at 80 seconds.
		var te *core.TransportError
		if errors.As(err, &te) && te.RetryAfter != 50*time.Second {
			t.Errorf("retry after %v, want 50s", te.RetryAfter)
		}
		time.Sleep(50 * time.Second)
		if err := reply(); err != nil {
			t.Errorf("after the delay: %v", err)
		}
	})
}

// A call that Conch refuses for want of a grant doesn't use up the limit.
func TestForbiddenCallCostsNothing(t *testing.T) {
	w := newTable(t, core.DefaultCommunity)
	trigger := w.get(t, w.post("hello"))
	w.LimitRate(w.agent, "messages.post", 1, time.Minute)
	w.Grant(w.agent, w.channel, "read")
	_, err := w.tr.Reply(t.Context(), trigger, core.Reply{Text: "no"})
	wantKind(t, err, core.TransportForbidden)
	w.Grant(w.agent, w.channel, "read", "post")
	if _, err := w.tr.Reply(t.Context(), trigger, core.Reply{Text: "yes"}); err != nil {
		t.Error(err)
	}
}

func TestLeavingANet(t *testing.T) {
	w := newTable(t, core.DefaultCommunity)
	net := w.AddNet(w.channel)
	audience, _ := core.NetAudience(net)
	w.JoinNet(net, w.alice, false)
	w.JoinNet(net, w.agent, false)
	root := w.Post(w.channel, w.alice, audience, "on the net")
	w.LeaveNet(net, w.agent)
	w.PostReply(w.channel, w.alice, root, "after they left")
	if got := w.seen(t, w.agent); !slices.Equal(got, []int64{root}) {
		t.Errorf("sees %v, want only what was sent before", got)
	}
	_, err := w.tr.Reply(t.Context(), w.get(t, root), core.Reply{Text: "no"})
	wantKind(t, err, core.TransportNotFound)

	// Leaving the channel gives up the seat, and coming back doesn't restore it.
	w.JoinNet(net, w.agent, false)
	w.Leave(w.channel, w.agent)
	w.Join(w.channel, w.agent)
	w.Post(w.channel, w.alice, audience, "after they came back")
	if got := w.seen(t, w.agent); !slices.Equal(got, []int64{root}) {
		t.Errorf("sees %v after coming back, want only what was sent before", got)
	}
}

// This records a limit of Conch, not a wish: see replyNeverWidens in
// transporttest.
func TestNetReplyReachesSomeoneWhoMissedTheTrigger(t *testing.T) {
	w := newTable(t, core.DefaultCommunity)
	bob := w.AddPrincipal("bob", core.KindHuman)
	w.Join(w.channel, bob)
	net := w.AddNet(w.channel)
	audience, _ := core.NetAudience(net)
	for _, id := range []int64{w.agent, w.alice, bob} {
		w.JoinNet(net, id, false)
	}
	root := w.Post(w.channel, w.alice, audience, "root")
	w.LeaveNet(net, bob)
	trigger := w.PostReply(w.channel, w.alice, root, "while bob is away")
	w.JoinNet(net, bob, false)

	e, err := w.tr.Event(t.Context(), w.scope, trigger)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := w.tr.Reply(t.Context(), *e, core.Reply{Text: "answer"})
	if err != nil {
		t.Fatal(err)
	}
	if got := w.seen(t, bob); !slices.Equal(got, []int64{root, answer}) {
		t.Errorf("bob sees %v, want %v: the answer but not what it answers", got, []int64{root, answer})
	}
}

// Until it is resolved again, a channel can't be reached by its old name.
func TestRenamedChannelNeedsResolving(t *testing.T) {
	w := newTable(t, core.DefaultCommunity)
	w.RenameChannel(w.channel, "renamed")
	_, err := w.tr.Events(t.Context(), w.scope, 0)
	wantKind(t, err, core.TransportNotFound)
}

func TestTwoCommunitiesReuseIDs(t *testing.T) {
	a, b := newTable(t, "a"), newTable(t, "b")
	first, second := a.post("in a"), b.post("in b")
	if first != second || a.channel != b.channel || a.agent != b.agent {
		t.Fatal("the ids differ, so this test shows nothing")
	}
	if a.scope == b.scope {
		t.Fatal("two communities share a scope")
	}
	for _, x := range []struct {
		w    *table
		text string
	}{{a, "in a"}, {b, "in b"}} {
		p, err := x.w.tr.Events(t.Context(), x.w.scope, 0)
		if err != nil || len(p.Events) != 1 || p.Events[0].Text != x.text || p.Events[0].Scope != x.w.scope {
			t.Errorf("community %s: %v, %v", x.w.scope.Community, p, err)
		}
	}
	_, err := a.tr.Reply(t.Context(), core.Event{ID: second, Scope: b.scope}, core.Reply{Text: "no"})
	wantKind(t, err, core.TransportNotFound)
	if got := len(a.seen(t, a.agent)) + len(b.seen(t, b.agent)); got != 2 {
		t.Errorf("%d messages, want 2", got)
	}
}

// The community alone doesn't identify a server.
func TestAnotherInstance(t *testing.T) {
	w := newTable(t, core.DefaultCommunity)
	id := w.post("hello")
	there := w.scope
	there.Instance = "https://other.example"
	_, err := w.tr.Events(t.Context(), there, 0)
	wantKind(t, err, core.TransportNotFound)
	_, err = w.tr.Reply(t.Context(), core.Event{ID: id, Scope: there}, core.Reply{Text: "no"})
	wantKind(t, err, core.TransportNotFound)
	if got := w.seen(t, w.agent); len(got) != 1 {
		t.Errorf("%d messages, want 1", len(got))
	}
}

func TestOutage(t *testing.T) {
	w := newTable(t, core.DefaultCommunity)
	trigger := w.get(t, w.post("hello"))
	ctx := t.Context()
	calls := map[string]func() error{
		"Identity": func() error { _, err := w.tr.Identity(ctx); return err },
		"Resolve":  func() error { _, err := w.tr.Resolve(ctx, "table"); return err },
		"Events":   func() error { _, err := w.tr.Events(ctx, w.scope, 0); return err },
		"Event":    func() error { _, err := w.tr.Event(ctx, w.scope, trigger.ID); return err },
		"Recent":   func() error { _, err := w.tr.Recent(ctx, w.scope, 1); return err },
		"Members":  func() error { _, err := w.tr.Members(ctx, w.scope); return err },
		"Reply":    func() error { _, err := w.tr.Reply(ctx, trigger, core.Reply{Text: "answer"}); return err },
	}
	if want := reflect.TypeFor[core.Transport]().NumMethod(); len(calls) != want {
		t.Fatalf("%d calls tested, but Transport has %d", len(calls), want)
	}
	w.SetFaults(memory.Outage)
	for name, call := range calls {
		if err := call(); !errors.Is(err, core.TransportUnavailable) {
			t.Errorf("%s: error %v", name, err)
		}
	}
	w.SetFaults()
	if got := w.seen(t, w.agent); len(got) != 1 {
		t.Errorf("%d messages, want 1: a reply got through", len(got))
	}
	for name, call := range calls {
		if err := call(); err != nil {
			t.Errorf("%s after the outage: %v", name, err)
		}
	}
}

func TestOverlappingPages(t *testing.T) {
	w := newTable(t, core.DefaultCommunity)
	for range 150 {
		w.post("message")
	}
	w.SetFaults(memory.OverlappingPages)
	first, err := w.tr.Events(t.Context(), w.scope, 0)
	if err != nil {
		t.Fatal(err)
	}
	second, err := w.tr.Events(t.Context(), w.scope, first.NextAfter)
	if err != nil {
		t.Fatal(err)
	}
	a, b := eventIDs(first.Events), eventIDs(second.Events)
	if !slices.Equal(b[:2], a[len(a)-2:]) {
		t.Errorf("the second page starts at %v and the first ends at %v", b[:2], a[len(a)-2:])
	}
	if all := slices.Compact(slices.Sorted(slices.Values(append(a, b...)))); len(all) != 150 {
		t.Errorf("%d messages in all, want 150", len(all))
	}
}

func TestStuckPages(t *testing.T) {
	w := newTable(t, core.DefaultCommunity)
	for range 3 {
		w.post("message")
	}
	w.SetFaults(memory.StuckPages)
	for _, after := range []int64{1, 2, 3} {
		p, err := w.tr.Events(t.Context(), w.scope, after)
		if err != nil || p.NextAfter != after {
			t.Errorf("after %d: next after %d, %v", after, p.NextAfter, err)
		}
	}
	// Zero would mean the last page, so the first one points to a page that is stuck.
	if p, err := w.tr.Events(t.Context(), w.scope, 0); err != nil || p.NextAfter != 1 {
		t.Errorf("after 0: next after %d, %v", p.NextAfter, err)
	}
}

func TestLostReplies(t *testing.T) {
	w := newTable(t, core.DefaultCommunity)
	trigger := w.get(t, w.post("hello"))
	w.LoseReplies(core.TransportTimeout) // the suite checks what each kind does
	_, err := w.tr.Reply(t.Context(), trigger, core.Reply{})
	wantKind(t, err, core.TransportRejected) // a refusal still arrives
	w.LoseReplies(0)
	if _, err := w.tr.Reply(t.Context(), trigger, core.Reply{Text: "answer"}); err != nil {
		t.Errorf("after recovering: %v", err)
	}
	wantPanic(t, "losing replies as forbidden", func() { w.LoseReplies(core.TransportForbidden) })
}

// What a caller gets back is its own copy.
func TestResultsAreCopies(t *testing.T) {
	w := newTable(t, core.DefaultCommunity)
	w.post("hello")
	guest := w.AddGuest(w.channel, "visitor")
	w.Post(w.channel, guest, core.ChannelAudience, "hi")
	for range 2 {
		p, err := w.tr.Events(t.Context(), w.scope, 0)
		if err != nil || *p.Events[1].Author.HistoryAfter != 1 {
			t.Fatalf("%v, %v", p, err)
		}
		*p.Events[1].Author.HistoryAfter = 0
	}
	if got := w.seen(t, guest); !slices.Equal(got, []int64{2}) {
		t.Errorf("the guest sees %v", got)
	}
}

// Meant for the race detector.
func TestArrangingWhileRunning(t *testing.T) {
	w := newTable(t, core.DefaultCommunity)
	trigger := w.get(t, w.post("hello"))
	guest := w.AddGuest(w.channel, "visitor")
	var wg sync.WaitGroup
	for _, f := range []func(i int){
		func(int) { w.Edit(w.post("draft"), "final") },
		func(int) { w.Remove(w.PostReply(w.channel, w.alice, trigger.ID, "oops")) },
		func(i int) { w.Join(w.AddChannel(fmt.Sprintf("channel-%d", i)), w.agent) },
		func(int) { w.Leave(w.channel, guest); w.Join(w.channel, guest) },
		func(i int) { w.SetFaults(memory.Fault(i%3 + 1)) },
		func(i int) { w.LoseReplies([]core.TransportErrorKind{0, core.TransportTimeout}[i%2]) },
		func(i int) { w.LimitRate(w.agent, "messages.read", i+1, time.Second) },
		func(int) { w.Revoke(guest); w.Connect(guest) },
		func(int) { _, _ = w.tr.Events(t.Context(), w.scope, 0) },
		func(int) { _, _ = w.tr.Members(t.Context(), w.scope) },
		func(int) { _, _ = w.tr.Reply(t.Context(), trigger, core.Reply{Text: "answer"}) },
	} {
		wg.Go(func() {
			for i := range 50 {
				f(i)
			}
		})
	}
	wg.Wait()
}

func TestImpossibleScenesPanic(t *testing.T) {
	w := newTable(t, core.DefaultCommunity)
	outsider := w.AddPrincipal("outsider", core.KindHuman)
	guest := w.AddGuest(w.channel, "visitor")
	net := w.AddNet(w.channel)
	w.JoinNet(net, guest, true)
	onNet, _ := core.NetAudience(net)
	toOutsider, _ := core.WhisperAudience(w.alice, outsider)
	toOthers, _ := core.WhisperAudience(w.agent, guest)
	fromGuest, _ := core.WhisperAudience(w.alice, guest)
	root := w.post("root")
	reply := w.PostReply(w.channel, w.alice, root, "reply")
	for name, f := range map[string]func(){
		"bad instance":               func() { memory.New("https://conch.example/", "a") },
		"no community":               func() { memory.New(origin, "") },
		"principal without a kind":   func() { w.AddPrincipal("x", 0) },
		"reused principal name":      func() { w.AddPrincipal("alice", core.KindHuman) },
		"reused channel name":        func() { w.AddChannel("table") },
		"unknown permission":         func() { w.Grant(w.agent, w.channel, "admin") },
		"grant to a person":          func() { w.Grant(w.alice, w.channel, "read") },
		"unknown fault":              func() { w.SetFaults(0) },
		"post from outside":          func() { w.Post(w.channel, outsider, core.ChannelAudience, "x") },
		"post without an audience":   func() { w.Post(w.channel, w.alice, "", "x") },
		"post to a net from outside": func() { w.Post(w.channel, w.alice, onNet, "x") },
		"post from a monitor":        func() { w.Post(w.channel, guest, onNet, "x") },
		"whisper to an outsider":     func() { w.Post(w.channel, w.alice, toOutsider, "x") },
		"whisper without the author": func() { w.Post(w.channel, w.alice, toOthers, "x") },
		"whisper from a guest":       func() { w.Post(w.channel, guest, fromGuest, "x") },
		"reply to a reply":           func() { w.PostReply(w.channel, w.alice, reply, "x") },
		"net seat for an outsider":   func() { w.JoinNet(net, outsider, false) },
	} {
		wantPanic(t, name, f)
	}
	if got := w.seen(t, w.alice); len(got) != 2 {
		t.Errorf("%d messages, want 2", len(got))
	}
}
