package ollama

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/provider"
	"github.com/njdaniel/conch-agents/provider/internal/wire"
	"github.com/njdaniel/conch-agents/provider/internal/wiretest"
)

const good = `{"model":"m","message":{"role":"assistant","content":"hi","thinking":"SENTINEL"},` +
	`"done":true,"done_reason":"stop","prompt_eval_count":3,"eval_count":2}`

func mk(t *testing.T, e provider.Endpoint, timeout time.Duration) core.Provider {
	t.Helper()
	p, err := New(Config{Endpoint: e, Model: "SENTINEL-model:8b", Timeout: timeout})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRequest(t *testing.T) {
	for _, tc := range []struct {
		model, sent string
		context     int
		options     string
	}{
		{"llama3.1:8b", "llama3.1:8b:local", 0, `{"num_predict":50,"temperature":0.5}`},
		{"m", "m:latest:local", 8192, `{"num_predict":50,"temperature":0.5,"num_ctx":8192}`},
		{"m:local", "m:latest:local", 0, `{"num_predict":50,"temperature":0.5}`},
	} {
		var path, auth, body string
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			path, auth, body = r.Method+" "+r.URL.Path, r.Header.Get("Authorization"), string(b)
			_, _ = io.WriteString(w, good)
		}))
		p, err := New(Config{Endpoint: wiretest.Endpoint(t, s.URL), Model: tc.model, Timeout: 10 * time.Second, ContextTokens: tc.context})
		if err != nil {
			t.Fatal(err)
		}
		out, err := p.Chat(context.Background(), wiretest.Request())
		s.Close()
		if err != nil || out.Text != "hi" || out.Stop != core.StopEnd || out.Usage == nil || *out.Usage != (core.Usage{InputTokens: 3, OutputTokens: 2}) {
			t.Errorf("got %q, %v, %+v, %v", out.Text, out.Stop, out.Usage, err)
		}
		want := `{"model":"` + tc.sent + `","messages":[{"role":"system","content":"SENTINEL system"},` +
			`{"role":"user","content":"SENTINEL question"}],"stream":false,"think":false,"truncate":false,"shift":false,"options":` + tc.options + `}`
		if path != "POST /api/chat" || auth != "" || body != want {
			t.Errorf("sent %s, authorization %q\n got %s\nwant %s", path, auth, body, want)
		}
		if id := p.Identity(); id != (core.ProviderIdentity{Adapter: "ollama", Endpoint: s.URL, Model: tc.model, Hosting: core.HostingLocal}) {
			t.Errorf("identity %+v", id)
		}
	}
}

func TestAnswers(t *testing.T) {
	out, err := wiretest.Answer(t, mk, strings.Replace(good, `"stop"`, `"length"`, 1))
	if err != nil || out.Stop != core.StopLength {
		t.Errorf("cut short: got %v, %v", out.Stop, err)
	}
	// Ollama leaves out a count of zero.
	for _, count := range []string{`,"prompt_eval_count":3`, `,"eval_count":2`} {
		out, err := wiretest.Answer(t, mk, strings.Replace(good, count, "", 1))
		if err != nil || out.Text != "hi" || out.Usage != nil {
			t.Errorf("without %s: got %+v, %v", count, out.Usage, err)
		}
	}
}

func TestFailures(t *testing.T) {
	bad := func(name, old, new string) wiretest.Bad {
		body := strings.Replace(good, old, new, 1)
		if body == good {
			t.Fatal(name)
		}
		return wiretest.Bad{Name: name, Body: body, Want: core.ProviderBadResponse}
	}
	wiretest.Failures(t, mk, good, []wiretest.Bad{
		bad("not done", `"done":true`, `"done":false`),
		bad("done missing", `"done":true,`, ``),
		bad("done as text", `"done":true`, `"done":"true"`),
		bad("no reason", `"done_reason":"stop",`, ``),
		bad("connection closed", `"done_reason":"stop"`, `"done_reason":""`),
		bad("unknown reason", `"done_reason":"stop"`, `"done_reason":"SENTINEL"`),
		bad("only loaded", `"content":"hi"`, `"content":""`),
		bad("no message", `"message"`, `"msg"`),
		bad("message as text", `{"role":"assistant","content":"hi","thinking":"SENTINEL"}`, `"SENTINEL"`),
		bad("content as list", `"content":"hi"`, `"content":["SENTINEL"]`),
		bad("only reasoning", `"content":"hi",`, ``),
		bad("reasoning in the text", `"hi"`, `"<think>SENTINEL</think>hi"`),
		bad("tool call", `"content":"hi"`, `"content":"hi","tool_calls":[{"function":{"name":"SENTINEL"}}]`),
		bad("remote host", `"model":"m"`, `"model":"m","remote_host":"https://ollama.com:443"`),
		bad("remote model", `"model":"m"`, `"model":"m","remote_model":"SENTINEL"`),
	})
}

func TestCancel(t *testing.T)        { wiretest.Cancel(t, mk) }
func TestRefusedUnsent(t *testing.T) { wiretest.RefusedUnsent(t, mk) }

func TestNewRefuses(t *testing.T) {
	good := Config{Endpoint: wiretest.Endpoint(t, "http://localhost:11434"), Model: "m", Timeout: time.Second}
	for name, tc := range map[string]struct {
		change func(*Config)
		want   error
	}{
		"endpoint": {func(c *Config) { c.Endpoint = provider.Endpoint{} }, provider.InvalidEndpoint},
		"timeout":  {func(c *Config) { c.Timeout = 0 }, provider.InvalidHTTPLimits},
		"model":    {func(c *Config) { c.Model = "" }, provider.InvalidModel},
		"context":  {func(c *Config) { c.ContextTokens = -1 }, provider.InvalidModel},
		"cloud":    {func(c *Config) { c.Model = "gpt-oss:120b-cloud" }, provider.NotLocal},
	} {
		c := good
		tc.change(&c)
		if p, err := New(c); err != tc.want || p != nil {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestLocalOnly(t *testing.T) {
	for in, want := range map[string]string{
		"m":                       "m:latest:local",
		"m:local":                 "m:latest:local",
		"m:LOCAL":                 "m:latest:local",
		"m:latest":                "m:latest:local",
		"m:latest:local":          "m:latest:local",
		"n:8b":                    "n:8b:local",
		"n:8b:Local":              "n:8b:local",
		"ns/m":                    "ns/m:latest:local",
		"host:5000/ns/m":          "host:5000/ns/m:latest:local",
		"host:5000/ns/m:8b:local": "host:5000/ns/m:8b:local",
		"local":                   "local:latest:local",
	} {
		if got, err := localOnly(in); err != nil || got != want {
			t.Errorf("%s: got %s, %v, want %s", in, got, err, want)
		}
	}
	for in, want := range map[string]error{
		"m:local:local": provider.InvalidModel, "m:a:b": provider.InvalidModel, "m:": provider.InvalidModel,
		"m::local": provider.InvalidModel, ":local": provider.InvalidModel, ":8b": provider.InvalidModel, "ns/": provider.InvalidModel,
		"m:cloud:local": provider.NotLocal, "m:8b-CLOUD:local": provider.NotLocal, "m:local:cloud": provider.NotLocal,
	} {
		if got, err := localOnly(in); err != want || got != "" {
			t.Errorf("%s: got %q, %v, want %v", in, got, err, want)
		}
	}
}

// A hosted server is one that the operator opted in to, so its cloud models are
// allowed and names are sent unchanged. Nothing is contacted here.
func TestHosted(t *testing.T) {
	const url = "https://models.example.com"
	e, err := provider.NewEndpoint(url, core.HostingHosted, url)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"m", "m:local", "gpt-oss:120b-cloud"} {
		p, err := New(Config{Endpoint: e, Model: name, Timeout: time.Second})
		if err != nil || p.model != name || p.Identity().Hosting != core.HostingHosted {
			t.Errorf("%s: got %+v, %v", name, p, err)
		}
	}
	answer := wire.Object{
		"done": true, "done_reason": "stop", "remote_host": "https://ollama.com:443", "remote_model": "m",
		"message": wire.Object{"content": "hi"},
	}
	if out, err := read(answer, core.HostingHosted); err != nil || out.Text != "hi" {
		t.Errorf("hosted: got %v", err)
	}
	if _, err := read(answer, 0); err == nil {
		t.Error("an unknown hosting counted as hosted")
	}
}

// Runs only if CONCH_AGENTS_OLLAMA_MODEL names a model that Ollama on this
// machine has. It is kept off the GPU and unloaded afterwards, so that it doesn't
// disturb other programs.
func TestRealOllama(t *testing.T) {
	model := os.Getenv("CONCH_AGENTS_OLLAMA_MODEL")
	if model == "" {
		t.Skip("CONCH_AGENTS_OLLAMA_MODEL isn't set")
	}
	// Adds options that the adapter doesn't have.
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
			return
		}
		in["options"].(map[string]any)["num_gpu"] = 0
		in["keep_alive"] = 0
		b, _ := json.Marshal(in)
		req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, "http://localhost:11434"+r.URL.Path, bytes.NewReader(b))
		if err != nil {
			t.Error(err)
			return
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = res.Body.Close() }()
		w.WriteHeader(res.StatusCode)
		_, _ = io.Copy(w, res.Body)
	}))
	defer s.Close()
	p, err := New(Config{Endpoint: wiretest.Endpoint(t, s.URL), Model: model, Timeout: 5 * time.Minute, ContextTokens: 512})
	if err != nil {
		t.Fatal(err)
	}
	r := core.ChatRequest{
		System:          "Answer in one short sentence.",
		Messages:        []core.ChatMessage{{Role: core.RoleUser, Text: "What colour is a clear daytime sky?"}},
		MaxOutputTokens: 30,
	}
	out, err := p.Chat(context.Background(), r)
	if err != nil || out.Usage == nil || out.Usage.OutputTokens > r.MaxOutputTokens {
		t.Fatalf("got %+v, %v", out, err)
	}
	t.Logf("answer: %q, %v, %+v", out.Text, out.Stop, *out.Usage)

	r.MaxOutputTokens = 2
	if out, err := p.Chat(context.Background(), r); err != nil || out.Stop != core.StopLength {
		t.Errorf("a cut answer: got %v, %v", out, err)
	}
	r.Messages[0].Text = strings.Repeat("blue sky ", 1000)
	if out, err := p.Chat(context.Background(), r); !errors.Is(err, core.ProviderRefused) {
		t.Errorf("a prompt that doesn't fit: got %v, %v", out, err)
	}
	p.model = "conch-agents-no-such-model:latest:local"
	if _, err := p.Chat(context.Background(), r); !errors.Is(err, core.ProviderRefused) {
		t.Errorf("no such model: got %v", err)
	}
}
