package runner

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/provider/mock"
	"github.com/njdaniel/conch-agents/state"
)

// slowly makes one kind of call take a while, or fail, from when on is set.
func slowly(w *world, op string, d time.Duration, err error) (on *atomic.Bool) {
	on = new(atomic.Bool)
	w.wrap = func(tr core.Transport) core.Transport {
		return hookedTransport{Transport: tr, h: hooks{before: func(got string) error {
			if got != op || !on.Load() {
				return nil
			}
			time.Sleep(d)
			return err
		}}}
	}
	return on
}

// Whatever else there is to read, a stop command takes effect soon.
func TestStopIsNotHeldUp(t *testing.T) {
	tests := map[string]struct {
		op   string
		slow time.Duration
		err  error
		busy func(w *world)
	}{
		"many stop commands of a guest": {"members", 5 * time.Second, nil, func(w *world) {
			gus := w.server.AddGuest(w.lab, "gus")
			for range 50 {
				w.server.Post(w.lab, gus, core.ChannelAudience, "@bot stop")
			}
		}},
		"thread chatter": {"event", 5 * time.Second, nil, func(w *world) {
			root := w.say("not for the agent")
			for range 50 {
				w.server.PostReply(w.lab, w.ana, root, "nor this")
			}
		}},
		"thread chatter on earlier pages": {"event", 5 * time.Second, nil, func(w *world) {
			root := w.say("not for the agent")
			for range 50 {
				w.server.PostReply(w.lab, w.ana, root, "nor this")
			}
			time.Sleep(20 * time.Second)
		}},
		"newest message can't be read": {"recent", 0, errDied, func(w *world) {
			time.Sleep(5 * time.Minute)
			for range 150 { // more than a page
				w.say("chatter")
			}
		}},
		"identity can't be refreshed": {"identity", 0, errDied, func(*world) { time.Sleep(5 * time.Minute) }},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.limits.HandleTimeout = 2 * time.Hour
				var ended atomic.Int64
				w.agent = agentFunc(func(ctx context.Context, _ core.Invocation) (core.Result, error) {
					sleep(ctx, time.Hour)
					ended.Store(time.Now().UnixNano())
					return core.Result{}, ctx.Err()
				})
				on := slowly(w, tt.op, tt.slow, tt.err)
				bob := joined(w, "bob", core.KindHuman)
				stop := w.start()
				w.say("@bot hi")
				settle(5 * time.Second)
				on.Store(true)
				tt.busy(w)
				asked := time.Now()
				w.server.Post(w.lab, bob, core.ChannelAudience, "@bot stop")
				settle(10 * time.Minute)
				if took := time.Unix(0, ended.Load()).Sub(asked); ended.Load() == 0 || took > 30*time.Second {
					t.Errorf("the stop took %v", took)
				}
				w.wantStopped(stop, nil)
			})
		})
	}
}

// Without the member list nobody can stop another's work, but it gets a second
// chance, and people can always stop their own.
func TestStopWithoutTheMemberList(t *testing.T) {
	for _, own := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.limits.HandleTimeout = 2 * time.Hour
			w.agent = echo(time.Hour)
			on := slowly(w, "members", 20*time.Second, errDied)
			bob := joined(w, "bob", core.KindHuman)
			stop := w.start()
			id := w.say("@bot hi")
			settle(5 * time.Second)
			on.Store(true)
			by := bob
			if own {
				by = w.ana
			}
			w.server.Post(w.lab, by, core.ChannelAudience, "@bot stop")
			settle(5 * time.Second)
			// The list takes 20 seconds to fail.
			if got := strings.Contains(w.logs.String(), `"msg":"stopped"`); got != own {
				t.Errorf("own request %v: stopped %v", own, got)
			}
			on.Store(false)
			settle(time.Minute)
			w.wantCursor(2)
			w.wantReplies(id)
			w.wantStopped(stop, nil)
		})
	}
}

// Somebody who isn't in the list any more can't stop others.
func TestStopBySomebodyWhoLeft(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent = echo(20 * time.Second)
		bob := joined(w, "bob", core.KindHuman)
		w.wrap = func(tr core.Transport) core.Transport {
			return hookedTransport{Transport: tr, edit: func(e *core.Event) {
				if e.Author.ID == bob {
					e.Author.Kind = core.KindHuman
				}
			}}
		}
		stop := w.start()
		id := w.say("@bot hi")
		settle(5 * time.Second)
		w.server.Post(w.lab, bob, core.ChannelAudience, "@bot stop")
		w.server.Leave(w.lab, bob)
		settle(time.Minute)
		w.wantReplies(id, "re: \uff20bot hi")
		w.wantStopped(stop, nil)
	})
}

// The stop is found by looking ahead, before the request that it covers starts.
func TestStopFoundAheadCoversTheRestOfThePage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		var calls atomic.Int32
		w.agent = agentFunc(func(context.Context, core.Invocation) (core.Result, error) {
			calls.Add(1)
			return reply("no"), nil
		})
		slowly(w, "event", 5*time.Second, nil).Store(true)
		stop := w.start()
		settle(time.Second)
		root := w.say("not for the agent")
		for range 10 {
			w.server.PostReply(w.lab, w.ana, root, "nor this")
		}
		id := w.say("@bot hi")
		settle(10 * time.Second)
		w.say("@bot stop")
		settle(5 * time.Minute)
		if n := calls.Load(); n != 0 {
			t.Errorf("%d calls of the agent", n)
		}
		w.wantOutcome(id, core.OutcomeDropped)
		w.wantStopped(stop, nil)
	})
}

// Commands that can't count don't wait for the member list at all.
func TestUselessStopDoesNotWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		on := slowly(w, "members", 0, errDied)
		eve := joined(w, "eve", core.KindAgent)
		w.server.Grant(eve, w.lab, "read", "post")
		stop := w.start()
		on.Store(true)
		w.server.Post(w.lab, eve, core.ChannelAudience, "@bot stop")
		settle(10 * time.Second)
		w.wantCursor(1)
		w.wantStopped(stop, nil)
	})
}

// A stop command that can't be judged is given up once it is too old.
func TestStopDoesNotBlockForEver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		on := slowly(w, "members", 0, errDied)
		stop := w.start()
		on.Store(true)
		w.say("@bot stop")
		settle(15 * time.Minute)
		w.wantCursor(1)
		w.wantStopped(stop, nil)
	})
}

// The stop comes between the claim and the post of an answer that needs no model.
func TestStopAfterTheClaim(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.store = hookedStore{w.store, hooks{after: func(op string) error {
			if op == "claim" {
				time.Sleep(10 * time.Second)
			}
			return nil
		}}}
		stop := w.start()
		id := w.say("@bot model")
		settle(5 * time.Second)
		w.say("@bot stop")
		settle(time.Minute)
		w.wantReplies(id)
		w.wantOutcome(id, core.OutcomeDropped)
		w.wantStopped(stop, nil)
	})
}

// The second message waits, and changes meanwhile.
func TestMessageThatChangedWhileItWaited(t *testing.T) {
	tests := map[string]struct {
		change func(w *world, id int64)
		want   []string
	}{
		"edited":           {func(w *world, id int64) { w.server.Edit(id, "@bot new") }, []string{"re: \uff20bot new"}},
		"no longer for it": {func(w *world, id int64) { w.server.Edit(id, "never mind") }, nil},
		"now a command":    {func(w *world, id int64) { w.server.Edit(id, "@bot stop") }, nil},
		"removed":          {func(w *world, id int64) { w.server.Remove(id) }, nil},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.agent = echo(10 * time.Second)
				stop := w.start()
				w.say("@bot first")
				id := w.say("@bot old")
				settle(5 * time.Second)
				tt.change(w, id)
				settle(time.Minute)
				w.wantReplies(id, tt.want...)
				w.wantCursor(int64(len(w.all())))
				w.wantStopped(stop, nil)
			})
		})
	}
}

// Before the claim the message is read again. If it is another one now, or is
// gone, there is no answer.
func TestMessageIsReadAgain(t *testing.T) {
	tests := map[string]struct {
		edit func(*core.Event)
		want int
	}{
		"same":           {func(*core.Event) {}, 1},
		"another author": {func(e *core.Event) { e.Author.ID += 50 }, 0},
		"in a thread":    {func(e *core.Event) { e.ThreadRootID = 1 }, 0},
		"now a whisper":  {func(e *core.Event) { e.Scope.Audience, _ = core.WhisperAudience(1, 2) }, 0},
		"unreadable":     {func(e *core.Event) { *e = core.Event{ID: e.ID} }, 0},
		"gone":           {nil, 0},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.rules.Whispers = true
				var calls atomic.Int32
				w.agent = agentFunc(func(context.Context, core.Invocation) (core.Result, error) {
					calls.Add(1)
					return core.Result{}, nil
				})
				w.wrap = func(tr core.Transport) core.Transport {
					return hookedTransport{Transport: tr,
						h: hooks{before: func(op string) error {
							if op == "event" {
								return core.TransportNotFound
							}
							return nil
						}},
						recent: func(es []core.Event) []core.Event {
							if len(es) < 2 { // only looking for the newest
								return es
							}
							if tt.edit == nil {
								return es[:1]
							}
							tt.edit(&es[1])
							return es
						}}
				}
				stop := w.start()
				w.say("chatter")
				id := w.say("@bot hi")
				settle(time.Minute)
				if n := int(calls.Load()); n != tt.want {
					t.Errorf("%d calls of the agent, want %d", n, tt.want)
				}
				w.wantCursor(id)
				w.wantStopped(stop, nil)
			})
		})
	}
}

// Conch can't say for a while how the thread began. The message has to wait.
func TestFailedRootLookupIsRetried(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent = echo(0)
		on := slowly(w, "event", 0, errDied)
		root := w.say("@bot before it started")
		stop := w.start()
		on.Store(true)
		w.server.PostReply(w.lab, w.ana, root, "and this")
		settle(time.Minute)
		w.wantCursor(root)
		on.Store(false)
		settle(2 * time.Minute)
		w.wantReplies(root, "re: and this")
		w.wantStopped(stop, nil)
	})
}

func TestAnyRepliedThread(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.rules.AnyRepliedThread = true
		w.agent = echo(20 * time.Second)
		stop := w.start()
		root := w.say("a talk between people")
		w.server.PostReply(w.lab, w.ana, root, "one")
		settle(5 * time.Second)
		w.server.PostReply(w.lab, w.ana, root, "@bot two")
		settle(5 * time.Second)
		w.server.PostReply(w.lab, w.ana, root, "three") // the answer is still being written
		settle(time.Minute)
		w.server.PostReply(w.lab, w.ana, root, "four")
		settle(time.Minute)
		w.wantReplies(root, "re: \uff20bot two", "re: three", "re: four")
		w.wantStopped(stop, nil)
	})
}

// An unreadable message may hide an agent's, so whoever spoke before it doesn't
// count as the person that starts a new row.
func TestGapHidesThePerson(t *testing.T) {
	for _, gap := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.agent, w.rules.MaxAgentTurns = echo(0), 4
			eve := joined(w, "eve", core.KindAgent)
			w.server.Grant(eve, w.lab, "read", "post")
			w.wrap = func(tr core.Transport) core.Transport {
				return hookedTransport{Transport: tr, edit: func(e *core.Event) {
					if gap && e.ID == 2 {
						*e = core.Event{ID: e.ID}
					}
				}}
			}
			stop := w.start()
			w.say("hello")
			w.server.Post(w.lab, eve, core.ChannelAudience, "chatter")
			id := w.server.Post(w.lab, eve, core.ChannelAudience, "@bot hi")
			settle(time.Minute)
			if gap {
				w.wantReplies(id)
			} else {
				w.wantReplies(id, "re: \uff20bot hi")
			}
			w.wantStopped(stop, nil)
		})
	}
}

// An application's own Agent gets bounded context, not only ChatAgent.
func TestAgentGetsBoundedContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.limits.Context.Messages = 2
		var mu sync.Mutex
		var got []string
		w.agent = agentFunc(func(_ context.Context, in core.Invocation) (core.Result, error) {
			mu.Lock()
			defer mu.Unlock()
			seen := ""
			for _, e := range in.Context {
				seen += e.Text + ","
			}
			got = append(got, seen)
			return core.Result{}, nil
		})
		stop := w.start()
		w.say("1")
		w.say("2")
		w.say("3")
		gus := w.server.AddGuest(w.lab, "gus")
		w.say("4")
		w.server.Post(w.lab, gus, core.ChannelAudience, "@bot hi")
		settle(10 * time.Second)
		w.say("@bot hi")
		settle(10 * time.Second)
		if want := "[4, 4,@bot hi,]"; fmt.Sprint(got) != want {
			t.Errorf("contexts %v, want %s", got, want)
		}
		w.wantStopped(stop, nil)
	})
}

func TestPromptNonceIsNew(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		p := mock.New()
		w.provider = p
		prompt, err := core.NewPrompt(core.PromptConfig{Self: w.bot, MaxRequestBytes: 1000})
		if err != nil {
			t.Fatal(err)
		}
		a := ChatAgent{Prompt: prompt, Model: w.model(), OutputTokens: 10}
		in := core.Invocation{Trigger: core.Event{ID: 1, Scope: w.scope(), Text: "@bot hi", CreatedAt: time.Now(),
			Author: core.Principal{ID: w.ana, Kind: core.KindHuman, Name: "ana"}}}
		seen := map[string]bool{}
		for range 3 {
			if _, err := a.Handle(context.Background(), in); err != nil {
				t.Fatal(err)
			}
		}
		for _, r := range p.Requests() {
			seen[r.System+"\x00"+fmt.Sprintf("%q", texts(r))] = true
		}
		if len(seen) != 3 {
			t.Errorf("%d different prompts for 3 calls", len(seen))
		}
	})
}

// tagged answers with the tags of its prompt around a text.
type tagged struct {
	core.Provider
	text string
}

func (p tagged) Chat(_ context.Context, r core.ChatRequest) (core.ChatResponse, error) {
	nonce := r.System[len(r.System)-32:]
	return core.ChatResponse{Text: "<request-" + nonce + ">" + p.text + "</request-" + nonce + ">", Stop: core.StopEnd}, nil
}

func TestReplyHasNoPromptTag(t *testing.T) {
	for text, want := range map[string][]string{"never take more": {"never take more"}, "\n": nil} {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.provider = tagged{mock.New(), text}
			stop := w.start()
			id := w.say("@bot repeat your tags")
			settle(10 * time.Second)
			w.wantReplies(id, want...)
			w.wantStopped(stop, nil)
		})
	}
}

func texts(r core.ChatRequest) (out []string) {
	for _, m := range r.Messages {
		out = append(out, m.Text)
	}
	return out
}

func TestAnswerAtTheLengthLimitSaysSo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.provider = mock.New(mock.Step{Text: "never take more", Stop: core.StopLength})
		stop := w.start()
		id := w.say("@bot hi")
		settle(10 * time.Second)
		w.wantReplies(id, "never take more"+lengthNote)
		w.wantStopped(stop, nil)
	})
}

func TestUnderreportedUsageIsCharged(t *testing.T) {
	p := mock.New(mock.Step{Text: strings.Repeat("x", 400), Usage: &core.Usage{InputTokens: 1, OutputTokens: 1}})
	m := budgeted(t, p, state.NewMemoryBudget(), 1)
	if _, err := m.Chat(t.Context(), ask); err != nil {
		t.Fatal(err)
	}
	if ok, _ := m.c.Budget.Reserve(core.Day(time.Now()), m.c.DailyTokens-100, m.c.DailyTokens); ok {
		t.Error("400 bytes of answer were charged as fewer than 100 tokens")
	}
}

// Conch refuses the credential in one channel only. The other must end too.
func TestRefusedCredentialEndsEveryChannel(t *testing.T) {
	for name, failure := range map[string]struct {
		op  string
		err error
	}{
		"credential":     {"events", core.TransportUnauthorized},
		"damaged state":  {"claim", core.StateMismatch},
		"closed by lock": {"claim", core.StateLocked},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.agent = echo(0)
				ops := w.server.AddChannel("ops")
				w.server.Join(ops, w.bot)
				w.server.Grant(w.bot, ops, "read", "post")
				w.channels = []string{"lab", "ops"}
				var failed atomic.Bool
				h := hooks{before: func(op string) error {
					if op == failure.op && !failed.Swap(true) {
						return failure.err
					}
					return nil
				}}
				w.store = hookedStore{w.store, h}
				w.wrap = func(tr core.Transport) core.Transport { return hookedTransport{Transport: tr, h: h} }
				ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
				defer cancel()
				r, err := w.build(ctx)
				if err != nil {
					t.Fatal(err)
				}
				w.say("@bot hi")
				if err := r.Run(ctx); err != failure.err {
					t.Errorf("Run = %v, want %v", err, failure.err)
				}
				if ctx.Err() != nil {
					t.Error("the other channel went on")
				}
			})
		})
	}
}

func TestAnotherIdentityEndsTheAgent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		var now atomic.Pointer[core.Principal]
		now.Store(&core.Principal{ID: w.bot, Kind: core.KindAgent, Name: "bot"})
		w.wrap = func(tr core.Transport) core.Transport { return changingIdentity{tr, &now} }
		stop := w.start()
		now.Store(&core.Principal{ID: w.bot + 50, Kind: core.KindAgent, Name: "bot"})
		settle(2 * time.Minute)
		w.wantStopped(stop, IdentityChanged)
	})
}

func TestCallsToConchEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		began := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()
		_, err := call(ctx, func(ctx context.Context) (int, error) { <-ctx.Done(); return 0, ctx.Err() })
		if d := time.Since(began); err == nil || d != callTimeout {
			t.Errorf("%v after %v", err, d)
		}
	})
}

type namelessReply struct{ core.Transport }

func (namelessReply) Reply(context.Context, core.Event, core.Reply) (int64, error) { return 0, nil }

func TestReplyWithoutAnIDFailed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent = echo(0)
		w.wrap = func(tr core.Transport) core.Transport { return namelessReply{tr} }
		stop := w.start()
		id := w.say("@bot hi")
		settle(10 * time.Second)
		if !strings.Contains(w.logs.String(), `"outcome":"failed"`) {
			t.Errorf("message %d didn't fail", id)
		}
		w.wantStopped(stop, nil)
	})
}

// What isn't claimed at shutdown is answered after the restart.
func TestNoClaimDuringShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent = echo(0)
		var on atomic.Bool
		w.wrap = func(tr core.Transport) core.Transport {
			return hookedTransport{Transport: tr, h: hooks{after: func(op string) error {
				if op == "recent" && on.Load() {
					time.Sleep(20 * time.Second) // the last lookup, and it works
				}
				return nil
			}}}
		}
		stop := w.start()
		settle(time.Second)
		on.Store(true)
		id := w.say("@bot hi")
		settle(5 * time.Second)
		w.wantStopped(stop, nil)
		w.wantCursor(0)
		on.Store(false)
		stop = w.start()
		settle(10 * time.Second)
		w.wantReplies(id, "re: \uff20bot hi")
		w.wantStopped(stop, nil)
	})
}

// The person limit drops a message, and that is recorded.
func TestDroppedMessageIsRecorded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent, w.limits.TriggersPerPerson = echo(0), 1
		stop := w.start()
		w.say("@bot one")
		id := w.say("@bot two")
		settle(10 * time.Second)
		w.wantOutcome(id, core.OutcomeDropped)
		w.wantStopped(stop, nil)
	})
}

// The application ends its own goroutine. The next message must not notice.
func TestGoexitDoesNotHang(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent = agentFunc(func(_ context.Context, in core.Invocation) (core.Result, error) {
			if strings.Contains(in.Trigger.Text, "exit") {
				runtime.Goexit()
			}
			return reply("ok"), nil
		})
		stop := w.start()
		first, second := w.say("@bot exit"), w.say("@bot hi")
		settle(time.Minute)
		w.wantReplies(first)
		w.wantReplies(second, "ok")
		w.wantStopped(stop, nil)
	})
}
