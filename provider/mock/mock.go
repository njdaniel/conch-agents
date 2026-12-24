// Package mock is a model for tests. It uses no network and no randomness, and
// keeps every request in memory.
package mock

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/njdaniel/conch-agents/core"
)

// Step is what one call does.
type Step struct {
	Delay time.Duration // before answering or failing; the context can end it
	Err   *core.ProviderError

	// Text may be longer than the request allows, as a real model's may.
	Text string `json:"-"`
	Stop core.StopReason
	// Usage is nil to act like a provider that doesn't report it.
	Usage *core.Usage
}

// Provider follows a script. It is safe for concurrent use.
type Provider struct {
	mu       sync.Mutex
	steps    []Step
	requests []core.ChatRequest
}

var _ core.Provider = (*Provider)(nil)

// New returns a model that takes one step for each call and then repeats the
// last. Without steps, it always gives the same short answer.
func New(steps ...Step) *Provider {
	if len(steps) == 0 {
		steps = []Step{{Text: "mock reply", Stop: core.StopEnd, Usage: &core.Usage{InputTokens: 1, OutputTokens: 1}}}
	}
	return &Provider{steps: slices.Clone(steps)}
}

func (p *Provider) Identity() core.ProviderIdentity {
	return core.ProviderIdentity{Adapter: "mock", Endpoint: "mock", Model: "mock", Hosting: core.HostingLocal}
}

// Requests returns every request so far, in order, so that a test can check
// exactly what a model was shown.
func (p *Provider) Requests() []core.ChatRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := slices.Clone(p.requests)
	for i := range out {
		out[i].Messages = slices.Clone(out[i].Messages)
	}
	return out
}

func (p *Provider) Chat(ctx context.Context, r core.ChatRequest) (core.ChatResponse, error) {
	step := p.next(r)
	if step.Delay > 0 {
		t := time.NewTimer(step.Delay)
		defer t.Stop()
		select {
		case <-t.C:
		case <-ctx.Done():
		}
	}
	switch ctx.Err() {
	case nil:
	case context.DeadlineExceeded:
		return core.ChatResponse{}, &core.ProviderError{Kind: core.ProviderTimeout}
	default:
		return core.ChatResponse{}, &core.ProviderError{Kind: core.ProviderUnavailable}
	}
	if step.Err != nil {
		e := *step.Err
		return core.ChatResponse{}, &e
	}
	out := core.ChatResponse{Text: step.Text, Stop: step.Stop}
	if step.Usage != nil {
		u := *step.Usage
		out.Usage = &u
	}
	return out, nil
}

func (p *Provider) next(r core.ChatRequest) Step {
	p.mu.Lock()
	defer p.mu.Unlock()
	step := p.steps[min(len(p.requests), len(p.steps)-1)]
	r.Messages = slices.Clone(r.Messages)
	p.requests = append(p.requests, r)
	return step
}
