// Command reference is a complete agent for a real Conch server. It answers
// mentions in the channels it is given, once each, in a thread. Without -ollama
// the model is a script, so that the setup can be tried first.
//
//	reference -server https://conch.example -channel lab \
//	    -token-file token -state state.db -ollama http://localhost:11434 -model llama3.1:8b
//
// docs/REFERENCE_AGENT.md explains how to set it up, limit it and stop it.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/provider"
	"github.com/njdaniel/conch-agents/provider/ollama"
	"github.com/njdaniel/conch-agents/runner"
	"github.com/njdaniel/conch-agents/secret"
	"github.com/njdaniel/conch-agents/state/sqlite"
	"github.com/njdaniel/conch-agents/transport/conch"
)

// How the program ends, so that a supervisor knows whether to start it again.
const (
	exitRetry  = 1 // it may work later: Conch can't be reached, for example
	exitRefuse = 3 // a person has to change something first; Go itself uses 2 for a crash
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := run(ctx, os.Args[1:], os.Stderr)
	switch {
	case err == nil:
	case errors.Is(err, flag.ErrHelp):
		os.Exit(exitRefuse)
	default:
		// None of these errors holds a message, a prompt or the token.
		fmt.Fprintln(os.Stderr, "reference:", err)
		os.Exit(exitCode(err))
	}
}

func exitCode(err error) int {
	for _, passing := range []error{
		core.TransportTimeout, core.TransportUnavailable, core.TransportBadResponse,
		core.TransportRateLimited, core.TransportUnknownHost,
		core.StateLocked, // the last process may still be ending
		core.StateUnavailable,
	} {
		if errors.Is(err, passing) {
			return exitRetry
		}
	}
	return exitRefuse
}

type settings struct {
	server, tokenFile, state, persona string
	channels                          []string
	ollama, model                     string
	timeout, poll                     time.Duration
	dailyTokens                       int64
}

func parse(args []string, out io.Writer) (settings, error) {
	var s settings
	flags := flag.NewFlagSet("reference", flag.ContinueOnError)
	flags.SetOutput(out)
	flags.StringVar(&s.server, "server", "", "address of Conch, such as https://conch.example")
	flags.Func("channel", "a channel to answer in; repeat it for more", func(name string) error {
		s.channels = append(s.channels, name)
		return nil
	})
	flags.StringVar(&s.tokenFile, "token-file", "", "file with the agent's own credential, which only its owner can read")
	flags.StringVar(&s.state, "state", "", "file that remembers what was answered; keep it")
	flags.StringVar(&s.ollama, "ollama", "", "address of a local Ollama, instead of the scripted model")
	flags.StringVar(&s.model, "model", "", "the Ollama model to use; required with -ollama")
	flags.StringVar(&s.persona, "persona", "You are a friendly helper in a small chat. Answer in one or two sentences.",
		"who the agent is; people can get it to repeat this, so put no secret in it")
	flags.DurationVar(&s.timeout, "timeout", 5*time.Minute, "how long one answer may take, loading the model included")
	flags.DurationVar(&s.poll, "poll", 2*time.Second, "how often to look for messages")
	flags.Int64Var(&s.dailyTokens, "daily-tokens", 200_000, "the most tokens to use in a day, in UTC")
	if err := flags.Parse(args); err != nil {
		return s, err
	}
	switch {
	case flags.NArg() > 0:
		return s, errors.New("unexpected arguments")
	case s.server == "" || len(s.channels) == 0 || s.tokenFile == "" || s.state == "":
		return s, errors.New("-server, -channel, -token-file and -state are required")
	case (s.ollama == "") != (s.model == ""):
		return s, errors.New("use -ollama and -model together")
	case s.timeout <= 0 || s.poll <= 0:
		return s, errors.New("-timeout and -poll must be above zero")
	}
	return s, nil
}

func run(ctx context.Context, args []string, logs io.Writer) (err error) {
	s, err := parse(args, logs)
	if err != nil {
		return err
	}
	chat, err := chooseModel(s)
	if err != nil {
		return fmt.Errorf("model: %w", err)
	}
	log := slog.New(slog.NewTextHandler(logs, nil))
	defer func() {
		if ctx.Err() != nil && !errors.As(err, new(core.StateError)) {
			err = nil // it was asked to stop
		}
	}()

	// 1. Check the credential and find the channels.
	token, err := secret.FromFile(s.tokenFile)
	if err != nil {
		return fmt.Errorf("-token-file: %w", err)
	}
	client, err := conch.New(conch.Config{Server: s.server, Token: token, Timeout: 20 * time.Second})
	if err != nil {
		return fmt.Errorf("-server: %w", err)
	}
	conn, err := runner.Connect(ctx, client, s.channels...)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}

	// 2. Open the state for exactly this agent and these channels.
	owner := sqlite.Config{AgentID: conn.Self().ID, Channels: map[string]int64{}}
	for name, scope := range conn.Scopes() {
		owner.Instance, owner.Community = scope.Instance, scope.Community
		owner.Channels[name] = scope.ChannelID
	}
	store, err := sqlite.Open(s.state, owner)
	if err != nil {
		return fmt.Errorf("-state: %w", err)
	}
	defer func() { err = errors.Join(err, store.Close()) }()

	// 3. Put the model inside its limits.
	limits := core.DefaultLimits()
	// The model's own limit has to pass first. Only then is it known whether the
	// call was connected at all, and one that wasn't costs no tokens.
	limits.HandleTimeout = s.timeout + 10*time.Second
	const outputTokens = 512
	model, err := runner.NewModel(runner.ModelConfig{
		Provider: chat, Budget: store,
		DailyTokens: s.dailyTokens, InputBytes: 48 << 10, OutputTokens: outputTokens,
		Logger: log,
	})
	if err != nil {
		return fmt.Errorf("model: %w", err)
	}

	// 4. Say what the agent is. Rules is left out: the default answers people's
	// mentions, and neither whispers, nets nor other agents.
	prompt, err := core.NewPrompt(core.PromptConfig{
		Persona:         s.persona,
		Self:            conn.Self().ID,
		Context:         limits.Context,
		MaxRequestBytes: 2 * limits.RequestBytes, // indenting makes a message longer
	})
	if err != nil {
		return fmt.Errorf("-persona: %w", err)
	}
	r, err := runner.New(ctx, runner.Config{
		Connection: conn, State: store, Model: model,
		Agent:     runner.ChatAgent{Prompt: prompt, Model: model, OutputTokens: outputTokens, Temperature: 0.7},
		Limits:    limits,
		PollEvery: s.poll,
		Logger:    log,
	})
	if err != nil {
		return fmt.Errorf("start: %w", err)
	}

	// 5. Work until told to stop, or until Conch says no.
	log.Info("ready", "agent", conn.Self().ID, "channels", len(s.channels))
	if err := r.Run(ctx); err != nil {
		return fmt.Errorf("stopped: %w", err)
	}
	log.Info("stopped")
	return nil
}

// script stands in for a model. provider/mock is for tests: it keeps every
// request, which would never end here.
type script struct{}

func (script) Identity() core.ProviderIdentity {
	return core.ProviderIdentity{Adapter: "script", Endpoint: "none", Model: "none", Hosting: core.HostingLocal}
}

func (script) Chat(context.Context, core.ChatRequest) (core.ChatResponse, error) {
	return core.ChatResponse{
		Text:  "I'm a scripted stand-in for a model, so this is all I can say.",
		Stop:  core.StopEnd,
		Usage: &core.Usage{InputTokens: 400, OutputTokens: 20},
	}, nil
}

func chooseModel(s settings) (core.Provider, error) {
	if s.ollama == "" {
		return script{}, nil
	}
	e, err := provider.NewEndpoint(s.ollama, core.HostingLocal, "") // no hosted models here
	if err != nil {
		return nil, err
	}
	return ollama.New(ollama.Config{Endpoint: e, Model: s.model, Timeout: s.timeout, ContextTokens: 8192})
}
