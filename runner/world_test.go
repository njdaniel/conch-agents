package runner

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/provider/mock"
	"github.com/njdaniel/conch-agents/state"
	"github.com/njdaniel/conch-agents/state/sqlite"
	"github.com/njdaniel/conch-agents/transport/memory"
)

// The tests run in synctest bubbles. Time there is fake, and a goroutine that
// outlives its test makes it fail, so each also checks that nothing is left.

const instance = "https://conch.example"

// store is everything that has to survive a restart.
type store interface {
	core.State
	state.Budget
}

type memoryStore struct {
	*state.Memory
	*state.MemoryBudget
}

// world is a pretend server with one agent, bot, in the channel lab.
type world struct {
	t             *testing.T
	server        *memory.Server
	lab, bot, ana int64
	store         store
	logs          *safeBuffer

	// What the next start uses.
	agent    core.Agent
	provider core.Provider
	channels []string
	rules    core.TriggerRules
	limits   core.Limits
	daily    int64
	poll     time.Duration
	wrap     func(core.Transport) core.Transport
}

func newWorld(t *testing.T) *world {
	s := memory.New(instance, core.DefaultCommunity)
	w := &world{
		t: t, server: s, lab: s.AddChannel("lab"),
		bot: s.AddPrincipal("bot", core.KindAgent), ana: s.AddPrincipal("ana", core.KindHuman),
		store: newMemoryStore(), logs: &safeBuffer{},
		provider: mock.New(), channels: []string{"lab"}, limits: core.DefaultLimits(), daily: 1 << 40,
	}
	s.Join(w.lab, w.bot)
	s.Join(w.lab, w.ana)
	s.Grant(w.bot, w.lab, "read", "post")
	return w
}

func newMemoryStore() store { return memoryStore{state.NewMemory(), state.NewMemoryBudget()} }

func (w *world) scope() core.Scope {
	return core.Scope{Instance: instance, Community: core.DefaultCommunity, ChannelID: w.lab, Audience: core.ChannelAudience}
}

func (w *world) logger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(w.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

func (w *world) model() *Model {
	w.t.Helper()
	m, err := NewModel(ModelConfig{Provider: w.provider, Budget: w.store, DailyTokens: w.daily,
		InputBytes: 32 << 10, OutputTokens: 100, Logger: w.logger()})
	if err != nil {
		w.t.Fatal(err)
	}
	return m
}

func (w *world) build(ctx context.Context) (*Runner, error) {
	tr := w.server.Connect(w.bot)
	if w.wrap != nil {
		tr = w.wrap(tr)
	}
	conn, err := Connect(ctx, tr, w.channels...)
	if err != nil {
		return nil, err
	}
	model := w.model()
	agent := w.agent
	if agent == nil {
		p, err := core.NewPrompt(core.PromptConfig{Self: w.bot, Context: w.limits.Context, MaxRequestBytes: 32 << 10})
		if err != nil {
			return nil, err
		}
		agent = ChatAgent{Prompt: p, Model: model, OutputTokens: 100}
	}
	return New(ctx, Config{Connection: conn, State: w.store, Model: model, Agent: agent,
		Rules: w.rules, Limits: w.limits, PollEvery: w.poll, Logger: w.logger()})
}

// start runs the agent. stop ends it and returns what Run returned.
func (w *world) start() (stop func() error) {
	w.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	r, err := w.build(ctx)
	if err != nil {
		cancel()
		w.t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- r.Run(ctx) }()
	return sync.OnceValue(func() error { cancel(); return <-ended })
}

func (w *world) say(text string) int64 {
	return w.server.Post(w.lab, w.ana, core.ChannelAudience, text)
}

// all returns every message in the lab, as ana sees them.
func (w *world) all() []core.Event {
	w.t.Helper()
	tr := w.server.Connect(w.ana)
	s, err := tr.Resolve(context.Background(), "lab")
	if err != nil {
		w.t.Fatal(err)
	}
	var out []core.Event
	for after := int64(0); ; {
		p, err := tr.Events(context.Background(), s, after)
		if err != nil {
			w.t.Fatal(err)
		}
		for _, e := range p.Events {
			if len(out) == 0 || e.ID > out[len(out)-1].ID { // pages can repeat messages
				out = append(out, e)
			}
		}
		// A page that doesn't move on would repeat for ever: see StuckPages.
		if p.NextAfter <= after {
			return out
		}
		after = p.NextAfter
	}
}

// replies returns the texts that the bot posted in a thread.
func (w *world) replies(root int64) []string {
	w.t.Helper()
	var out []string
	for _, e := range w.all() {
		if e.Author.ID == w.bot && e.ThreadRootID == root {
			out = append(out, e.Text)
		}
	}
	return out
}

func (w *world) wantReplies(root int64, want ...string) {
	w.t.Helper()
	if got := w.replies(root); !slices.Equal(got, want) {
		w.t.Errorf("replies to %d: %q, want %q\n%s", root, got, want, w.logs)
	}
}

func (w *world) wantCursor(want int64) {
	w.t.Helper()
	if got, _, err := w.store.Cursor(w.scope()); err != nil || got != want {
		w.t.Errorf("cursor = %d, %v; want %d", got, err, want)
	}
}

// wantOutcome checks what is stored about a message. The State refuses another
// outcome than the stored one, but takes any if there is none yet.
func (w *world) wantOutcome(id int64, want core.Outcome) {
	w.t.Helper()
	other := core.OutcomeFailed
	if want == other {
		other = core.OutcomeDropped
	}
	if w.store.Finish(w.scope(), id, other, 0) == nil {
		w.t.Errorf("no outcome was stored for message %d", id)
	} else if err := w.store.Finish(w.scope(), id, want, 0); err != nil {
		w.t.Errorf("the outcome of message %d isn't %v", id, want)
	}
}

func (w *world) wantStopped(stop func() error, want error) {
	w.t.Helper()
	if err := stop(); err != want {
		w.t.Errorf("Run = %v, want %v", err, want)
	}
}

// settle lets fake time pass, so that everything that will happen does.
func settle(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func (w *world) openFile(path string) *sqlite.Store {
	w.t.Helper()
	s, err := sqlite.Open(path, sqlite.Config{Instance: instance, Community: core.DefaultCommunity,
		AgentID: w.bot, Channels: map[string]int64{"lab": w.lab}})
	if err != nil {
		w.t.Fatal(err)
	}
	return s
}

func statePath(t *testing.T) string { return filepath.Join(t.TempDir(), "state.db") }

type agentFunc func(context.Context, core.Invocation) (core.Result, error)

func (f agentFunc) Handle(ctx context.Context, in core.Invocation) (core.Result, error) {
	return f(ctx, in)
}

func reply(text string) core.Result { return core.Result{Reply: &core.Reply{Text: text}} }

// echo answers each message with its own text, after a while.
func echo(d time.Duration) agentFunc {
	return func(ctx context.Context, in core.Invocation) (core.Result, error) {
		sleep(ctx, d)
		return reply("re: " + in.Trigger.Text), ctx.Err()
	}
}

type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

var _ io.Writer = (*safeBuffer)(nil)

// hooks is called around every step that reaches outside the process. before
// can prevent the step, and after can hide that it worked.
type hooks struct {
	before, after func(op string) error
}

func around[T any](h hooks, op string, f func() (T, error)) (T, error) {
	var zero T
	if h.before != nil {
		if err := h.before(op); err != nil {
			return zero, err
		}
	}
	v, err := f()
	if err == nil && h.after != nil {
		if err := h.after(op); err != nil {
			return zero, err
		}
	}
	return v, err
}

type hookedTransport struct {
	core.Transport
	h hooks
	// edit changes the events that are read.
	edit func(*core.Event)
	// recent, if set, replaces what Recent returns.
	recent func([]core.Event) []core.Event
}

func (t hookedTransport) edited(es []core.Event) []core.Event {
	for i := range es {
		if t.edit != nil {
			t.edit(&es[i])
		}
	}
	return es
}

func (t hookedTransport) Identity(ctx context.Context) (core.Principal, error) {
	return around(t.h, "identity", func() (core.Principal, error) { return t.Transport.Identity(ctx) })
}
func (t hookedTransport) Resolve(ctx context.Context, name string) (core.Scope, error) {
	return around(t.h, "resolve", func() (core.Scope, error) { return t.Transport.Resolve(ctx, name) })
}
func (t hookedTransport) Events(ctx context.Context, s core.Scope, after int64) (core.Page, error) {
	return around(t.h, "events", func() (core.Page, error) {
		p, err := t.Transport.Events(ctx, s, after)
		p.Events = t.edited(p.Events)
		return p, err
	})
}
func (t hookedTransport) Event(ctx context.Context, s core.Scope, id int64) (*core.Event, error) {
	return around(t.h, "event", func() (*core.Event, error) { return t.Transport.Event(ctx, s, id) })
}
func (t hookedTransport) Recent(ctx context.Context, s core.Scope, n int) ([]core.Event, error) {
	return around(t.h, "recent", func() ([]core.Event, error) {
		es, err := t.Transport.Recent(ctx, s, n)
		if t.recent != nil {
			es = t.recent(es)
		}
		return t.edited(es), err
	})
}
func (t hookedTransport) Members(ctx context.Context, s core.Scope) ([]core.Principal, error) {
	return around(t.h, "members", func() ([]core.Principal, error) { return t.Transport.Members(ctx, s) })
}
func (t hookedTransport) Reply(ctx context.Context, to core.Event, r core.Reply) (int64, error) {
	return around(t.h, "reply", func() (int64, error) { return t.Transport.Reply(ctx, to, r) })
}

type hookedStore struct {
	store
	h hooks
}

func only(err error) (struct{}, error) { return struct{}{}, err }

func (s hookedStore) SetCursor(sc core.Scope, id int64) error {
	_, err := around(s.h, "set cursor", func() (struct{}, error) { return only(s.store.SetCursor(sc, id)) })
	return err
}
func (s hookedStore) Claim(sc core.Scope, id, root int64) (bool, error) {
	return around(s.h, "claim", func() (bool, error) { return s.store.Claim(sc, id, root) })
}
func (s hookedStore) Finish(sc core.Scope, id int64, o core.Outcome, r int64) error {
	_, err := around(s.h, "finish", func() (struct{}, error) { return only(s.store.Finish(sc, id, o, r)) })
	return err
}
func (s hookedStore) Reserve(day, n, limit int64) (bool, error) {
	return around(s.h, "reserve", func() (bool, error) { return s.store.Reserve(day, n, limit) })
}
func (s hookedStore) Settle(day, reserved, used int64) error {
	_, err := around(s.h, "settle", func() (struct{}, error) { return only(s.store.Settle(day, reserved, used)) })
	return err
}

type hookedProvider struct {
	core.Provider
	h hooks
}

func (p hookedProvider) Chat(ctx context.Context, r core.ChatRequest) (core.ChatResponse, error) {
	return around(p.h, "chat", func() (core.ChatResponse, error) { return p.Provider.Chat(ctx, r) })
}
