package runner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/provider/mock"
	"github.com/njdaniel/conch-agents/state"
	"github.com/njdaniel/conch-agents/transport/memory"
)

func TestOnlyAnAgentsCredentialStarts(t *testing.T) {
	w := newWorld(t)
	if _, err := Connect(t.Context(), w.server.Connect(w.ana), "lab"); err != NotAnAgent {
		t.Errorf("a person's credential: %v", err)
	}
	for name, p := range map[string]core.Principal{"no kind": {ID: 1}, "no id": {Kind: core.KindAgent}} {
		tr := fixedIdentity{w.server.Connect(w.bot), p}
		if _, err := Connect(t.Context(), tr, "lab"); err != NotAnAgent {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Connect(t.Context(), w.server.Connect(w.bot)); err != NoChannels {
		t.Errorf("no channels: %v", err)
	}
	if _, err := Connect(t.Context(), w.server.Connect(w.bot), "lab"); err != nil {
		t.Errorf("the agent's own: %v", err)
	}
}

type fixedIdentity struct {
	core.Transport
	p core.Principal
}

func (f fixedIdentity) Identity(context.Context) (core.Principal, error) { return f.p, nil }

func TestMissingPartsAreRefused(t *testing.T) {
	w := newWorld(t)
	conn, err := Connect(t.Context(), w.server.Connect(w.bot), "lab")
	if err != nil {
		t.Fatal(err)
	}
	good := Config{Connection: conn, State: w.store, Model: w.model(), Agent: echo(0), Limits: core.DefaultLimits()}
	for name, edit := range map[string]func(*Config){
		"connection": func(c *Config) { c.Connection = nil },
		"state":      func(c *Config) { c.State = nil },
		"model":      func(c *Config) { c.Model = nil },
		"agent":      func(c *Config) { c.Agent = nil },
		"limits":     func(c *Config) { c.Limits = core.Limits{} },
	} {
		c := good
		edit(&c)
		if _, err := New(t.Context(), c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := New(t.Context(), good); err != nil {
		t.Error(err)
	}
}

func TestAnswersOnceInTheThread(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent = echo(0)
		before := w.say("@bot too early")
		stop := w.start()
		chatter := w.say("hello all")
		id := w.say("@bot hi @ana")
		settle(time.Minute)
		follow := w.server.PostReply(w.lab, w.ana, id, "and again")
		aside := w.server.PostReply(w.lab, w.ana, chatter, "not for the agent")
		settle(time.Minute)
		w.wantReplies(before)
		w.wantReplies(id, "re: \uff20bot hi \uff20ana", "re: and again")
		w.wantReplies(chatter)
		w.wantCursor(int64(len(w.all())))
		_, _ = follow, aside
		w.wantStopped(stop, nil)
		// A restart answers nothing again.
		stop = w.start()
		settle(time.Minute)
		if n := len(w.replies(id)); n != 2 {
			t.Errorf("%d replies after a restart", n)
		}
		w.wantStopped(stop, nil)
	})
}

// Order holds in a channel, while channels don't wait for each other.
func TestOrderAndConcurrency(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		other := w.server.AddChannel("other")
		w.server.Join(other, w.bot)
		w.server.Join(other, w.ana)
		w.server.Grant(w.bot, other, "read", "post")
		w.channels = []string{"lab", "other"}
		w.limits.TriggersPerPerson, w.limits.Queue = 100, 100
		var mu sync.Mutex
		var order []string
		running, most := map[int64]int{}, 0
		w.agent = agentFunc(func(ctx context.Context, in core.Invocation) (core.Result, error) {
			ch := in.Trigger.Scope.ChannelID
			mu.Lock()
			running[ch]++
			if running[ch] > 1 {
				t.Error("two at once in one channel")
			}
			most = max(most, running[w.lab]+running[other])
			if ch == w.lab {
				order = append(order, in.Trigger.Text)
			}
			mu.Unlock()
			sleep(ctx, 10*time.Second)
			mu.Lock()
			running[ch]--
			mu.Unlock()
			return core.Result{}, nil
		})
		stop := w.start()
		var want []string
		for i := range 5 {
			text := fmt.Sprintf("@bot %d", i)
			want = append(want, text)
			w.say(text)
			w.server.Post(other, w.ana, core.ChannelAudience, text)
		}
		settle(2 * time.Minute)
		w.wantStopped(stop, nil)
		if !slices.Equal(order, want) {
			t.Errorf("order %q", order)
		}
		if most != 2 {
			t.Errorf("at most %d at once, want 2", most)
		}
	})
}

func TestConcurrencyLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.limits.Concurrent = 2
		w.channels = nil
		var now, most atomic.Int32
		w.agent = agentFunc(func(ctx context.Context, _ core.Invocation) (core.Result, error) {
			most.Store(max(most.Load(), now.Add(1)))
			sleep(ctx, 10*time.Second)
			now.Add(-1)
			return core.Result{}, nil
		})
		var ids []int64
		for i := range 5 {
			name := fmt.Sprint("room", i)
			id := w.server.AddChannel(name)
			w.server.Join(id, w.bot)
			w.server.Join(id, w.ana)
			w.server.Grant(w.bot, id, "read", "post")
			ids, w.channels = append(ids, id), append(w.channels, name)
		}
		stop := w.start()
		for _, id := range ids {
			w.server.Post(id, w.ana, core.ChannelAudience, "@bot go")
		}
		settle(time.Minute)
		w.wantStopped(stop, nil)
		if most.Load() != 2 {
			t.Errorf("%d at once, want 2", most.Load())
		}
	})
}

// died is a world whose process has crashed: nothing it does has any effect.
var errDied = &core.TransportError{Kind: core.TransportUnavailable}

// A crash before and after every step that leaves the process, then a restart
// on the same state file. There is never a second reply, and there always is one
// if nothing had been claimed.
func TestCrashAtEveryStep(t *testing.T) {
	ops := []string{"identity", "resolve", "events", "members", "recent", "claim", "reserve", "chat", "settle", "reply", "finish", "set cursor"}
	// The reader and the worker run at the same time, so the order of all steps
	// can differ. So crash at the nth step of each sort, until there is none.
	for i, n := 0, 1; i < 2*len(ops) && !t.Failed(); n++ {
		target, reached := []string{"before ", "after "}[i%2]+ops[i/2], ""
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			path := statePath(t)
			file := w.openFile(path)
			var mu sync.Mutex
			steps, dead, claimed := 0, false, false
			var kill context.CancelFunc
			step := func(when string) func(string) error {
				return func(op string) error {
					mu.Lock()
					defer mu.Unlock()
					if when == "before" && dead {
						return errDied
					}
					if when == "after" && op == "claim" {
						claimed = true
					}
					if when+" "+op == target {
						if steps++; steps == n {
							dead, reached = true, target
							if kill != nil {
								kill()
							}
						}
					}
					if dead {
						return errDied
					}
					return nil
				}
			}
			h := hooks{step("before"), step("after")}
			w.store = hookedStore{file, h}
			model := mock.New()
			w.provider = hookedProvider{model, h}
			w.wrap = func(tr core.Transport) core.Transport { return hookedTransport{Transport: tr, h: h} }
			// Give the channel a place first, so that every crash is after it.
			if err := file.SetCursor(w.scope(), 0); err != nil {
				t.Fatal(err)
			}
			w.say("chatter")
			id := w.say("@bot hi")

			ctx, cancel := context.WithCancel(context.Background())
			mu.Lock()
			kill = cancel
			mu.Unlock()
			if r, err := w.build(ctx); err == nil {
				ended := make(chan error, 1)
				go func() { ended <- r.Run(ctx) }()
				settle(20 * time.Second)
				cancel()
				<-ended
			}
			cancel()
			if err := file.Close(); err != nil {
				t.Fatal(err)
			}

			before := len(w.replies(id))
			file = w.openFile(path)
			w.store, w.provider, w.wrap = file, model, nil
			stop := w.start()
			settle(time.Minute)
			w.wantStopped(stop, nil)
			after := len(w.replies(id))
			if after > 1 || (!claimed && after != 1) || (claimed && after != before) {
				t.Errorf("crash %s, number %d: %d replies, %d before the restart, claimed %v", target, n, after, before, claimed)
			}
			if calls := len(model.Requests()); calls > 1 {
				t.Errorf("crash %s, number %d: %d model calls", target, n, calls)
			}
			w.wantCursor(int64(len(w.all())))
			if err := file.Close(); err != nil {
				t.Fatal(err)
			}
		})
		if reached == "" {
			if n == 1 {
				t.Errorf("there was no step %q", target)
			}
			i, n = i+1, 0
		}
	}
}

func TestFailureBeforeTheClaimIsRetried(t *testing.T) {
	tests := map[string]error{
		"events": errDied, "recent": errDied, "members": errDied,
		"claim": core.StateUnavailable,
	}
	for op, failure := range tests {
		t.Run(op, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.agent = echo(0)
				var broken atomic.Bool
				var tries atomic.Int32
				h := hooks{before: func(got string) error {
					if got == op && broken.Load() {
						tries.Add(1)
						return failure
					}
					return nil
				}}
				w.store = hookedStore{w.store, h}
				w.wrap = func(tr core.Transport) core.Transport { return hookedTransport{Transport: tr, h: h} }
				stop := w.start()
				broken.Store(true)
				id := w.say("@bot hi")
				settle(5 * time.Minute)
				w.wantReplies(id)
				w.wantCursor(0)
				// Pauses of 1, 2, 4 ... 60 seconds, and not one call after another.
				if n := tries.Load(); n < 5 || n > 25 {
					t.Errorf("%d tries in five minutes", n)
				}
				broken.Store(false)
				settle(2 * time.Minute)
				w.wantReplies(id, "re: \uff20bot hi")
				w.wantCursor(2)
				w.wantStopped(stop, nil)
			})
		})
	}
}

// A message whose turn keeps failing is given up once it is too old.
func TestFailingMessageDoesNotBlockForEver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent = echo(0)
		w.wrap = func(tr core.Transport) core.Transport {
			return hookedTransport{Transport: tr, h: hooks{before: func(op string) error {
				if op == "members" {
					return errDied
				}
				return nil
			}}}
		}
		stop := w.start()
		id := w.say("@bot hi")
		settle(15 * time.Minute)
		w.wantReplies(id)
		w.wantCursor(1)
		w.wantStopped(stop, nil)
	})
}

func TestRetryAfterIsHonoured(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		var calls atomic.Int32
		w.wrap = func(tr core.Transport) core.Transport {
			return hookedTransport{Transport: tr, h: hooks{before: func(op string) error {
				if op != "events" {
					return nil
				}
				calls.Add(1)
				return &core.TransportError{Kind: core.TransportRateLimited, RetryAfter: 1000 * time.Hour}
			}}}
		}
		stop := w.start()
		settle(4 * time.Minute)
		if n := calls.Load(); n != 1 {
			t.Errorf("%d calls before Retry-After ended", n)
		}
		settle(2 * time.Minute) // but it can't ask for more than five minutes
		if n := calls.Load(); n != 2 {
			t.Errorf("%d calls after six minutes", n)
		}
		w.wantStopped(stop, nil)
	})
}

func TestFailureAfterTheClaimIsFinal(t *testing.T) {
	handler := func(f func() (core.Result, error)) func(*world) {
		return func(w *world) {
			var calls atomic.Int32
			w.agent = agentFunc(func(context.Context, core.Invocation) (core.Result, error) {
				if calls.Add(1) == 1 {
					return f()
				}
				return reply("second"), nil
			})
		}
	}
	once := func(w *world, op string) {
		var failed atomic.Bool
		w.agent = agentFunc(func(context.Context, core.Invocation) (core.Result, error) { return reply("second"), nil })
		w.wrap = func(tr core.Transport) core.Transport {
			return hookedTransport{Transport: tr, h: hooks{before: func(got string) error {
				if got == op && !failed.Swap(true) {
					return &core.TransportError{Kind: core.TransportRateLimited}
				}
				return nil
			}}}
		}
	}
	outage := func(k core.ProviderErrorKind) func(*world) {
		return func(w *world) {
			w.provider = mock.New(mock.Step{Err: &core.ProviderError{Kind: k}}, mock.Step{Text: "second", Stop: core.StopEnd})
		}
	}
	tests := map[string]struct {
		set  func(*world)
		want core.Outcome
	}{
		"handler error":        {handler(func() (core.Result, error) { return reply("no"), errors.New("no") }), core.OutcomeFailed},
		"handler panic":        {handler(func() (core.Result, error) { panic("no") }), core.OutcomeFailed},
		"provider outage":      {outage(core.ProviderUnavailable), core.OutcomeFailed},
		"provider rate limit":  {outage(core.ProviderRateLimited), core.OutcomeFailed},
		"refused post":         {func(w *world) { once(w, "reply") }, core.OutcomeFailed},
		"no reply":             {handler(func() (core.Result, error) { return core.Result{}, nil }), core.OutcomeDropped},
		"nothing left to post": {handler(func() (core.Result, error) { return reply(" \u200b "), nil }), core.OutcomeDropped},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				tt.set(w)
				stop := w.start()
				first := w.say("@bot one")
				settle(time.Minute)
				second := w.say("@bot two")
				settle(time.Minute)
				w.wantReplies(first)
				w.wantReplies(second, "second")
				w.wantOutcome(first, tt.want)
				w.wantStopped(stop, nil)
			})
		})
	}
}

// The server took the post, but the answer was lost.
func TestLostReplyIsNotPostedAgain(t *testing.T) {
	for _, kind := range []core.TransportErrorKind{core.TransportTimeout, core.TransportUnavailable, core.TransportBadResponse} {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.agent = echo(0)
			stop := w.start()
			w.server.LoseReplies(kind)
			id := w.say("@bot hi")
			settle(5 * time.Minute)
			w.server.LoseReplies(0)
			settle(5 * time.Minute)
			w.wantStopped(stop, nil)
			stop = w.start()
			settle(5 * time.Minute)
			w.wantReplies(id, "re: \uff20bot hi")
			w.wantOutcome(id, core.OutcomeFailed)
			w.wantStopped(stop, nil)
		})
	}
}

func TestLimitsOnMessages(t *testing.T) {
	t.Run("replies per minute", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.agent, w.limits.RepliesPerMinute, w.limits.TriggersPerPerson = echo(0), 3, 100
			stop := w.start()
			for range 5 {
				w.say("@bot hi")
			}
			settle(30 * time.Second)
			if n := w.count(w.bot); n != 3 {
				t.Errorf("%d replies, want 3", n)
			}
			settle(time.Minute)
			w.say("@bot hi")
			settle(10 * time.Second)
			if n := w.count(w.bot); n != 4 {
				t.Errorf("%d replies a minute later, want 4", n)
			}
			w.wantStopped(stop, nil)
		})
	})
	t.Run("triggers per person", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			bob := w.server.AddPrincipal("bob", core.KindHuman)
			w.server.Join(w.lab, bob)
			w.agent, w.limits.TriggersPerPerson = echo(0), 2
			stop := w.start()
			for range 5 {
				w.say("@bot hi")
			}
			id := w.server.Post(w.lab, bob, core.ChannelAudience, "@bot bob")
			settle(30 * time.Second)
			if n := w.count(w.bot); n != 3 {
				t.Errorf("%d replies, want 2 to ana and 1 to bob", n)
			}
			w.wantReplies(id, "re: \uff20bot bob")
			w.wantCursor(int64(len(w.all())))
			w.wantStopped(stop, nil)
		})
	})
	t.Run("queue", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			// At most two may wait, and only one of each person's.
			w.agent, w.limits.Queue, w.limits.TriggersPerPerson = echo(30*time.Second), 2, 100
			bob, eve := joined(w, "bob", core.KindHuman), joined(w, "eve", core.KindHuman)
			stop := w.start()
			w.say("@bot running")
			settle(5 * time.Second)
			for range 5 {
				w.say("@bot waiting")
			}
			fromBob := w.server.Post(w.lab, bob, core.ChannelAudience, "@bot bob")
			fromEve := w.server.Post(w.lab, eve, core.ChannelAudience, "@bot eve")
			settle(5 * time.Minute)
			if n := w.count(w.bot); n != 3 {
				t.Errorf("%d replies, want 1 running and 2 waiting", n)
			}
			w.wantReplies(fromBob, "re: \uff20bot bob")
			w.wantReplies(fromEve)
			w.wantCursor(int64(len(w.all())))
			w.wantStopped(stop, nil)
		})
	})
	t.Run("input and output", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.agent = agentFunc(func(context.Context, core.Invocation) (core.Result, error) {
				return reply("never take more " + strings.Repeat("x", 5000)), nil
			})
			w.limits.RequestBytes, w.limits.ReplyBytes = 100, 300
			stop := w.start()
			long, id := w.say("@bot "+strings.Repeat("y", 100)), w.say("@bot hi")
			settle(time.Minute)
			w.wantReplies(long)
			got := w.replies(id)
			if len(got) != 1 || len(got[0]) > 300 || !strings.HasSuffix(got[0], "has been cut here.]") {
				t.Errorf("reply %q", got)
			}
			w.wantStopped(stop, nil)
		})
	})
}

func (w *world) count(author int64) int {
	n := 0
	for _, e := range w.all() {
		if e.Author.ID == author {
			n++
		}
	}
	return n
}

func TestShutdownAndDeadlineCancelWork(t *testing.T) {
	t.Run("shutdown", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.provider = mock.New(mock.Step{Delay: time.Hour, Text: "late"})
			stop := w.start()
			running, waiting := w.say("@bot one"), w.say("@bot two")
			settle(10 * time.Second)
			began := time.Now()
			w.wantStopped(stop, nil)
			if d := time.Since(began); d != 0 {
				t.Errorf("shutdown took %v", d)
			}
			w.wantCursor(running)
			// The one that was running is lost, and the one that waited is not.
			w.provider = mock.New()
			stop = w.start()
			settle(10 * time.Second)
			w.wantReplies(running)
			w.wantReplies(waiting, "mock reply")
			w.wantStopped(stop, nil)
		})
	})
	t.Run("deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.limits.HandleTimeout = 20 * time.Second
			w.provider = mock.New(mock.Step{Delay: time.Hour, Text: "late"}, mock.Step{Text: "ok"})
			stop := w.start()
			slow, next := w.say("@bot one"), w.say("@bot two")
			settle(time.Minute)
			w.wantReplies(slow)
			w.wantReplies(next, "ok")
			w.wantStopped(stop, nil)
		})
	})
	t.Run("an answer after the deadline is discarded", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.limits.HandleTimeout = time.Second
			w.agent = agentFunc(func(context.Context, core.Invocation) (core.Result, error) {
				time.Sleep(3 * time.Second)
				return reply("late"), nil
			})
			stop := w.start()
			id := w.say("@bot hi")
			settle(time.Minute)
			w.wantReplies(id)
			w.wantStopped(stop, nil)
		})
	})
}

func TestRefusalsEndTheAgent(t *testing.T) {
	tests := map[string]struct {
		do   func(*world)
		want error
	}{
		"revoked":         {func(w *world) { w.server.Revoke(w.bot) }, core.TransportUnauthorized},
		"grant withdrawn": {func(w *world) { w.server.Grant(w.bot, w.lab) }, core.TransportForbidden},
		"channel recreated": {func(w *world) {
			w.server.RenameChannel(w.lab, "old")
			w.server.Join(w.server.AddChannel("lab"), w.bot)
		}, core.TransportScopeChanged},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				r, err := w.build(ctx)
				if err != nil {
					t.Fatal(err)
				}
				tt.do(w)
				if err := r.Run(ctx); !errors.Is(err, tt.want) { // on its own
					t.Errorf("Run = %v, want %v", err, tt.want)
				}
				if err := r.Run(ctx); err != AlreadyRun {
					t.Errorf("second Run = %v", err)
				}
			})
		})
	}
}

// The agent's name can change while it runs. Its identity can't.
func TestIdentityIsCheckedAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent = echo(0)
		var now atomic.Pointer[core.Principal]
		now.Store(&core.Principal{ID: w.bot, Kind: core.KindAgent, Name: "bot"})
		w.wrap = func(tr core.Transport) core.Transport { return changingIdentity{tr, &now} }
		stop := w.start()
		now.Store(&core.Principal{ID: w.bot, Kind: core.KindAgent, Name: "robot"})
		settle(2 * time.Minute)
		id := w.say("@robot hi")
		settle(10 * time.Second)
		w.wantReplies(id, "re: \uff20robot hi")
		now.Store(&core.Principal{ID: w.bot, Kind: core.KindHuman, Name: "robot"})
		settle(2 * time.Minute)
		w.wantStopped(stop, NotAnAgent)
	})
}

type changingIdentity struct {
	core.Transport
	p *atomic.Pointer[core.Principal]
}

func (c changingIdentity) Identity(context.Context) (core.Principal, error) { return *c.p.Load(), nil }

// switching sends calls to a server that can be replaced by a restored one.
type switching struct {
	core.Transport
	to *atomic.Pointer[core.Transport]
}

func (s switching) Events(ctx context.Context, sc core.Scope, after int64) (core.Page, error) {
	return (*s.to.Load()).Events(ctx, sc, after)
}
func (s switching) Recent(ctx context.Context, sc core.Scope, n int) ([]core.Event, error) {
	return (*s.to.Load()).Recent(ctx, sc, n)
}
func (s switching) Event(ctx context.Context, sc core.Scope, id int64) (*core.Event, error) {
	return (*s.to.Load()).Event(ctx, sc, id)
}
func (s switching) Members(ctx context.Context, sc core.Scope) ([]core.Principal, error) {
	return (*s.to.Load()).Members(ctx, sc)
}
func (s switching) Reply(ctx context.Context, e core.Event, r core.Reply) (int64, error) {
	return (*s.to.Load()).Reply(ctx, e, r)
}

// Conch was restored from a backup while the agent ran, and uses ids again.
func TestHistoryWentBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent = echo(0)
		var to atomic.Pointer[core.Transport]
		w.wrap = func(tr core.Transport) core.Transport {
			if to.Load() == nil {
				to.Store(&tr)
			}
			return switching{tr, &to}
		}
		stop := w.start()
		first := w.say("@bot one")
		w.say("@bot two")
		settle(10 * time.Second)
		w.wantReplies(first, "re: \uff20bot one")
		w.wantCursor(4)

		w.server.SetFaults(memory.Outage)
		settle(10 * time.Second)
		old := newWorld(t) // the same principals and channel, and one message
		old.say("@bot from before the backup")
		tr := old.server.Connect(old.bot)
		if _, err := tr.Resolve(t.Context(), "lab"); err != nil {
			t.Fatal(err)
		}
		w.server.SetFaults()
		to.Store(&tr)
		settle(2 * time.Minute)
		w.wantCursor(1)
		id := old.say("@bot new") // the id that "two" had, or a reply
		settle(10 * time.Second)
		old.wantReplies(1)
		old.wantReplies(id, "re: \uff20bot new")
		w.wantStopped(stop, nil)
	})
}

// The cursor waits for the oldest message that isn't done, whatever finishes
// after it.
func TestCursorNeverSkipsUnfinishedWork(t *testing.T) {
	c := &channel{r: &Runner{c: Config{State: state.NewMemory()}}, scope: newWorld(t).scope(), wake: make(chan struct{}, 1)}
	cursor := func(want int64) {
		t.Helper()
		if err := c.saveCursor(); err != nil {
			t.Fatal(err)
		}
		if got, _, _ := c.r.c.State.Cursor(c.scope); got != want {
			t.Errorf("cursor %d, want %d", got, want)
		}
	}
	ctx := t.Context()
	c.add(ctx, core.Event{ID: 1}, true, false)
	c.add(ctx, core.Event{ID: 3}, false, false)
	c.add(ctx, core.Event{ID: 4}, true, false)
	c.add(ctx, core.Event{ID: 6}, false, false)
	c.add(ctx, core.Event{ID: 7}, false, false)
	c.add(ctx, core.Event{ID: 8}, true, false)
	c.add(ctx, core.Event{ID: 9}, true, false)
	cursor(1)
	// Work may start while earlier work isn't done.
	three, six, seven := c.next(), c.next(), c.next()
	if three.event.ID != 3 || six.event.ID != 6 || seven.event.ID != 7 || c.next() != nil {
		t.Fatal("wrong order")
	}
	c.finished(six)
	cursor(1)
	c.finished(three)
	cursor(6)
	c.finished(seven)
	cursor(9)
	if len(c.items) != 0 {
		t.Errorf("%d items left", len(c.items))
	}
}

// While one answer takes long, a busy channel must not fill the memory.
func TestDoneMessagesTakeNoSpace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent = echo(time.Minute)
		r, err := w.build(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		ended := make(chan error, 1)
		go func() { ended <- r.Run(ctx) }()
		w.say("@bot hi")
		for range 350 { // more than one page at once
			w.say("chatter")
		}
		settle(10 * time.Second)
		c := r.channels[0]
		c.mu.Lock()
		if n := len(c.items); n != 2 {
			t.Errorf("%d items", n)
		}
		c.mu.Unlock()
		settle(2 * time.Minute)
		w.wantReplies(1, "re: \uff20bot hi")
		w.wantCursor(int64(len(w.all())))
		cancel()
		<-ended
	})
}

func TestStrangePages(t *testing.T) {
	for _, f := range []memory.Fault{memory.OverlappingPages, memory.StuckPages} {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.agent = echo(0)
			stop := w.start()
			w.server.SetFaults(f)
			var ids []int64
			for range 4 {
				ids = append(ids, w.say("@bot hi"))
				settle(5 * time.Second)
			}
			settle(time.Minute)
			for _, id := range ids {
				w.wantReplies(id, "re: \uff20bot hi")
			}
			w.wantStopped(stop, nil)
		})
	}
}

// Conch refuses nearly everything to an agent with a bot profile, so trying
// again is pointless. A name that can't be looked up may work again soon.
func TestSeverityOfRefusals(t *testing.T) {
	for kind, want := range map[core.TransportErrorKind]severity{
		core.TransportUnauthorized: endsAgent,
		core.TransportBotProfile:   endsAgent,
		core.TransportForbidden:    endsChannel,
		core.TransportScopeChanged: endsChannel,
		core.TransportUnknownHost:  passes,
		core.TransportBlocked:      passes,
		core.TransportUnavailable:  passes,
	} {
		if got := severityOf(&core.TransportError{Kind: kind}); got != want {
			t.Errorf("%v: %v, want %v", kind, got, want)
		}
	}
}

// While Conch refuses its posts, an agent must not go on sending people's
// messages to the model.
func TestNoModelCallsWithoutLeaveToPost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		p := mock.New()
		w.provider = p
		w.server.Grant(w.bot, w.lab, "read")
		stop := w.start()
		for range 5 {
			w.say("@bot hi")
			settle(10 * time.Second)
		}
		if n := len(p.Requests()); n != 1 {
			t.Errorf("%d model calls, want 1 a minute", n)
		}
		settle(postPause)
		w.say("@bot hi") // it tries again, and is refused
		settle(5 * time.Second)
		w.server.Grant(w.bot, w.lab, "read", "post")
		early := w.say("@bot hi")
		settle(5 * time.Second)
		w.wantReplies(early)
		// The fixed answer costs nothing, and shows that posting works.
		if id := w.say("@bot model"); true {
			settle(5 * time.Second)
			if len(w.replies(id)) != 1 {
				t.Error("no answer to the model command")
			}
		}
		id := w.say("@bot hi")
		settle(5 * time.Second)
		w.wantReplies(id, "mock reply")
		if n := len(p.Requests()); n != 3 {
			t.Errorf("%d model calls, want 3", n)
		}
		w.wantStopped(stop, nil)
	})
}

// Conch allows whispers separately, so a refusal of one kind says nothing about
// the other.
func TestWhispersAndThePostPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.rules.Whispers = true
		whisper, err := core.WhisperAudience(w.ana, w.bot)
		if err != nil {
			t.Fatal(err)
		}
		var refuse atomic.Bool
		w.wrap = func(tr core.Transport) core.Transport {
			return hookedTransport{Transport: tr, h: hooks{before: func(op string) error {
				if op == "reply" && refuse.Load() {
					return &core.TransportError{Kind: core.TransportForbidden}
				}
				return nil
			}}}
		}
		w.server.Grant(w.bot, w.lab, "read", "post", "whisper", "whisper_agent")
		stop := w.start()
		ask := func(audience core.Audience, refused bool) int {
			refuse.Store(refused)
			id := w.server.Post(w.lab, w.ana, audience, "@bot hi")
			settle(5 * time.Second)
			return len(w.replies(id))
		}
		if ask(whisper, true) != 0 || ask(core.ChannelAudience, false) != 1 {
			t.Error("a refused whisper kept the channel from an answer")
		}
		if ask(core.ChannelAudience, true) != 0 || ask(whisper, false) != 1 {
			t.Error("a refused post kept a whisper from an answer")
		}
		if ask(core.ChannelAudience, false) != 0 {
			t.Error("a whisper ended the channel's pause")
		}
		w.wantStopped(stop, nil)
	})
}

// Only a post that succeeds shows that posting is allowed again.
func TestOtherFailureKeepsThePostPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		p := mock.New()
		w.provider = p
		kind := core.TransportForbidden
		w.wrap = func(tr core.Transport) core.Transport {
			return hookedTransport{Transport: tr, h: hooks{before: func(op string) error {
				if op == "reply" {
					return &core.TransportError{Kind: kind}
				}
				return nil
			}}}
		}
		stop := w.start()
		w.say("@bot hi")
		settle(5 * time.Second)
		kind = core.TransportNotFound // the question was deleted meanwhile
		w.say("@bot model")
		settle(5 * time.Second)
		w.say("@bot hi")
		settle(5 * time.Second)
		if n := len(p.Requests()); n != 1 {
			t.Errorf("%d model calls, want 1", n)
		}
		w.wantStopped(stop, nil)
	})
}
