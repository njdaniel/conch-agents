// Package ollama uses a model through Ollama's own chat API.
package ollama

import (
	"context"
	"strings"
	"time"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/provider"
	"github.com/njdaniel/conch-agents/provider/internal/wire"
)

type Config struct {
	// Endpoint is the server's address without "/api", such as
	// "http://localhost:11434".
	Endpoint provider.Endpoint
	Model    string // as "ollama list" shows it
	// Timeout covers one whole call. Ollama loads a model on its first use and
	// again after some idle minutes, which can take longer than the answer.
	Timeout time.Duration
	// ContextTokens is how much the model can take in and write in one call. It
	// takes memory. Zero leaves it to the server, whose default can be as low as
	// 4096. A prompt that doesn't fit is refused, never shortened.
	ContextTokens int
}

// Provider is safe for concurrent use.
type Provider struct {
	client   *provider.Client
	identity core.ProviderIdentity
	model    string // as sent
	context  int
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
	if c.ContextTokens < 0 {
		return nil, provider.InvalidModel
	}
	model := c.Model
	if c.Endpoint.Hosting() != core.HostingHosted {
		if model, err = localOnly(model); err != nil {
			return nil, err
		}
	}
	return &Provider{client, core.ProviderIdentity{
		Adapter:  "ollama",
		Endpoint: c.Endpoint.URL(),
		Model:    c.Model,
		Hosting:  c.Endpoint.Hosting(),
	}, model, c.ContextTokens}, nil
}

// localOnly returns the name that makes a local Ollama refuse a cloud model. It
// can hold those under any name, and passes what it is sent on to ollama.com.
//
// Versions that know the ":local" suffix refuse a cloud model that has it. Older
// ones read it as part of the tag, so "m:local" could name a cloud model there.
// With a tag before it, as in "m:latest:local", the name is invalid to them.
func localOnly(name string) (string, error) {
	const suffix = ":local"
	if i := len(name) - len(suffix); i >= 0 && strings.EqualFold(name[i:], suffix) {
		name = name[:i]
	}
	if err := wire.CheckModel(name, core.HostingLocal); err != nil {
		return "", err
	}
	model, tag, tagged := strings.Cut(name[strings.LastIndex(name, "/")+1:], ":")
	if !tagged {
		name, tag = name+":latest", "latest"
	}
	if model == "" || tag == "" || strings.Contains(tag, ":") || strings.EqualFold(tag, "local") {
		return "", provider.InvalidModel
	}
	return name + suffix, nil
}

func (p *Provider) Identity() core.ProviderIdentity { return p.identity }

type request struct {
	Model    string         `json:"model"`
	Messages []wire.Message `json:"messages"`
	Stream   bool           `json:"stream"`
	// False turns reasoning off where the model allows it, because it would use
	// up the output limit. Reasoning that comes anyway is never returned.
	Think bool `json:"think"`
	// By default Ollama silently drops the oldest part of a conversation that
	// doesn't fit, before or while answering. False makes it fail instead.
	Truncate bool    `json:"truncate"`
	Shift    bool    `json:"shift"`
	Options  options `json:"options"`
}

type options struct {
	NumPredict  int     `json:"num_predict"`
	Temperature float64 `json:"temperature"`
	NumCtx      int     `json:"num_ctx,omitempty"`
}

func (p *Provider) Chat(ctx context.Context, r core.ChatRequest) (core.ChatResponse, error) {
	messages, err := wire.Messages(r)
	if err != nil {
		return core.ChatResponse{}, err
	}
	answer, err := wire.Post(ctx, p.client, "/api/chat", nil, request{
		Model:    p.model,
		Messages: messages,
		Options:  options{r.MaxOutputTokens, r.Temperature, p.context},
	})
	if err != nil {
		return core.ChatResponse{}, err
	}
	return read(answer, p.identity.Hosting)
}

func read(answer wire.Object, h core.Hosting) (core.ChatResponse, error) {
	// The server says it had another one answer, against the declaration.
	remote := answer["remote_host"] != nil || answer["remote_model"] != nil
	if answer["done"] != true || (remote && h != core.HostingHosted) {
		return core.ChatResponse{}, wire.Fail(core.ProviderBadResponse)
	}
	stop, err := wire.Stop(answer["done_reason"])
	if err != nil {
		return core.ChatResponse{}, err
	}
	message, _ := answer["message"].(wire.Object)
	text, err := wire.Text(message)
	if err != nil {
		return core.ChatResponse{}, err
	}
	return core.ChatResponse{
		Text:  text,
		Stop:  stop,
		Usage: wire.Usage(answer["prompt_eval_count"], answer["eval_count"]),
	}, nil
}
