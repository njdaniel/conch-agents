package runner

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/njdaniel/conch-agents/core"
)

// restorable lets a running agent's server be replaced by an older copy.
func restorable(w *world) (restore func(old *world)) {
	var to atomic.Pointer[core.Transport]
	w.wrap = func(tr core.Transport) core.Transport {
		to.CompareAndSwap(nil, &tr)
		return switching{tr, &to}
	}
	return func(old *world) {
		tr := old.server.Connect(old.bot)
		if _, err := tr.Resolve(context.Background(), "lab"); err != nil {
			w.t.Fatal(err)
		}
		to.Store(&tr)
	}
}

// One failed read and then old answers from a lagging server are no restore.
func TestStaleAnswerKeepsTheClaims(t *testing.T) {
	for _, restart := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.agent = echo(0)
			var stale, failed atomic.Bool
			w.wrap = func(tr core.Transport) core.Transport {
				return hookedTransport{Transport: tr,
					h: hooks{before: func(op string) error {
						if op == "events" && stale.Load() && !failed.Swap(true) {
							return errDied
						}
						return nil
					}},
					recent: func(es []core.Event) []core.Event {
						if !stale.Load() {
							return es
						}
						old := w.server.Connect(w.bot)
						sc, err := old.Resolve(context.Background(), "lab")
						if err != nil {
							return nil
						}
						first, err := old.Event(context.Background(), sc, 1)
						if err != nil {
							return nil
						}
						return []core.Event{*first}
					}}
			}
			stop := w.start()
			w.say("chatter")
			id := w.say("@bot hi")
			settle(10 * time.Second)
			stale.Store(true)
			if restart {
				w.wantStopped(stop, nil)
				if _, err := w.build(context.Background()); err != staleAnswer {
					t.Errorf("starting with an old answer: %v", err)
				}
			}
			settle(3 * time.Minute)
			stale.Store(false)
			if restart {
				stop = w.start()
			}
			settle(3 * time.Minute)
			w.wantReplies(id, "re: \uff20bot hi")
			next := w.say("@bot again")
			settle(10 * time.Second)
			w.wantReplies(next, "re: \uff20bot again")
			w.wantStopped(stop, nil)
		})
	}
}

func TestNewestMessageOfAnotherChannelIsRefused(t *testing.T) {
	w := newWorld(t)
	w.say("chatter")
	w.wrap = func(tr core.Transport) core.Transport {
		return hookedTransport{Transport: tr, recent: func(es []core.Event) []core.Event {
			for i := range es {
				es[i].Scope.ChannelID++
			}
			return es
		}}
	}
	if _, err := w.build(t.Context()); severityOf(err) != endsChannel {
		t.Errorf("New = %v", err)
	}
}

// The channel is hidden from the agent for a while, across a restart.
func TestEmptyChannelKeepsTheClaims(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent = echo(0)
		var hidden atomic.Bool
		w.wrap = func(tr core.Transport) core.Transport {
			return hookedTransport{Transport: tr,
				h: hooks{before: func(op string) error {
					if hidden.Load() && op == "event" {
						return core.TransportNotFound
					}
					if hidden.Load() && op == "events" {
						return errDied
					}
					return nil
				}},
				recent: func(es []core.Event) []core.Event {
					if hidden.Load() {
						return nil
					}
					return es
				}}
		}
		stop := w.start()
		id := w.say("@bot hi")
		settle(10 * time.Second)
		w.wantStopped(stop, nil)
		hidden.Store(true)
		stop = w.start()
		settle(2 * time.Minute)
		hidden.Store(false)
		settle(2 * time.Minute)
		w.wantReplies(id, "re: \uff20bot hi")
		w.wantStopped(stop, nil)
	})
}

// No read fails, so nothing but the regular check can notice.
func TestRestoredToAnEmptyChannel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent = echo(0)
		restore := restorable(w)
		stop := w.start()
		w.say("@bot one")
		w.say("@bot two")
		settle(10 * time.Second)
		old := newWorld(t)
		restore(old)
		settle(5 * time.Minute)
		old.say("first after the restore") // only this can show what happened
		settle(10 * time.Second)           // so it is looked at more often than usual
		id := old.say("@bot hi")
		settle(10 * time.Second)
		old.wantReplies(id, "re: \uff20bot hi")
		w.wantStopped(stop, nil)
	})
}

// The first message is still being answered, so the stored cursor is behind the
// restored history, while claims are ahead of it.
func TestRestoredToAfterTheCursor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.limits.TriggersPerPerson, w.limits.HandleTimeout = 2, 2*time.Hour
		w.agent = agentFunc(func(ctx context.Context, in core.Invocation) (core.Result, error) {
			if in.Trigger.ID == 1 {
				sleep(ctx, time.Hour)
			}
			return reply("re: " + in.Trigger.Text), ctx.Err()
		})
		restore := restorable(w)
		stop := w.start()
		for i := range 10 { // 1 runs, 2 waits, and the others are dropped
			w.say(fmt.Sprint("@bot ", i+1))
		}
		settle(3 * time.Minute)
		w.wantCursor(0)
		old := newWorld(t)
		for i := range 5 {
			old.say(fmt.Sprint("@bot ", i+1))
		}
		restore(old)
		settle(2 * time.Minute)
		w.wantOutcome(2, core.OutcomeDropped)
		for want := int64(6); want < 10; want += 2 { // ids that were claimed before
			id := old.say("@bot new")
			settle(2 * time.Minute)
			if id != want {
				t.Fatalf("id %d, want %d", id, want)
			}
			old.wantReplies(id, "re: \uff20bot new")
		}
		w.wantStopped(stop, nil)
	})
}

// A server that always promises more, and has nothing, isn't asked all the time.
func TestEmptyPagesAreNotRushed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		var polls atomic.Int32
		w.wrap = func(tr core.Transport) core.Transport { return endless{tr, &polls} }
		stop := w.start()
		settle(time.Minute)
		if n := polls.Load(); n > 40 {
			t.Errorf("%d polls in a minute", n)
		}
		w.wantStopped(stop, nil)
	})
}

type endless struct {
	core.Transport
	polls *atomic.Int32
}

func (e endless) Events(ctx context.Context, _ core.Scope, after int64) (core.Page, error) {
	if e.polls.Add(1) > 10000 {
		sleep(ctx, time.Hour) // let the test fail instead of hanging
	}
	return core.Page{NextAfter: after + 1}, nil
}

func TestMessageOfAnotherChannelEndsThisOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent = echo(0)
		w.wrap = func(tr core.Transport) core.Transport {
			return hookedTransport{Transport: tr, edit: func(e *core.Event) { e.Scope.ChannelID++ },
				recent: func([]core.Event) []core.Event { return nil }}
		}
		stop := w.start()
		w.say("chatter")
		settle(10 * time.Second)
		if err := stop(); err == nil || severityOf(err) != endsChannel {
			t.Errorf("Run = %v", err)
		}
	})
}

// The regular check finds only an old message, and can't confirm it. Until it
// can, nothing may be taken in.
func TestNothingIsTakenInWhileTheHistoryIsUnchecked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		var broken atomic.Bool
		w.wrap = func(tr core.Transport) core.Transport {
			return hookedTransport{Transport: tr,
				h: hooks{before: func(op string) error {
					if op == "event" && broken.Load() {
						return errDied
					}
					return nil
				}},
				recent: func(es []core.Event) []core.Event {
					if broken.Load() {
						for i := range es {
							es[i].ID = 1
						}
					}
					return es
				}}
		}
		stop := w.start()
		w.say("one")
		w.say("two")
		settle(10 * time.Second)
		w.wantCursor(2)
		broken.Store(true)
		settle(70 * time.Second) // the regular check has failed
		w.say("three")
		settle(50 * time.Second)
		w.wantCursor(2)
		broken.Store(false)
		settle(90 * time.Second)
		w.wantCursor(3)
		w.wantStopped(stop, nil)
	})
}
