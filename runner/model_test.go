package runner

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/provider/mock"
	"github.com/njdaniel/conch-agents/state"
)

type identified struct {
	core.Provider
	id core.ProviderIdentity
}

func (p identified) Identity() core.ProviderIdentity { return p.id }

func TestHostedModelNeedsAnOptIn(t *testing.T) {
	const there = "https://models.example/v1"
	for _, tt := range []struct {
		name    string
		hosting core.Hosting
		allow   string
		want    error
	}{
		{"local", core.HostingLocal, "", nil},
		{"hosted", core.HostingHosted, "", HostedNotAllowed},
		{"unknown counts as hosted", 0, "", HostedNotAllowed},
		{"another destination", core.HostingHosted, "https://models.example/v2", HostedNotAllowed},
		{"this one", core.HostingHosted, there, nil},
	} {
		p := identified{mock.New(), core.ProviderIdentity{Adapter: "a", Endpoint: there, Model: "big", Hosting: tt.hosting}}
		m, err := NewModel(ModelConfig{Provider: p, Budget: state.NewMemoryBudget(), AllowHosted: tt.allow,
			DailyTokens: 1 << 30, InputBytes: 1000, OutputTokens: 100})
		if err != tt.want {
			t.Errorf("%s: %v, want %v", tt.name, err, tt.want)
		}
		if err == nil && strings.Contains(m.Disclosure(), "Hosting: hosted") != (tt.hosting != core.HostingLocal) {
			t.Errorf("%s: %q", tt.name, m.Disclosure())
		}
	}
	// A provider without an endpoint can't be opted in to by leaving it empty.
	p := identified{mock.New(), core.ProviderIdentity{}}
	if _, err := NewModel(ModelConfig{Provider: p, Budget: state.NewMemoryBudget(), DailyTokens: 1 << 30, InputBytes: 1, OutputTokens: 1}); err != HostedNotAllowed {
		t.Errorf("nameless provider: %v", err)
	}
}

func TestModelLimitsAreRequired(t *testing.T) {
	for _, c := range []ModelConfig{
		{InputBytes: 0, OutputTokens: 100, DailyTokens: 1 << 30},
		{InputBytes: 100, OutputTokens: 0, DailyTokens: 1 << 30},
		{InputBytes: 100, OutputTokens: 100, DailyTokens: 0},
		{InputBytes: 100, OutputTokens: 100, DailyTokens: 200},
	} {
		c.Provider, c.Budget = mock.New(), state.NewMemoryBudget()
		if _, err := NewModel(c); err != BadModelLimits {
			t.Errorf("%d, %d, %d: %v", c.InputBytes, c.OutputTokens, c.DailyTokens, err)
		}
	}
}

// ask is a request that reserves the same number of tokens each time.
var ask = core.ChatRequest{Messages: []core.ChatMessage{{Text: "ping"}}, MaxOutputTokens: 100}

func budgeted(t *testing.T, p core.Provider, b state.Budget, calls int64) *Model {
	t.Helper()
	m, err := NewModel(ModelConfig{Provider: p, Budget: b, InputBytes: 4, OutputTokens: 100, DailyTokens: calls * core.ReserveTokens(ask)})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func wantLimited(t *testing.T, err error, retry time.Duration) {
	t.Helper()
	var e *core.ProviderError
	if !errors.As(err, &e) || e.Kind != core.ProviderRateLimited || e.RetryAfter != retry {
		t.Errorf("error %v (%+v), want rate limited for %v", err, e, retry)
	}
}

func TestDailyTokensWithConcurrentCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := mock.New(mock.Step{Delay: time.Minute, Text: "pong"}) // reports no usage
		m := budgeted(t, p, state.NewMemoryBudget(), 3)
		var wg sync.WaitGroup
		for range 10 {
			wg.Go(func() { _, _ = m.Chat(context.Background(), ask) })
		}
		wg.Wait()
		if n := len(p.Requests()); n != 3 {
			t.Errorf("%d calls reached the model, want 3", n)
		}
		// Without usage the whole reservation stays charged, until midnight.
		_, err := m.Chat(context.Background(), ask)
		midnight := time.Unix((core.Day(time.Now())+1)*86400, 0)
		wantLimited(t, err, time.Until(midnight))
		time.Sleep(time.Until(midnight) - 1)
		_, err = m.Chat(context.Background(), ask)
		wantLimited(t, err, 1)
		time.Sleep(time.Nanosecond)
		if _, err = m.Chat(context.Background(), ask); err != nil {
			t.Errorf("after midnight: %v", err)
		}
	})
}

// A call that runs over midnight is settled on the day that it was charged to.
func TestCallOverMidnight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		usage := &core.Usage{InputTokens: 1, OutputTokens: 1}
		m := budgeted(t, mock.New(mock.Step{Delay: time.Minute, Text: "pong", Usage: usage}), state.NewMemoryBudget(), 1)
		b := m.c.Budget
		midnight := time.Unix((core.Day(time.Now())+1)*86400, 0)
		time.Sleep(time.Until(midnight) - time.Second)
		if _, err := m.Chat(context.Background(), ask); err != nil {
			t.Fatal(err)
		}
		if ok, err := b.Reserve(core.Day(time.Now()), m.c.DailyTokens, m.c.DailyTokens); !ok || err != nil {
			t.Error("the new day was charged")
		}
		if ok, _ := b.Reserve(core.Day(time.Now())-1, m.c.DailyTokens-1, m.c.DailyTokens); ok {
			t.Error("the old day wasn't charged")
		}
		if ok, _ := b.Reserve(core.Day(time.Now())-1, m.c.DailyTokens-2, m.c.DailyTokens); !ok {
			t.Error("the old day didn't get the rest back")
		}
	})
}

func TestFailedCallStaysCharged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := mock.New(mock.Step{Err: &core.ProviderError{Kind: core.ProviderUnavailable}}, mock.Step{Text: "pong"})
		m := budgeted(t, p, state.NewMemoryBudget(), 1)
		if _, err := m.Chat(context.Background(), ask); !errors.Is(err, core.ProviderUnavailable) {
			t.Fatal(err)
		}
		time.Sleep(time.Minute) // until the provider may be asked again
		if _, err := m.Chat(context.Background(), ask); !errors.Is(err, core.ProviderRateLimited) || len(p.Requests()) != 1 {
			t.Errorf("a second call: %v, %d requests", err, len(p.Requests()))
		}
	})
}

// A call that never reached the provider cost nothing, however often it fails.
func TestUnsentCallIsNotCharged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		unsent := mock.Step{Err: &core.ProviderError{Kind: core.ProviderUnavailable, NotSent: true}}
		p := mock.New(unsent, unsent, unsent, mock.Step{Text: "pong"})
		m := budgeted(t, p, state.NewMemoryBudget(), 1)
		for range 3 {
			if _, err := m.Chat(context.Background(), ask); !errors.Is(err, core.ProviderUnavailable) {
				t.Fatal(err)
			}
			time.Sleep(time.Minute)
		}
		if _, err := m.Chat(context.Background(), ask); err != nil {
			t.Errorf("after the outage: %v", err)
		}
	})
}

// During an outage only few calls may be tried, because each can be charged.
func TestOutageIsNotTriedByEveryQuestion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		down := mock.Step{Err: &core.ProviderError{Kind: core.ProviderUnavailable}}
		p := mock.New(down, down, down, down, mock.Step{Text: "pong"}, down, mock.Step{Text: "pong"})
		m := budgeted(t, p, state.NewMemoryBudget(), 100)
		var at []time.Duration
		start := time.Now()
		for time.Since(start) < 18*time.Second {
			before := len(p.Requests())
			_, _ = m.Chat(context.Background(), ask)
			if len(p.Requests()) > before {
				at = append(at, time.Since(start))
			}
			time.Sleep(100 * time.Millisecond)
		}
		// Pauses of 1, 2, 4 and 8 seconds, of which it waits for the short
		// ones. The answer ends them, so the next is of 1 second again.
		for i := range at {
			at[i] = at[i].Round(time.Second)
		}
		at = slices.Compact(at)
		want := []time.Duration{0, 1, 3, 7, 15, 16, 17, 18}
		for i := range want {
			want[i] *= time.Second
		}
		if !slices.Equal(at, want) {
			t.Errorf("called after %v, want %v", at, want)
		}
	})
}

// One person's slow questions must not add up to a long pause for the others.
func TestTimeoutsPauseOnlyBriefly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		slow := mock.Step{Err: &core.ProviderError{Kind: core.ProviderTimeout}}
		down := mock.Step{Err: &core.ProviderError{Kind: core.ProviderUnavailable}}
		p := mock.New(slow, slow, slow, slow, slow, slow, down, mock.Step{Text: "pong"})
		m := budgeted(t, p, state.NewMemoryBudget(), 100)
		for i := range 8 {
			start := time.Now()
			_, err := m.Chat(context.Background(), ask)
			if waited := time.Since(start); (i > 0 && waited <= 0) || waited > 2*time.Second || (i == 7) != (err == nil) {
				t.Errorf("call %d waited %v: %v", i, waited, err)
			}
		}
	})
}

// People can cause these by what they write, so they must not hold up others.
func TestContentCannotCauseAPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := mock.New(mock.Step{Err: &core.ProviderError{Kind: core.ProviderBadResponse}},
			mock.Step{Err: &core.ProviderError{Kind: core.ProviderRefused}}, mock.Step{Text: "pong"})
		m := budgeted(t, p, state.NewMemoryBudget(), 100)
		start := time.Now()
		_, _ = m.Chat(context.Background(), ask)
		_, _ = m.Chat(context.Background(), ask)
		if _, err := m.Chat(context.Background(), ask); err != nil || time.Since(start) > 0 {
			t.Errorf("%v after %v", err, time.Since(start))
		}
	})
}

func TestCallsTogetherCountAsOneFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		down := mock.Step{Delay: time.Second, Err: &core.ProviderError{Kind: core.ProviderUnavailable}}
		p := mock.New(down, down, down, down, mock.Step{Text: "pong"})
		m := budgeted(t, p, state.NewMemoryBudget(), 100)
		var calls sync.WaitGroup
		for range 4 {
			calls.Go(func() { _, _ = m.Chat(context.Background(), ask) })
		}
		calls.Wait()
		start := time.Now()
		if _, err := m.Chat(context.Background(), ask); err != nil || time.Since(start) > 2*time.Second {
			t.Errorf("%v after %v", err, time.Since(start))
		}
	})
}

func TestStopWhileWaitingForTheProvider(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := mock.New(mock.Step{Err: &core.ProviderError{Kind: core.ProviderRateLimited, RetryAfter: 4 * time.Second}}, mock.Step{Text: "pong"})
		m := budgeted(t, p, state.NewMemoryBudget(), 2)
		_, _ = m.Chat(context.Background(), ask)
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(time.Second, cancel)
		start := time.Now()
		if _, err := m.Chat(ctx, ask); err == nil || time.Since(start) != time.Second {
			t.Errorf("%v after %v", err, time.Since(start))
		}
		// It took nothing from the budget, which has room for one more.
		if _, err := m.Chat(context.Background(), ask); err != nil {
			t.Error(err)
		}
	})
}

// Somebody who stops their own request must not silence the agent for others.
func TestStoppedCallIsNotAnOutage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := mock.New(mock.Step{Delay: time.Hour}, mock.Step{Text: "pong"})
		m := budgeted(t, p, state.NewMemoryBudget(), 100)
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(time.Second, cancel)
		_, _ = m.Chat(ctx, ask)
		next := time.Now()
		if _, err := m.Chat(context.Background(), ask); err != nil || time.Since(next) > 0 {
			t.Errorf("the next call ended after %v with %v", time.Since(next), err)
		}
	})
}

func TestSettledCallGivesTheRestBack(t *testing.T) {
	p := mock.New(mock.Step{Text: "pong", Usage: &core.Usage{InputTokens: 5, OutputTokens: 2}})
	m := budgeted(t, p, state.NewMemoryBudget(), 1)
	if _, err := m.Chat(t.Context(), ask); err != nil {
		t.Fatal(err)
	}
	if ok, err := m.c.Budget.Reserve(core.Day(time.Now()), m.c.DailyTokens-7, m.c.DailyTokens); !ok || err != nil {
		t.Error("more than 7 tokens stayed charged")
	}
}

func TestModelRefusesBeforeCalling(t *testing.T) {
	p := mock.New()
	m := budgeted(t, p, state.NewMemoryBudget(), 2)
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	long, unlimited := ask, ask
	long.System, unlimited.MaxOutputTokens = "x", 0
	for name, call := range map[string]func() error{
		"too long":        func() error { _, err := m.Chat(t.Context(), long); return err },
		"no output limit": func() error { _, err := m.Chat(t.Context(), unlimited); return err },
		"cancelled":       func() error { _, err := m.Chat(ended, ask); return err },
		"budget unusable": func() error {
			c := m.c
			c.Budget = brokenBudget{}
			_, err := (&Model{c: c, log: m.log}).Chat(t.Context(), ask)
			return err
		},
	} {
		if call() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if n := len(p.Requests()); n != 0 {
		t.Fatalf("%d calls reached the model", n)
	}
	greedy := ask
	greedy.MaxOutputTokens = 1 << 20
	if _, err := m.Chat(t.Context(), greedy); err != nil {
		t.Fatal(err)
	}
	if got := p.Requests()[0].MaxOutputTokens; got != 100 {
		t.Errorf("asked for %d tokens, want the operator's 100", got)
	}
}

type brokenBudget struct{}

func (brokenBudget) Reserve(int64, int64, int64) (bool, error) { return true, core.StateUnavailable }
func (brokenBudget) Settle(int64, int64, int64) error          { return core.StateUnavailable }

func TestProviderIsLeftAloneWhenItAsks(t *testing.T) {
	for _, kind := range []core.ProviderErrorKind{core.ProviderRateLimited, core.ProviderUnavailable} {
		synctest.Test(t, func(t *testing.T) {
			p := mock.New(mock.Step{Err: &core.ProviderError{Kind: kind, RetryAfter: 30 * time.Second}}, mock.Step{Text: "pong"})
			m := budgeted(t, p, state.NewMemoryBudget(), 100)
			_, _ = m.Chat(context.Background(), ask)
			time.Sleep(20 * time.Second)
			_, err := m.Chat(context.Background(), ask)
			wantLimited(t, err, 10*time.Second)
			if n := len(p.Requests()); n != 1 {
				t.Errorf("%v: %d calls", kind, n)
			}
			time.Sleep(10 * time.Second)
			if _, err := m.Chat(context.Background(), ask); err != nil {
				t.Errorf("%v: %v", kind, err)
			}
		})
	}
}

// The agent dies during a model call. After a restart that call still counts.
func TestDailyTokensSurviveARestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		path := statePath(t)
		file := w.openFile(path)
		p := mock.New(mock.Step{Delay: time.Hour})
		ctx, cancel := context.WithCancel(context.Background())
		go func() { time.Sleep(time.Second); cancel() }()
		_, _ = budgeted(t, p, file, 1).Chat(ctx, ask)
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		file = w.openFile(path)
		defer func() { _ = file.Close() }()
		if _, err := budgeted(t, p, file, 1).Chat(context.Background(), ask); !errors.Is(err, core.ProviderRateLimited) {
			t.Errorf("after the restart: %v", err)
		}
		if n := len(p.Requests()); n != 1 {
			t.Errorf("%d calls reached the model", n)
		}
	})
}
