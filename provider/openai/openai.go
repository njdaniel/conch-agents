// Package openai uses a model through the chat completions API that OpenAI
// defined and many other servers offer, such as llama.cpp, vLLM and LM Studio.
//
// The API has no way to say that a prompt was shortened to fit. Most servers
// refuse one that is too long, but Ollama's version of this API silently drops
// its start, so use the ollama package for Ollama.
package openai

import (
	"context"
	"net/http"
	"time"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/provider"
	"github.com/njdaniel/conch-agents/provider/internal/wire"
	"github.com/njdaniel/conch-agents/secret"
)

type Config struct {
	// Endpoint includes the version, such as "http://localhost:8000/v1".
	Endpoint provider.Endpoint
	Model    string
	// Key is sent to Endpoint and nowhere else. The zero Secret sends none. If
	// Endpoint is http, which only a local one can be, the key travels
	// unencrypted, even to another machine on a private network.
	Key     secret.Secret
	Timeout time.Duration // for one whole call
	// MaxCompletionTokens sends the output limit under its newer name, which
	// OpenAI's reasoning models require. Leave it off for other servers: one
	// that doesn't know the name ignores it, and then there is no limit.
	MaxCompletionTokens bool
}

// Provider is safe for concurrent use.
type Provider struct {
	client   *provider.Client
	identity core.ProviderIdentity
	key      secret.Secret
	newLimit bool
}

var _ core.Provider = (*Provider)(nil)

// New checks the settings without contacting the server. Its errors are
// provider.ConfigError.
func New(c Config) (*Provider, error) {
	client, err := provider.NewClient(c.Endpoint, c.Timeout, wire.MaxResponse)
	if err != nil {
		return nil, err
	}
	if err := wire.CheckModel(c.Model, c.Endpoint.Hosting()); err != nil {
		return nil, err
	}
	return &Provider{client, core.ProviderIdentity{
		Adapter:  "openai",
		Endpoint: c.Endpoint.URL(),
		Model:    c.Model,
		Hosting:  c.Endpoint.Hosting(),
	}, c.Key, c.MaxCompletionTokens}, nil
}

func (p *Provider) Identity() core.ProviderIdentity { return p.identity }

type request struct {
	Model               string         `json:"model"`
	Messages            []wire.Message `json:"messages"`
	Stream              bool           `json:"stream"`
	Temperature         float64        `json:"temperature"`
	MaxTokens           int            `json:"max_tokens,omitempty"`
	MaxCompletionTokens int            `json:"max_completion_tokens,omitempty"`
}

// Chat sends the temperature as it is given. OpenAI's reasoning models refuse
// any but 1.
func (p *Provider) Chat(ctx context.Context, r core.ChatRequest) (core.ChatResponse, error) {
	messages, err := wire.Messages(r)
	if err != nil {
		return core.ChatResponse{}, err
	}
	in := request{Model: p.identity.Model, Messages: messages, Temperature: r.Temperature}
	if p.newLimit {
		in.MaxCompletionTokens = r.MaxOutputTokens
	} else {
		in.MaxTokens = r.MaxOutputTokens
	}
	header := http.Header{}
	if key := p.key.Reveal(); key != "" {
		header.Set("Authorization", "Bearer "+key)
	}
	answer, err := wire.Post(ctx, p.client, "/chat/completions", header, in)
	if err != nil {
		return core.ChatResponse{}, err
	}

	choices, _ := answer["choices"].([]any)
	if len(choices) != 1 { // only one was asked for
		return core.ChatResponse{}, wire.Fail(core.ProviderBadResponse)
	}
	choice, _ := choices[0].(wire.Object)
	message, _ := choice["message"].(wire.Object)
	refusal := message["refusal"]
	if choice["finish_reason"] == "content_filter" || (refusal != nil && refusal != "") {
		return core.ChatResponse{}, wire.Fail(core.ProviderRefused)
	}
	stop, err := wire.Stop(choice["finish_reason"])
	if err != nil {
		return core.ChatResponse{}, err
	}
	text, err := wire.Text(message)
	if err != nil {
		return core.ChatResponse{}, err
	}
	usage, _ := answer["usage"].(wire.Object)
	return core.ChatResponse{
		Text:  text,
		Stop:  stop,
		Usage: wire.Usage(usage["prompt_tokens"], usage["completion_tokens"]),
	}, nil
}
