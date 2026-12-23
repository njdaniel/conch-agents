// Command offline is a complete agent in one program. By default everything is
// in memory and the model is a script, so it needs no network, Conch or model:
//
//	go run ./examples/offline
//
// To hear a real model, name a local Ollama and one of its models. The chat
// stays in memory:
//
//	go run ./examples/offline -ollama http://localhost:11434 -model llama3.1:8b
//
// For a real server, replace the transport. The rest stays as it is.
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
	"path/filepath"
	"strings"
	"time"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/provider"
	"github.com/njdaniel/conch-agents/provider/mock"
	"github.com/njdaniel/conch-agents/provider/ollama"
	"github.com/njdaniel/conch-agents/runner"
	"github.com/njdaniel/conch-agents/state/sqlite"
	"github.com/njdaniel/conch-agents/transport/memory"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(os.Stderr, "offline:", err)
		}
		os.Exit(1)
	}
}

const (
	instance = "https://conch.example" // never contacted
	room     = "lab"
	agent    = "helper"
)

func run(ctx context.Context, args []string, out, logs io.Writer) (err error) {
	flags := flag.NewFlagSet("offline", flag.ContinueOnError)
	flags.SetOutput(logs)
	endpoint := flags.String("ollama", "", "address of a local Ollama, instead of the scripted model")
	model := flags.String("model", "", "the Ollama model to use; required with -ollama")
	question := flags.String("ask", "What are you?", "what to ask the agent")
	timeout := flags.Duration("timeout", 5*time.Minute, "how long one answer may take, loading the model included")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 || (*endpoint == "") != (*model == "") {
		return errors.New("use -ollama and -model together, and no other arguments")
	}
	chat, err := chooseModel(*endpoint, *model, *timeout)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(logs, nil))

	// A pretend server with one person, one agent and one channel.
	server := memory.New(instance, core.DefaultCommunity)
	channel := server.AddChannel(room)
	person := server.AddPrincipal("ana", core.KindHuman)
	bot := server.AddPrincipal(agent, core.KindAgent)
	server.Join(channel, person)
	server.Join(channel, bot)
	server.Grant(bot, channel, "read", "post")

	// 1. Check the credential and find the channels.
	conn, err := runner.Connect(ctx, server.Connect(bot), room)
	if err != nil {
		return err
	}

	// 2. Open the state for exactly this agent and these channels. The pretend
	// server forgets everything, so this file is thrown away as well. A real
	// agent keeps its file: it is what stops a second answer after a restart.
	dir, err := os.MkdirTemp("", "conch-agents-example-")
	if err != nil {
		return errors.New("no temporary directory")
	}
	defer func() { _ = os.RemoveAll(dir) }()
	ids := map[string]int64{}
	for name, scope := range conn.Scopes() {
		ids[name] = scope.ChannelID
	}
	store, err := sqlite.Open(filepath.Join(dir, "state.db"), sqlite.Config{
		Instance: instance, Community: core.DefaultCommunity, AgentID: conn.Self().ID, Channels: ids,
	})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, store.Close()) }()

	// 3. Put the model inside its limits.
	limits := core.DefaultLimits()
	limits.HandleTimeout = *timeout
	const outputTokens = 512
	guarded, err := runner.NewModel(runner.ModelConfig{
		Provider: chat, Budget: store,
		DailyTokens: 200_000, InputBytes: 48 << 10, OutputTokens: outputTokens,
		Logger: log,
	})
	if err != nil {
		return err
	}

	// 4. Say what the agent is.
	prompt, err := core.NewPrompt(core.PromptConfig{
		Persona:         "You are helper, a friendly agent in a small chat. Answer in one or two sentences.",
		Self:            conn.Self().ID,
		Context:         limits.Context,
		MaxRequestBytes: 2 * limits.RequestBytes, // indenting makes a message longer
	})
	if err != nil {
		return err
	}
	r, err := runner.New(ctx, runner.Config{
		Connection: conn, State: store, Model: guarded,
		Agent:     runner.ChatAgent{Prompt: prompt, Model: guarded, OutputTokens: outputTokens, Temperature: 0.7},
		Limits:    limits,
		PollEvery: 50 * time.Millisecond, // a real server deserves the default
		Logger:    log,
	})
	if err != nil {
		return err
	}

	// 5. Run it, and talk to it.
	running, stop := context.WithCancel(ctx)
	defer stop()
	ended := make(chan error, 1)
	go func() { ended <- r.Run(running) }()

	watch := server.Connect(person)
	scope, err := watch.Resolve(ctx, room)
	for _, text := range []string{"@" + agent + " model", "@" + agent + " " + *question} {
		if err != nil {
			break
		}
		id := server.Post(channel, person, core.ChannelAudience, text)
		_, _ = fmt.Fprintf(out, "ana: %s\n", text)
		var answer string
		if answer, err = waitForReply(ctx, watch, scope, id, *timeout+10*time.Second); err == nil {
			_, _ = fmt.Fprintf(out, "%s: %s\n\n", agent, strings.ReplaceAll(answer, "\n", "\n  "))
		}
	}
	stop()
	return errors.Join(err, <-ended)
}

func chooseModel(endpoint, model string, timeout time.Duration) (core.Provider, error) {
	if endpoint == "" {
		return mock.New(mock.Step{
			Text:  "I'm a scripted stand-in for a model, so this is all I can say.",
			Stop:  core.StopEnd,
			Usage: &core.Usage{InputTokens: 400, OutputTokens: 20},
		}), nil
	}
	e, err := provider.NewEndpoint(endpoint, core.HostingLocal, "") // no hosted models here
	if err != nil {
		return nil, err
	}
	return ollama.New(ollama.Config{Endpoint: e, Model: model, Timeout: timeout, ContextTokens: 8192})
}

func waitForReply(ctx context.Context, t core.Transport, s core.Scope, id int64, limit time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for {
		page, err := t.Events(ctx, s, id)
		if ctx.Err() != nil {
			return "", errors.New("no answer came; the log above says why")
		}
		if err != nil {
			return "", err
		}
		for _, e := range page.Events {
			if e.ThreadRootID == id {
				return e.Text, nil
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(20 * time.Millisecond):
		}
	}
}
