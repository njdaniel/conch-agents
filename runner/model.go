package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/state"
)

// ModelConfig is the operator's choice of model and what it may cost.
type ModelConfig struct {
	Provider core.Provider
	Budget   state.Budget // state/sqlite's Store is one
	// AllowHosted opts in to a hosted model, and must equal the Endpoint in the
	// provider's Identity. A provider that doesn't say where it runs counts as
	// hosted. This repeats provider.NewEndpoint's check, for providers that
	// don't use it.
	AllowHosted string

	// DailyTokens is the most to use from midnight to midnight UTC. Each call
	// first reserves the most it can use, which counts every byte of the prompt
	// as a token, and gets the rest back afterwards. So the last calls of a day
	// can be refused although a little is left.
	DailyTokens  int64
	InputBytes   int // the largest request, instructions included
	OutputTokens int // the most that one call may ask for

	Logger *slog.Logger // nil logs nothing
}

// Model is a core.Provider that stays within the operator's limits. Give it to
// the application's Agent instead of the provider itself: calls that go around
// it are neither limited nor counted.
type Model struct {
	c        ModelConfig
	identity core.ProviderIdentity
	log      *slog.Logger

	mu        sync.Mutex
	notBefore time.Time // leave the provider alone until then
	failures  int       // in a row
}

var _ core.Provider = (*Model)(nil)

// NewModel checks the settings without calling the model.
func NewModel(c ModelConfig) (*Model, error) {
	if c.Provider == nil || c.Budget == nil {
		return nil, MissingPart
	}
	id := c.Provider.Identity()
	if id.Hosting != core.HostingLocal {
		id.Hosting = core.HostingHosted
		if c.AllowHosted == "" || c.AllowHosted != id.Endpoint {
			return nil, HostedNotAllowed
		}
	}
	if c.InputBytes <= 0 || c.OutputTokens <= 0 {
		return nil, BadModelLimits
	}
	largest := core.ReserveTokens(core.ChatRequest{MaxOutputTokens: c.OutputTokens, Messages: make([]core.ChatMessage, 1)})
	if c.DailyTokens < largest+int64(c.InputBytes) {
		return nil, BadModelLimits // some calls could never be made
	}
	return &Model{c: c, identity: id, log: logger(c.Logger)}, nil
}

// longestWait is how long a call waits for the provider to be asked again. One
// failure must not cost the next question its answer.
const longestWait = 5 * time.Second

func (m *Model) Identity() core.ProviderIdentity { return m.identity }

// Chat makes one call, or refuses it. It never retries. A request over
// InputBytes is ProviderRefused. Once the day's tokens are used up it is
// ProviderRateLimited until midnight UTC. A larger MaxOutputTokens than allowed
// is lowered.
//
// After a failure that may pass, the provider is left alone for a second, and for
// longer each time in a row, up to a minute or what it asked for. After a timeout
// it is always about a second. A call waits
// for a few seconds, and is ProviderRateLimited if that isn't enough.
// A failed call stays charged in full, unless the provider certainly never got it.
func (m *Model) Chat(ctx context.Context, r core.ChatRequest) (core.ChatResponse, error) {
	switch err := ctx.Err(); {
	case errors.Is(err, context.DeadlineExceeded):
		return refuse(core.ProviderTimeout, 0)
	case err != nil:
		return refuse(core.ProviderUnavailable, 0)
	}
	if r.MaxOutputTokens <= 0 || r.InputBytes() > m.c.InputBytes {
		m.log.Warn("model call refused", "code", "request_size", "input_bytes", r.InputBytes())
		return refuse(core.ProviderRefused, 0)
	}
	r.MaxOutputTokens = min(r.MaxOutputTokens, m.c.OutputTokens)

	for wait := m.wait(time.Now()); wait > 0; wait = m.wait(time.Now()) {
		if wait > longestWait {
			return refuse(core.ProviderRateLimited, wait)
		}
		sleep(ctx, wait)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return refuse(core.ProviderTimeout, 0)
		} else if ctx.Err() != nil {
			return refuse(core.ProviderUnavailable, 0)
		}
	}
	now := time.Now()
	day, reserved := core.Day(now), core.ReserveTokens(r)
	ok, err := m.c.Budget.Reserve(day, reserved, m.c.DailyTokens)
	if err != nil {
		m.log.Error("model call refused", "code", code(err))
		return refuse(core.ProviderUnavailable, 0)
	}
	if !ok {
		m.log.Warn("model call refused", "code", "daily_tokens", "tokens", reserved)
		return refuse(core.ProviderRateLimited, time.Unix((day+1)*86400, 0).Sub(now))
	}

	// From here the whole reservation stays charged unless an answer comes.
	a, err := m.c.Provider.Chat(ctx, r)
	if err != nil {
		var failed *core.ProviderError
		if errors.As(err, &failed) {
			// Somebody's stop command says nothing about the provider.
			if !errors.Is(ctx.Err(), context.Canceled) {
				m.failed(*failed)
			}
			if failed.NotSent {
				if err := m.c.Budget.Settle(day, reserved, 0); err != nil {
					m.log.Error("model call not settled", "code", code(err), "tokens", reserved)
				} else {
					reserved = 0
				}
			}
		}
		m.log.Warn("model call failed", "code", code(err), "tokens", reserved)
		return core.ChatResponse{}, err
	}
	m.worked()
	used := core.ChargeTokens(r, a)
	if err := m.c.Budget.Settle(day, reserved, used); err != nil {
		m.log.Error("model call not settled", "code", code(err), "tokens", reserved)
	}
	m.log.Info("model call", "tokens", used)
	return a, nil
}

// wait is how long to leave the provider alone.
func (m *Model) wait(now time.Time) time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.notBefore.Sub(now)
}

// failed leaves the provider alone for a while if it asked for that or seems to
// be down. Each question would otherwise use up tokens for nothing. Calls that
// were running together count as one failure.
func (m *Model) failed(e core.ProviderError) {
	switch e.Kind {
	case core.ProviderRateLimited, core.ProviderUnavailable, core.ProviderTimeout:
	default:
		if e.RetryAfter <= 0 {
			return
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	var pause time.Duration
	if e.Kind == core.ProviderTimeout && e.RetryAfter <= 0 {
		// One person's slow question can cause it, so it must not add up to a
		// long pause for everyone. It has already taken a whole time limit.
		pause = core.Backoff(1, 0)
	} else {
		if !now.Before(m.notBefore) {
			m.failures++
		}
		pause = core.Backoff(m.failures, e.RetryAfter)
	}
	if until := now.Add(pause); until.After(m.notBefore) {
		m.notBefore = until
	}
}

func (m *Model) worked() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failures = 0
}

// Disclosure tells people which model reads their messages, and where. It
// repeats what the operator declared, because an address can't prove it.
func (m *Model) Disclosure() string {
	where := "local: the operator says that it runs on this machine or a private network"
	if m.identity.Hosting != core.HostingLocal {
		where = "hosted: messages I use leave the operator's own systems"
	}
	return fmt.Sprintf("I'm an AI agent.\nModel: %s (%s)\nDestination: %s\nHosting: %s.",
		m.identity.Model, m.identity.Adapter, m.identity.Endpoint, where)
}

func refuse(k core.ProviderErrorKind, retry time.Duration) (core.ChatResponse, error) {
	return core.ChatResponse{}, &core.ProviderError{Kind: k, RetryAfter: retry}
}
