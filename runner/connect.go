// Package runner joins the parts into a working agent. It reads each channel,
// decides what to answer, claims it, calls the application's Agent and posts at
// most one reply. docs/ARCHITECTURE.md section 4 is the specification.
//
// A program does these steps in order:
//
//	Connect   checks the credential and resolves the channels
//	open the state, with the agent and the channels that Connect found
//	NewModel  wraps the provider in the limits, the budget and the opt-in
//	New       checks the settings and finds where to start
//	Run       works until its context ends
package runner

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"time"

	"github.com/njdaniel/conch-agents/core"
)

// Error is why an agent couldn't start, or stopped.
type Error uint8

const (
	NotAnAgent       Error = iota + 1 // the credential belongs to a person, or Conch didn't say
	IdentityChanged                   // the credential now belongs to someone else
	NoChannels                        // none was named, or two names mean one channel
	MissingPart                       // a required field of a Config is empty
	HostedNotAllowed                  // the model is hosted, or doesn't say, without an opt-in
	BadModelLimits                    // a limit is missing, or the daily one is below a single call
	AlreadyRun                        // Run was called twice

	historyWentBack // internal: a channel must start again
	staleAnswer     // internal: Conch's answers contradict each other
	panicked        // internal: the application's code panicked
)

var errorNames = map[Error]string{
	NotAnAgent:       "not_an_agent",
	IdentityChanged:  "identity_changed",
	NoChannels:       "no_channels",
	MissingPart:      "missing_part",
	HostedNotAllowed: "hosted_not_allowed",
	BadModelLimits:   "bad_model_limits",
	AlreadyRun:       "already_run",
	historyWentBack:  "history_went_back",
	staleAnswer:      "stale_answer",
	panicked:         "panicked",
}

func (e Error) Error() string {
	if n := errorNames[e]; n != "" {
		return "runner: " + n
	}
	return "runner: invalid"
}

// Connection is an agent's own credential and the channels it works in. Only
// Connect makes one, so nothing runs with a person's credential.
type Connection struct {
	transport core.Transport
	self      core.Principal
	scopes    map[string]core.Scope
}

// Connect asks Conch whose credential this is, and refuses any but an agent's.
// Then it resolves the channels. Open the state only after this, because it has
// to know every channel. To add one, start again.
//
// Give the transport a credential loaded with the secret package.
func Connect(ctx context.Context, t core.Transport, channels ...string) (*Connection, error) {
	if t == nil {
		return nil, MissingPart
	}
	self, err := call(ctx, t.Identity)
	if err != nil {
		return nil, err
	}
	if self.ID <= 0 || self.Kind != core.KindAgent {
		return nil, NotAnAgent
	}
	c := &Connection{t, self, map[string]core.Scope{}}
	seen := map[int64]bool{}
	for _, name := range channels {
		s, err := call(ctx, func(ctx context.Context) (core.Scope, error) { return t.Resolve(ctx, name) })
		if err != nil {
			return nil, err
		}
		if err := s.Validate(); err != nil {
			return nil, err
		}
		if s.Audience != core.ChannelAudience || seen[s.ChannelID] {
			return nil, NoChannels
		}
		seen[s.ChannelID] = true
		c.scopes[name] = s
	}
	if len(c.scopes) == 0 {
		return nil, NoChannels
	}
	return c, nil
}

// Self is the agent, as Conch describes it.
func (c *Connection) Self() core.Principal { return c.self }

// Scopes are the channels by the names given to Connect.
func (c *Connection) Scopes() map[string]core.Scope { return maps.Clone(c.scopes) }

// callTimeout limits each request to Conch, in case a transport doesn't.
const callTimeout = 30 * time.Second

func call[T any](ctx context.Context, f func(context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	return f(ctx)
}

// code reduces an error to a fixed word that is safe to log. An application's
// error, whose text may hold anything, becomes "error".
func code(err error) string {
	var (
		own       Error
		transport *core.TransportError
		model     *core.ProviderError
		store     core.StateError
		prompt    core.PromptError
		input     core.InputError
	)
	switch {
	case errors.As(err, &own):
		return own.Error()
	case errors.As(err, &transport):
		return transport.Kind.Error()
	case errors.As(err, &model):
		return model.Kind.Error()
	case errors.As(err, &store):
		return store.Error()
	case errors.As(err, &prompt):
		return prompt.Error()
	case errors.As(err, &input):
		return input.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	}
	return "error"
}

func logger(l *slog.Logger) *slog.Logger {
	if l == nil {
		return slog.New(slog.DiscardHandler)
	}
	return l
}
