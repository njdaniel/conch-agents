package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/provider"
	"github.com/njdaniel/conch-agents/runner"
	"github.com/njdaniel/conch-agents/secret"
	"github.com/njdaniel/conch-agents/transport/conch"
)

// Nothing listens on port 1, so an accepted setting ends as unavailable.
func TestSettings(t *testing.T) {
	dir := t.TempDir()
	token, exposed := filepath.Join(dir, "token"), filepath.Join(dir, "exposed")
	for path, mode := range map[string]os.FileMode{token: 0o600, exposed: 0o644} {
		if err := os.WriteFile(path, []byte("conch_SENTINEL"), mode); err != nil {
			t.Fatal(err)
		}
	}
	with := func(more ...string) []string {
		return append([]string{"-server", "http://127.0.0.1:1", "-channel", "lab", "-token-file", token,
			"-state", filepath.Join(dir, "state.db")}, more...)
	}
	for name, c := range map[string]struct {
		args []string
		want error // nil for any
		code int
	}{
		"accepted":         {with(), core.TransportUnavailable, exitRetry},
		"local model":      {with("-ollama", "http://localhost:11434", "-model", "m"), core.TransportUnavailable, exitRetry},
		"hosted model":     {with("-ollama", "https://models.example", "-model", "m"), provider.NotLocal, exitRefuse},
		"cloud model":      {with("-ollama", "http://localhost:11434", "-model", "m:cloud"), provider.NotLocal, exitRefuse},
		"no model name":    {with("-ollama", "http://localhost:11434"), nil, exitRefuse},
		"nothing":          {nil, nil, exitRefuse},
		"no channel":       {[]string{"-server", "http://127.0.0.1:1", "-token-file", token, "-state", "s"}, nil, exitRefuse},
		"extra":            {with("extra"), nil, exitRefuse},
		"no time":          {with("-timeout", "0s"), nil, exitRefuse},
		"exposed token":    {with("-token-file", exposed), secret.Exposed, exitRefuse},
		"missing token":    {with("-token-file", filepath.Join(dir, "none")), secret.Missing, exitRefuse},
		"public over http": {with("-server", "http://203.0.113.1"), nil, exitRefuse},
		"help":             {[]string{"-h"}, flag.ErrHelp, exitRefuse},
	} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			err := run(t.Context(), c.args, &logs)
			if err == nil || (c.want != nil && !errors.Is(err, c.want)) {
				t.Fatalf("error %v, want %v", err, c.want)
			}
			if got := exitCode(err); got != c.code {
				t.Errorf("exit code %d for %v, want %d", got, err, c.code)
			}
			if strings.Contains(err.Error()+logs.String(), "SENTINEL") {
				t.Errorf("the token is in the output")
			}
		})
	}
}

func TestExitCode(t *testing.T) {
	for _, err := range []error{
		core.TransportUnauthorized, core.TransportForbidden, core.TransportNotFound, core.TransportScopeChanged,
		core.TransportBlocked, core.TransportBotProfile, core.StateMismatch, core.StateNewerSchema, core.StateCorrupt,
		runner.NotAnAgent, runner.IdentityChanged, conch.HTTPSRequired, errors.New("anything else"),
	} {
		if exitCode(err) != exitRefuse {
			t.Errorf("%v would be tried again", err)
		}
	}
}

func TestStopBeforeReady(t *testing.T) {
	dir := t.TempDir()
	token := filepath.Join(dir, "token")
	if err := os.WriteFile(token, []byte("conch_x"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := run(ctx, []string{"-server", "http://127.0.0.1:1", "-channel", "lab", "-token-file", token,
		"-state", filepath.Join(dir, "s")}, &bytes.Buffer{})
	if err != nil {
		t.Errorf("stopping isn't a failure: %v", err)
	}
}
