package main

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/internal/livetest"
)

const (
	patience = 20 * time.Second
	poll     = 100 * time.Millisecond
	// quiet is long enough for an agent to have answered.
	quiet = 10 * poll
)

// programs are the agent and Conch.
type programs struct{ agent, conch string }

// TestLive runs the program itself against a real Conch.
func TestLive(t *testing.T) {
	p := programs{conch: livetest.Build(t), agent: build(t, raceFlags...)}
	for name, test := range map[string]func(*testing.T, programs){
		"one answer across restarts": oneAnswer,
		"only its channels":          onlyItsChannels,
		"audiences":                  audiences,
		"revoked":                    revoked,
		"Conch without the agent":    withoutTheAgent,
		"each permission":            eachPermission,
		"rate limit":                 rateLimit,
		"wrong credentials":          wrongCredentials,
		"guide":                      guide,
		"cost":                       cost,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, p)
		})
	}
}

func build(t *testing.T, flags ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "reference")
	args := append([]string{"build", "-buildvcs=false", "-o", path}, flags...)
	if out, err := exec.Command("go", append(args, ".")...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return path
}

// lab is a server with one channel, a person and an agent.
type lab struct {
	*livetest.Server
	programs
	channel, alice, helper int64
	token, state           string // files
}

func newLab(t *testing.T, p programs) *lab {
	s := livetest.Start(t, p.conch)
	l := &lab{
		Server: s, programs: p,
		channel: s.AddChannel("lab"), alice: s.AddPrincipal("alice", core.KindHuman), helper: s.AddPrincipal("helper", core.KindAgent),
		state: filepath.Join(t.TempDir(), "state.db"),
	}
	s.Join(l.channel, l.alice)
	s.Join(l.channel, l.helper)
	s.Grant(l.helper, l.channel, "read", "post")
	l.token = l.newToken(t, l.helper)
	return l
}

func (l *lab) newToken(t *testing.T, id int64) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(l.Credential(id).Reveal()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// ask posts a question whose text must not turn up in a log or the state.
func (l *lab) ask(channel, author int64, a core.Audience) int64 {
	return l.Post(channel, author, a, "@helper SENTINEL question")
}

// watcher sees everything the agent can see, its own answers included.
type watcher struct {
	core.Transport
	scope core.Scope
}

func (l *lab) watch(t *testing.T, channel string) watcher {
	t.Helper()
	tr := l.Connect(l.helper)
	scope, err := tr.Resolve(t.Context(), channel)
	if err != nil {
		t.Fatal(err)
	}
	return watcher{tr, scope}
}

// answers returns the agent's messages by the thread they are in; those outside
// a thread are under zero.
func (w watcher) answers(t *testing.T, agent int64) map[int64][]core.Event {
	t.Helper()
	out := map[int64][]core.Event{}
	es, err := w.Recent(t.Context(), w.scope, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		if e.Author.ID == agent {
			out[e.ThreadRootID] = append(out[e.ThreadRootID], e)
		}
	}
	return out
}

// expect waits until each question has its answer, then makes sure that there
// is no other.
func (w watcher) expect(t *testing.T, agent int64, questions ...int64) {
	t.Helper()
	for end := time.Now().Add(patience); ; time.Sleep(20 * time.Millisecond) {
		got, missing := w.answers(t, agent), 0
		for _, q := range questions {
			if len(got[q]) == 0 {
				missing++
			}
		}
		if missing == 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("%d of %d questions have no answer", missing, len(questions))
		}
	}
	time.Sleep(quiet)
	got := w.answers(t, agent)
	for _, q := range questions {
		if len(got[q]) != 1 {
			t.Errorf("question %d has %d answers", q, len(got[q]))
		}
		delete(got, q)
	}
	for thread, es := range got {
		t.Errorf("%d messages in thread %d, which nobody asked for", len(es), thread)
	}
}

// process is a running agent.
type process struct {
	cmd   *exec.Cmd
	log   *buffer
	ended chan struct{}
	err   error // once ended
}

type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// launch starts the agent without waiting until it is ready. When the test ends
// it is stopped, and nothing private may be in its log or its state.
func (l *lab) launch(t *testing.T, more ...string) *process {
	t.Helper()
	token, err := os.ReadFile(l.token)
	if err != nil {
		t.Fatal(err)
	}
	args := append([]string{"-server", l.URL(), "-channel", "lab", "-token-file", l.token, "-state", l.state, "-poll", poll.String()}, more...)
	p := &process{cmd: exec.Command(l.agent, args...), log: &buffer{}, ended: make(chan struct{})}
	p.cmd.Env = []string{} // it needs nothing from it
	p.cmd.Stdout, p.cmd.Stderr = p.log, p.log
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		p.err = p.cmd.Wait()
		close(p.ended)
	}()
	t.Cleanup(func() {
		p.cmd.Process.Kill()
		<-p.ended
		files, err := filepath.Glob(l.state + "*")
		if err != nil {
			t.Error(err)
		}
		kept := p.log.String()
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Error(err)
			}
			kept += string(b)
		}
		for what, text := range map[string]string{"a question": "SENTINEL", "an answer": "stand-in", "the token": string(token)} {
			if strings.Contains(kept, text) {
				t.Errorf("%s is in the log or the state", what)
			}
		}
		if t.Failed() {
			t.Logf("the agent's log:\n%s", p.log)
		}
	})
	return p
}

func (l *lab) start(t *testing.T, more ...string) *process {
	t.Helper()
	p := l.launch(t, more...)
	p.waitFor(t, "msg=ready")
	return p
}

func (p *process) waitFor(t *testing.T, text string) {
	t.Helper()
	for end := time.Now().Add(patience); !strings.Contains(p.log.String(), text); time.Sleep(10 * time.Millisecond) {
		select {
		case <-p.ended:
			if !strings.Contains(p.log.String(), text) {
				t.Fatalf("the agent ended before %q: %v", text, p.err)
			}
		default:
		}
		if time.Now().After(end) {
			t.Fatalf("no %q in the agent's log", text)
		}
	}
}

// exits waits for the agent to end by itself, for the reason given.
func (p *process) exits(t *testing.T, code int, reason error) {
	t.Helper()
	select {
	case <-p.ended:
	case <-time.After(patience):
		t.Fatalf("the agent still runs; it should have stopped with %v", reason)
	}
	if got := p.cmd.ProcessState.ExitCode(); got != code || !strings.Contains(p.log.String(), reason.Error()) {
		t.Errorf("exit code %d, want %d and %v", got, code, reason)
	}
}

func (p *process) stop(t *testing.T, s syscall.Signal) {
	t.Helper()
	if err := p.cmd.Process.Signal(s); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.ended:
	case <-time.After(patience):
		t.Fatalf("the agent ignored %v", s)
	}
	if s == syscall.SIGTERM && p.err != nil {
		t.Errorf("asked to stop, it ended with %v", p.err)
	}
}

func oneAnswer(t *testing.T, p programs) {
	l := newLab(t, p)
	w := l.watch(t, "lab")
	l.ask(l.channel, l.alice, core.ChannelAudience) // from before it ever ran
	a := l.start(t)
	first := l.ask(l.channel, l.alice, core.ChannelAudience)
	l.Post(l.channel, l.alice, core.ChannelAudience, "not for the agent: helper")
	w.expect(t, l.helper, first)

	a.stop(t, syscall.SIGTERM)
	second := l.ask(l.channel, l.alice, core.ChannelAudience) // while it is stopped
	a = l.start(t)
	w.expect(t, l.helper, first, second)

	a.stop(t, syscall.SIGKILL) // right after it answered
	asked := make(chan bool, 1)
	a = l.start(t, "-ollama", stuckModel(t, asked), "-model", "m")
	w.expect(t, l.helper, first, second)

	// Killed while the model is busy. Nobody can tell from outside whether an
	// answer was posted, so the claim makes this question's one attempt final.
	l.ask(l.channel, l.alice, core.ChannelAudience)
	select {
	case <-asked:
	case <-time.After(patience):
		t.Fatal("the model wasn't asked")
	}
	a.stop(t, syscall.SIGKILL)
	a = l.start(t)
	a.waitFor(t, "already claimed")
	third := l.ask(l.channel, l.alice, core.ChannelAudience)
	w.expect(t, l.helper, first, second, third)

	l.Stop() // Conch goes away and comes back
	a.waitFor(t, "read failed")
	l.Restart()
	fourth := l.ask(l.channel, l.alice, core.ChannelAudience)
	w.expect(t, l.helper, first, second, third, fourth)

	// Another copy with the same state would answer everything twice.
	l.launch(t).exits(t, exitRetry, core.StateLocked)
}

// stuckModel is an Ollama that says when it is asked and never answers.
func stuckModel(t *testing.T, asked chan<- bool) string {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if body, err := io.ReadAll(r.Body); err != nil || !strings.Contains(string(body), "SENTINEL question") {
			t.Errorf("the model wasn't shown the question, %v", err)
		}
		asked <- true
		<-r.Context().Done() // the agent is gone
	}))
	t.Cleanup(s.Close)
	return s.URL
}

func onlyItsChannels(t *testing.T, p programs) {
	l := newLab(t, p)
	// It may read and answer here, but wasn't told to.
	other := l.AddChannel("other")
	l.Join(other, l.alice)
	l.Join(other, l.helper)
	l.Grant(l.helper, other, "read", "post")
	l.start(t)
	l.ask(other, l.alice, core.ChannelAudience)
	l.watch(t, "lab").expect(t, l.helper, l.ask(l.channel, l.alice, core.ChannelAudience))
	l.watch(t, "other").expect(t, l.helper)

	// It was told to, but may not. Conch hides a channel from those outside it.
	l.AddChannel("private")
	member := l.AddChannel("member")
	l.Join(member, l.helper)
	for channel, reason := range map[string]error{
		"private": core.TransportNotFound, "none": core.TransportNotFound, "member": core.TransportForbidden,
	} {
		t.Run(channel, func(t *testing.T) {
			alone := *l
			alone.state = filepath.Join(t.TempDir(), "state.db")
			alone.launch(t, "-channel", channel).exits(t, exitRefuse, reason)
		})
	}
}

func audiences(t *testing.T, p programs) {
	l := newLab(t, p)
	bot := l.AddPrincipal("other-bot", core.KindAgent)
	l.Join(l.channel, bot)
	l.Grant(bot, l.channel, "read", "post")
	net := l.AddNet(l.channel)
	l.JoinNet(net, l.alice, false)
	l.JoinNet(net, l.helper, false)
	// Conch would let it answer all of these.
	l.Grant(l.helper, l.channel, "read", "post", "post_net", "whisper", "whisper_agent")
	l.start(t)
	whisper, err := core.WhisperAudience(l.alice, l.helper)
	if err != nil {
		t.Fatal(err)
	}
	inNet, err := core.NetAudience(net)
	if err != nil {
		t.Fatal(err)
	}
	l.ask(l.channel, l.alice, whisper)
	l.ask(l.channel, l.alice, inNet)
	// Even an agent that answers others does so only after a person spoke.
	l.Post(l.channel, l.alice, core.ChannelAudience, "a person was here")
	l.ask(l.channel, bot, core.ChannelAudience)
	l.watch(t, "lab").expect(t, l.helper, l.ask(l.channel, l.alice, core.ChannelAudience))
}

func revoked(t *testing.T, p programs) {
	l := newLab(t, p)
	a := l.start(t)
	first := l.ask(l.channel, l.alice, core.ChannelAudience)
	l.watch(t, "lab").expect(t, l.helper, first)
	l.Revoke(l.helper)
	a.exits(t, exitRefuse, core.TransportUnauthorized)
	second := l.ask(l.channel, l.alice, core.ChannelAudience)
	l.launch(t).exits(t, exitRefuse, core.TransportUnauthorized)
	l.watch(t, "lab").expect(t, l.helper, first)

	l.token = l.newToken(t, l.helper)
	l.start(t)
	l.watch(t, "lab").expect(t, l.helper, first, second)
}

func withoutTheAgent(t *testing.T, p programs) {
	l := newLab(t, p)
	bob := l.AddPrincipal("bob", core.KindHuman)
	l.Join(l.channel, bob)
	a := l.start(t)
	question := l.ask(l.channel, l.alice, core.ChannelAudience)
	w := l.watch(t, "lab")
	w.expect(t, l.helper, question)
	a.stop(t, syscall.SIGKILL)

	l.PostReply(l.channel, bob, question, "in the agent's thread")
	l.CLI(l.alice, "send", "lab", "to everybody")
	edited := l.Post(l.channel, bob, core.ChannelAudience, "typo")
	l.Edit(edited, "corrected")
	l.Remove(l.Post(l.channel, bob, core.ChannelAudience, "removed"))
	l.ask(l.channel, bob, core.ChannelAudience) // nobody answers
	l.Stop()
	l.Restart()
	es, err := w.Recent(t.Context(), w.scope, 100)
	if err != nil {
		t.Fatal(err)
	}
	texts := ""
	for _, e := range es {
		texts += e.Text + "\n"
	}
	for _, want := range []string{"in the agent's thread", "to everybody", "corrected"} {
		if !strings.Contains(texts, want) {
			t.Errorf("%q is missing", want)
		}
	}
	w.expect(t, l.helper, question)
}

// eachPermission takes away one permission at a time. The agent must stop or
// stay silent, never find another way, and work again once it is given back.
func eachPermission(t *testing.T, p programs) {
	all := []string{"messages.read", "messages.post"}
	for name, c := range map[string]struct {
		take, give func(*lab)
		canStart   bool
	}{
		"read in the channel": {
			take: func(l *lab) { l.Grant(l.helper, l.channel, "post") },
			give: func(l *lab) { l.Grant(l.helper, l.channel, "read", "post") },
		},
		"post in the channel": {
			take:     func(l *lab) { l.Grant(l.helper, l.channel, "read") },
			give:     func(l *lab) { l.Grant(l.helper, l.channel, "read", "post") },
			canStart: true,
		},
		"messages.read": {
			take: func(l *lab) { l.Allow(l.helper, all[1]) },
			give: func(l *lab) { l.Allow(l.helper, all...) },
		},
		"messages.post": {
			take:     func(l *lab) { l.Allow(l.helper, all[0]) },
			give:     func(l *lab) { l.Allow(l.helper, all...) },
			canStart: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLab(t, p)
			a := l.start(t)
			c.take(l)
			refused := l.ask(l.channel, l.alice, core.ChannelAudience)
			if c.canStart {
				// The refusal is final for this question, and the agent goes on.
				a.waitFor(t, core.TransportForbidden.Error())
			} else {
				a.exits(t, exitRefuse, core.TransportForbidden)
				l.launch(t).exits(t, exitRefuse, core.TransportForbidden)
			}
			c.give(l)
			w := l.watch(t, "lab")
			if !c.canStart {
				l.start(t)
				w.expect(t, l.helper, refused) // it never saw it, so it can still answer
				return
			}
			// It would leave the model alone for a minute, but this command needs
			// none, and shows it that posting works again.
			disclosed := l.Post(l.channel, l.alice, core.ChannelAudience, "@helper model")
			w.expect(t, l.helper, disclosed)
			w.expect(t, l.helper, disclosed, l.ask(l.channel, l.alice, core.ChannelAudience))
		})
	}
}

func rateLimit(t *testing.T, p programs) {
	l := newLab(t, p)
	l.LimitRate(l.helper, "messages.post", 1, time.Hour)
	a := l.start(t)
	w := l.watch(t, "lab")
	first := l.ask(l.channel, l.alice, core.ChannelAudience)
	w.expect(t, l.helper, first)
	l.ask(l.channel, l.alice, core.ChannelAudience)
	a.waitFor(t, core.TransportRateLimited.Error())
	w.expect(t, l.helper, first)
}

func wrongCredentials(t *testing.T, p programs) {
	l := newLab(t, p)
	good := l.token
	l.token = l.newToken(t, l.alice)
	l.launch(t).exits(t, exitRefuse, errors.New("not_an_agent"))
	l.token = filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(l.token, []byte("conch_wrong"), 0o600); err != nil {
		t.Fatal(err)
	}
	l.launch(t).exits(t, exitRefuse, core.TransportUnauthorized)

	// The state of one agent is refused to another.
	l.token = good
	l.start(t).stop(t, syscall.SIGTERM)
	bot := l.AddPrincipal("other-bot", core.KindAgent)
	l.Join(l.channel, bot)
	l.Grant(bot, l.channel, "read", "post")
	l.token = l.newToken(t, bot)
	l.launch(t).exits(t, exitRefuse, core.StateMismatch)
}
