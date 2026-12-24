package runner

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/provider"
	"github.com/njdaniel/conch-agents/provider/openai"
	"github.com/njdaniel/conch-agents/secret"
)

// A full run over real HTTP and a real state file, through every kind of end.
// Whatever people, the model, the application or a server said, and the key,
// must reach neither the log nor the disk. This one runs in real time.
func TestNoTextOrSecretIsLoggedOrStored(t *testing.T) {
	const key = "KEY-SENTINEL"
	t.Setenv("CONCH_AGENTS_TEST_KEY", key)
	loaded, err := secret.FromEnv("CONCH_AGENTS_TEST_KEY")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var received string
	s := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		received += r.Header.Get("Authorization") + string(body)
		mu.Unlock()
		if strings.Contains(string(body), "break the model") {
			rw.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(rw, `{"error":{"message":"SERVER-SENTINEL"}}`)
			return
		}
		rw.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(rw, `{"choices":[{"index":0,"message":{"role":"assistant","content":"MODEL-SENTINEL"},"finish_reason":"stop"}],"usage":{"prompt_tokens":9,"completion_tokens":3}}`)
	}))
	defer s.Close()
	endpoint, err := provider.NewEndpoint(s.URL+"/v1", core.HostingLocal, "")
	if err != nil {
		t.Fatal(err)
	}

	w := newWorld(t)
	path := statePath(t)
	file := w.openFile(path)
	w.store, w.poll = file, 5*time.Millisecond
	w.limits.TriggersPerPerson, w.limits.Queue = 100, 100
	w.limits.RequestBytes = 1000
	if w.provider, err = openai.New(openai.Config{Endpoint: endpoint, Model: "m", Key: loaded, Timeout: 10 * time.Second}); err != nil {
		t.Fatal(err)
	}
	prompt, err := core.NewPrompt(core.PromptConfig{Persona: "PERSONA-SENTINEL", Self: w.bot, Context: core.ContextLimits{}, MaxRequestBytes: 4000})
	if err != nil {
		t.Fatal(err)
	}
	chat := ChatAgent{Prompt: prompt, Model: w.model(), OutputTokens: 50}
	w.agent = agentFunc(func(ctx context.Context, in core.Invocation) (core.Result, error) {
		switch {
		case strings.Contains(in.Trigger.Text, "break the agent"):
			return reply("APP-SENTINEL"), errors.New("APP-SENTINEL " + in.Trigger.Text)
		case strings.Contains(in.Trigger.Text, "panic"):
			panic("APP-SENTINEL " + in.Trigger.Text)
		}
		return chat.Handle(ctx, in)
	})
	person := joined(w, "NAME-SENTINEL", core.KindHuman)
	stop := w.start()
	say := func(text string) int64 {
		return w.server.Post(w.lab, person, core.ChannelAudience, text+" TEXT-SENTINEL")
	}
	say("not for the agent")
	say("@bot break the model")
	say("@bot break the agent")
	say("@bot panic")
	say("@bot " + strings.Repeat("long ", 300))
	say("@bot stop")
	last := say("@bot answer me")
	for deadline := time.Now().Add(20 * time.Second); len(w.replies(last)) == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no answer\n%s", w.logs)
		}
	}
	w.wantReplies(last, "MODEL-SENTINEL")
	w.wantStopped(stop, nil)
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	// The sentinels were really in use.
	mu.Lock()
	for _, want := range []string{key, "TEXT-SENTINEL", "NAME-SENTINEL", "PERSONA-SENTINEL", "break the model"} {
		if !strings.Contains(received, want) {
			t.Errorf("%s never reached the model server", want)
		}
	}
	mu.Unlock()
	logs := w.logs.String()
	for _, want := range []string{`"outcome":"replied"`, `"outcome":"failed"`, `"outcome":"dropped"`, `"code":"runner: panicked"`} {
		if !strings.Contains(logs, want) {
			t.Errorf("no %s in the log", want)
		}
	}
	found := map[string]string{"the log": logs}
	files, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(files) == 0 {
		t.Fatal("no state files", err)
	}
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(filepath.Dir(path), f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		found[f.Name()] = string(b)
	}
	for where, content := range found {
		if i := strings.Index(content, "SENTINEL"); i >= 0 {
			t.Errorf("text in %s: %q", where, content[max(0, i-40):min(len(content), i+40)])
		}
	}
}
