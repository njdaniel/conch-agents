package runner

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/provider/mock"
)

func TestModelCommandDoesNotCallTheModel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		p := mock.New()
		w.provider = p
		stop := w.start()
		id := w.say("@bot model")
		settle(10 * time.Second)
		got := strings.Join(w.replies(id), "\n---\n")
		for _, want := range []string{"AI agent", "Model: " + p.Identity().Model, "Destination: " + p.Identity().Endpoint, "Hosting: local"} {
			if !strings.Contains(got, want) {
				t.Errorf("no %q in %q", want, got)
			}
		}
		if n := len(p.Requests()); n != 0 {
			t.Errorf("%d model calls", n)
		}
		w.wantStopped(stop, nil)
	})
}

// One message is with the model and one waits when the stop command comes.
func TestStopWhileTheModelIsRunning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.provider = mock.New(mock.Step{Delay: time.Hour, Text: "late"}, mock.Step{Text: "ok"})
		w.limits.HandleTimeout = 2 * time.Hour
		stop := w.start()
		running, waiting := w.say("@bot one"), w.say("@bot two")
		settle(10 * time.Second)
		w.wantCursor(0)
		command := w.say("@bot stop")
		settle(3 * time.Second) // one poll, and not the model's hour
		w.wantCursor(command)
		next := w.say("@bot three")
		settle(10 * time.Second)
		w.wantReplies(running)
		w.wantReplies(waiting)
		w.wantReplies(command)
		w.wantReplies(next, "ok")
		for _, id := range []int64{running, waiting} {
			w.wantOutcome(id, core.OutcomeDropped)
		}
		w.wantStopped(stop, nil)
	})
}

func TestStopOnTheSamePageComesFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		p := mock.New()
		w.provider = p
		stop := w.start()
		settle(time.Second)
		id, _ := w.say("@bot one"), w.say("@bot stop")
		settle(time.Minute)
		w.wantReplies(id)
		w.wantCursor(2)
		if n := len(p.Requests()); n != 0 {
			t.Errorf("%d model calls", n)
		}
		w.wantStopped(stop, nil)
	})
}

func TestWhoCanStop(t *testing.T) {
	tests := map[string]struct {
		by      func(*world) int64
		stopped bool
	}{
		"another member": {func(w *world) int64 { return joined(w, "bob", core.KindHuman) }, true},
		"another agent": {func(w *world) int64 {
			id := joined(w, "eve", core.KindAgent)
			w.server.Grant(id, w.lab, "read", "post")
			return id
		}, false},
		"a guest": {func(w *world) int64 { return w.server.AddGuest(w.lab, "gus") }, false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.agent = echo(20 * time.Second)
				by := tt.by(w)
				stop := w.start()
				id := w.say("@bot hi")
				settle(5 * time.Second)
				w.server.Post(w.lab, by, core.ChannelAudience, "@bot stop")
				settle(time.Minute)
				if tt.stopped {
					w.wantReplies(id)
				} else {
					w.wantReplies(id, "re: \uff20bot hi")
				}
				w.wantStopped(stop, nil)
			})
		})
	}
}

func joined(w *world, name string, kind core.Kind) int64 {
	id := w.server.AddPrincipal(name, kind)
	w.server.Join(w.lab, id)
	return id
}

// Once posting has begun, the reply is recorded as what it is.
func TestStopWhilePostingIsTooLate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent = echo(0)
		w.wrap = func(tr core.Transport) core.Transport {
			return hookedTransport{Transport: tr, h: hooks{before: func(op string) error {
				if op == "reply" {
					time.Sleep(10 * time.Second)
				}
				return nil
			}}}
		}
		stop := w.start()
		id := w.say("@bot hi")
		settle(5 * time.Second)
		w.say("@bot stop")
		settle(time.Minute)
		w.wantReplies(id, "re: \uff20bot hi")
		if w.store.Finish(w.scope(), id, core.OutcomeDropped, 0) == nil {
			t.Error("no outcome was stored")
		}
		if err := w.store.Finish(w.scope(), id, core.OutcomeReplied, 3); err != nil {
			t.Errorf("not recorded as replied: %v", err)
		}
		w.wantStopped(stop, nil)
	})
}

// Two agents may answer each other here, and always do.
func TestTwoAgentsStop(t *testing.T) {
	// The cap counts what came before the message being answered. Both agents
	// answer the person at once, so one answer more than the cap can be posted:
	// two to the person, and one to each of the first most-1 agent messages.
	const most, bound = 4, 4 + 1
	for name, unreadable := range map[string]int64{"all readable": 0, "third unreadable": 3, "fourth unreadable": 4, "fifth unreadable": 5} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.rules = core.TriggerRules{MaxAgentTurns: most}
				// Only the cap may stop them.
				w.limits.RepliesPerMinute, w.limits.TriggersPerPerson, w.limits.Queue = 1000, 1000, 1000
				w.agent = echo(0)
				w.wrap = func(tr core.Transport) core.Transport {
					return hookedTransport{Transport: tr, edit: func(e *core.Event) {
						if e.ID == unreadable {
							*e = core.Event{ID: e.ID}
						}
					}}
				}
				eve := *w
				eve.bot = joined(w, "eve", core.KindAgent)
				w.server.Grant(eve.bot, w.lab, "read", "post")
				eve.store = newMemoryStore()
				eve.agent = echo(5 * time.Second)

				stop, stopEve := w.start(), eve.start()
				w.say("@bot @eve talk to each other")
				settle(30 * time.Minute)
				n := w.count(w.bot) + w.count(eve.bot)
				if n > bound {
					t.Errorf("%d agent messages in a row, want at most %d", n, bound)
				}
				if unreadable == 0 && (n < 3 || w.count(w.bot) == 0 || w.count(eve.bot) == 0) {
					t.Errorf("%d agent messages: they never answered each other", n)
				}
				w.wantStopped(stop, nil)
				w.wantStopped(stopEve, nil)
			})
		})
	}
}

// By default another agent's message is no trigger at all.
func TestAgentsAreIgnoredByDefault(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent = echo(0)
		eve := joined(w, "eve", core.KindAgent)
		w.server.Grant(eve, w.lab, "read", "post")
		stop := w.start()
		w.server.Post(w.lab, eve, core.ChannelAudience, "@bot hi")
		settle(time.Minute)
		if n := w.count(w.bot); n != 0 {
			t.Errorf("%d replies", n)
		}
		w.wantStopped(stop, nil)
	})
}

// A prompt holds nothing from another channel, or from before a guest came.
func TestPromptHoldsOnlyWhatTheAskerCanSee(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		p := mock.New()
		w.provider = p
		ops := w.server.AddChannel("ops")
		w.server.Join(ops, w.bot)
		w.server.Join(ops, w.ana)
		w.server.Grant(w.bot, ops, "read", "post")
		w.channels = []string{"lab", "ops"}
		stop := w.start()
		w.server.Post(ops, w.ana, core.ChannelAudience, "OTHER-CHANNEL")
		w.say("BEFORE-THE-GUEST")
		guest := w.server.AddGuest(w.lab, "gus")
		w.say("AFTER-THE-GUEST")
		whisper, err := core.WhisperAudience(w.ana, w.bot)
		if err != nil {
			t.Fatal(err)
		}
		w.server.Grant(w.bot, w.lab, "read", "post", "whisper", "whisper_agent")
		w.server.Post(w.lab, w.ana, whisper, "WHISPERED")
		w.server.Post(w.lab, guest, core.ChannelAudience, "@bot hi")
		settle(10 * time.Second)
		w.say("@bot hi")
		settle(10 * time.Second)
		asked := p.Requests()
		if len(asked) != 2 {
			t.Fatalf("%d model calls\n%s", len(asked), w.logs)
		}
		for i, want := range []map[string]bool{
			{"OTHER-CHANNEL": false, "WHISPERED": false, "AFTER-THE-GUEST": true, "BEFORE-THE-GUEST": false},
			{"OTHER-CHANNEL": false, "WHISPERED": false, "AFTER-THE-GUEST": true, "BEFORE-THE-GUEST": true},
		} {
			all := asked[i].System
			for _, m := range asked[i].Messages {
				all += "\n" + m.Text
			}
			for text, there := range want {
				if strings.Contains(all, text) != there {
					t.Errorf("request %d: %s is there: %v", i, text, !there)
				}
			}
		}
		w.wantStopped(stop, nil)
	})
}
