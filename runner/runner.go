package runner

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/njdaniel/conch-agents/core"
)

// Config is an agent. Everything but Rules, PollEvery and Logger is required.
type Config struct {
	Connection *Connection
	// State must belong to this agent alone, and be durable. See core.State.
	State core.State
	// Model is what the "model" command tells people. The Agent must use no
	// other.
	Model *Model
	Agent core.Agent
	Rules core.TriggerRules
	// Limits has no default. Start from core.DefaultLimits.
	Limits core.Limits
	// PollEvery is how often to look for new messages. Zero means two seconds.
	PollEvery time.Duration
	// Logger gets ids, counts and fixed codes only. Nil logs nothing.
	Logger *slog.Logger
}

const defaultPoll = 2 * time.Second

// Runner answers messages. Make one with New.
//
// Two fixed commands never reach the Agent. Both are the agent's mention, or
// the command prefix, and one word:
//
//   - "model" is answered with Model.Disclosure.
//   - "stop" ends earlier requests in the same Scope, waiting or running, as
//     soon as it is read. core.TriggerRules.MayStop says who may stop whose. It
//     isn't answered. A reply that is already being posted can't be stopped.
//
// A transport must report a message that it can't understand as an Event with
// only its ID, and not leave it out. The Runner skips it, and treats it as a gap
// when it counts agent messages. A message that is silently missing could let
// two agents answer each other past core.TriggerRules.MaxAgentTurns.
type Runner struct {
	c        Config
	log      *slog.Logger
	channels []*channel
	slots    chan struct{} // one for each event being answered
	ran      atomic.Bool

	mu       sync.Mutex
	self     core.Principal
	selfAt   time.Time // when self was last read
	replies  *core.RateWindow
	triggers *core.RateWindow
}

// New checks the settings and finds each channel's place. A channel that is new
// to the State starts after its newest message, so only messages posted after
// New returns are answered.
func New(ctx context.Context, c Config) (*Runner, error) {
	if c.Connection == nil || c.State == nil || c.Model == nil || c.Agent == nil {
		return nil, MissingPart
	}
	if err := c.Limits.Validate(); err != nil {
		return nil, err
	}
	if c.PollEvery <= 0 {
		c.PollEvery = defaultPoll
	}
	r := &Runner{
		c:        c,
		log:      logger(c.Logger),
		slots:    make(chan struct{}, c.Limits.Concurrent),
		self:     c.Connection.self,
		selfAt:   time.Now(),
		replies:  core.NewRateWindow(c.Limits.RepliesPerMinute, time.Minute),
		triggers: core.NewRateWindow(c.Limits.TriggersPerPerson, time.Minute),
	}
	for _, s := range c.Connection.scopes {
		ch := &channel{r: r, scope: s, log: r.log.With("channel", s.ChannelID)}
		if _, err := ch.findPlace(ctx); err != nil {
			return nil, err
		}
		r.channels = append(r.channels, ch)
	}
	return r, nil
}

// Run works until ctx ends, and then returns nil. It returns an error if the
// agent can't go on: the credential was refused, the state is unusable, or
// Conch no longer allows any of its channels. Failures that may pass are
// retried, with growing pauses, for as long as it takes.
//
// It returns only when everything it started has ended. That includes the
// Agent's Handle, which must therefore return soon after its context ends.
func (r *Runner) Run(ctx context.Context) error {
	if r.ran.Swap(true) {
		return AlreadyRun
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	errs := make([]error, len(r.channels))
	var wg sync.WaitGroup
	for i, c := range r.channels {
		wg.Go(func() {
			errs[i] = c.run(ctx)
			if severityOf(errs[i]) == endsAgent {
				stop(errs[i])
			}
		})
	}
	wg.Wait()
	for _, err := range errs {
		if severityOf(err) == endsAgent {
			return err
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	return errs[0] // every channel ended
}

// severity is how far an error reaches.
type severity uint8

const (
	passes      severity = iota // worth trying again
	endsChannel                 // Conch won't let us read it any more
	endsAgent
)

func severityOf(err error) severity {
	var kind core.TransportErrorKind
	var store core.StateError
	var own Error
	switch {
	case errors.As(err, &kind):
		switch kind {
		case core.TransportUnauthorized, core.TransportBotProfile:
			return endsAgent
		case core.TransportForbidden, core.TransportScopeChanged:
			return endsChannel
		}
	case errors.As(err, &store):
		if store != core.StateUnavailable {
			return endsAgent // the file isn't ours any more, or is damaged
		}
	case errors.As(err, &own):
		if own == NotAnAgent || own == IdentityChanged {
			return endsAgent
		}
	}
	return passes
}

const (
	selfFor    = time.Minute      // how long an identity is good for
	retryAgain = 10 * time.Second // the pause after a failed refresh
)

// me returns the agent, and asks Conch again now and then: its name can change,
// and mentions depend on that. If Conch can't be asked, the last answer still
// serves, so that people can stop work.
func (r *Runner) me(ctx context.Context) (core.Principal, error) {
	r.mu.Lock()
	self, due := r.self, time.Since(r.selfAt) >= selfFor
	r.mu.Unlock()
	if !due {
		return self, nil
	}
	now, err := call(ctx, r.c.Connection.transport.Identity)
	if err != nil {
		if severityOf(err) != passes {
			return core.Principal{}, err
		}
		if ctx.Err() == nil {
			r.log.Warn("identity not refreshed", "code", code(err))
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		r.selfAt = time.Now().Add(max(retryAgain, core.Backoff(1, retryAfter(err))) - selfFor)
		return self, nil
	}
	if now.ID != self.ID {
		return core.Principal{}, IdentityChanged
	}
	if now.Kind != core.KindAgent {
		return core.Principal{}, NotAnAgent
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.self, r.selfAt = now, time.Now()
	return now, nil
}

func (r *Runner) lastSelf() core.Principal {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.self
}

func (r *Runner) allowReply() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.replies.Allow(0, time.Now())
}

func (r *Runner) allowTrigger(author int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.triggers.Allow(author, time.Now())
}
