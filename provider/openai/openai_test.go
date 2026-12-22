package openai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/provider"
	"github.com/njdaniel/conch-agents/provider/internal/wiretest"
	"github.com/njdaniel/conch-agents/secret"
)

const good = `{"id":"x","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"hi",` +
	`"refusal":null,"reasoning_content":"SENTINEL","reasoning":"SENTINEL"}}],` +
	`"usage":{"prompt_tokens":4,"completion_tokens":2,"total_tokens":6}}`

func key(t *testing.T) secret.Secret {
	t.Helper()
	t.Setenv("TEST_KEY", "SENTINEL-key")
	k, err := secret.FromEnv("TEST_KEY")
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func mk(t *testing.T, e provider.Endpoint, timeout time.Duration) core.Provider {
	t.Helper()
	p, err := New(Config{Endpoint: e, Model: "SENTINEL-model", Key: key(t), Timeout: timeout})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRequest(t *testing.T) {
	for _, tc := range []struct {
		key      secret.Secret
		newLimit bool
		auth     []string
		limit    string
	}{
		{key(t), false, []string{"Bearer SENTINEL-key"}, "max_tokens"},
		{secret.Secret{}, true, nil, "max_completion_tokens"},
	} {
		var path, body string
		var auth []string
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			path, auth, body = r.Method+" "+r.URL.Path, r.Header["Authorization"], string(b)
			_, _ = io.WriteString(w, good)
		}))
		p, err := New(Config{Endpoint: wiretest.Endpoint(t, s.URL+"/v1"), Model: "org/m", Key: tc.key,
			Timeout: 10 * time.Second, MaxCompletionTokens: tc.newLimit})
		if err != nil {
			t.Fatal(err)
		}
		out, err := p.Chat(context.Background(), wiretest.Request())
		s.Close()
		if err != nil || out.Text != "hi" || out.Stop != core.StopEnd || out.Usage == nil || *out.Usage != (core.Usage{InputTokens: 4, OutputTokens: 2}) {
			t.Errorf("got %q, %v, %+v, %v", out.Text, out.Stop, out.Usage, err)
		}
		want := `{"model":"org/m","messages":[{"role":"system","content":"SENTINEL system"},` +
			`{"role":"user","content":"SENTINEL question"}],"stream":false,"temperature":0.5,"` + tc.limit + `":50}`
		if path != "POST /v1/chat/completions" || strings.Join(auth, "|") != strings.Join(tc.auth, "|") || body != want {
			t.Errorf("sent %s, authorization %q\n got %s\nwant %s", path, auth, body, want)
		}
		if id := p.Identity(); id != (core.ProviderIdentity{Adapter: "openai", Endpoint: s.URL + "/v1", Model: "org/m", Hosting: core.HostingLocal}) {
			t.Errorf("identity %+v", id)
		}
	}
}

func TestAnswers(t *testing.T) {
	out, err := wiretest.Answer(t, mk, strings.Replace(good, `"stop"`, `"length"`, 1))
	if err != nil || out.Stop != core.StopLength {
		t.Errorf("cut short: got %v, %v", out.Stop, err)
	}
	const usage = `{"prompt_tokens":4,"completion_tokens":2,"total_tokens":6}`
	for _, u := range []string{
		`null`, `{}`, `[]`, `"SENTINEL"`, `{"prompt_tokens":4}`, `{"completion_tokens":2}`,
		`{"prompt_tokens":0,"completion_tokens":0}`, `{"prompt_tokens":-4,"completion_tokens":2}`,
	} {
		out, err := wiretest.Answer(t, mk, strings.Replace(good, usage, u, 1))
		if err != nil || out.Text != "hi" || out.Usage != nil {
			t.Errorf("usage %s: got %+v, %v", u, out.Usage, err)
		}
	}
	out, err = wiretest.Answer(t, mk, strings.Replace(good, `,"usage":`+usage, "", 1))
	if err != nil || out.Usage != nil {
		t.Errorf("no usage: got %+v, %v", out.Usage, err)
	}
}

func TestFailures(t *testing.T) {
	bad := func(want core.ProviderErrorKind, name, old, new string) wiretest.Bad {
		body := strings.Replace(good, old, new, 1)
		if body == good {
			t.Fatal(name)
		}
		return wiretest.Bad{Name: name, Body: body, Want: want}
	}
	const refused, broken = core.ProviderRefused, core.ProviderBadResponse
	const stop = `"finish_reason":"stop"`
	wiretest.Failures(t, mk, good, []wiretest.Bad{
		bad(refused, "refusal", `"refusal":null`, `"refusal":"SENTINEL"`),
		bad(refused, "content filter", stop, `"finish_reason":"content_filter"`),
		bad(broken, "asks for a tool", stop, `"finish_reason":"tool_calls"`),
		bad(broken, "asks for a function", stop, `"finish_reason":"function_call"`),
		bad(broken, "tool call", `"refusal":null`, `"tool_calls":[{"id":"SENTINEL"}]`),
		bad(broken, "unknown reason", stop, `"finish_reason":"SENTINEL"`),
		bad(broken, "null reason", stop, `"finish_reason":null`),
		bad(broken, "no reason", stop+",", ``),
		bad(broken, "null content", `"content":"hi"`, `"content":null`),
		bad(broken, "no content", `"content":"hi",`, ``),
		bad(broken, "empty content", `"content":"hi"`, `"content":""`),
		bad(broken, "content parts", `"content":"hi"`, `"content":[{"type":"text","text":"SENTINEL"}]`),
		bad(broken, "reasoning in the text", `"hi"`, `"SENTINEL</think>hi"`),
		bad(broken, "no choices field", `"choices"`, `"c"`),
		{Name: "no choice", Body: `{"choices":[]}`, Want: broken},
		{Name: "null choice", Body: `{"choices":[null]}`, Want: broken},
		{Name: "choices as object", Body: `{"choices":{"0":"SENTINEL"}}`, Want: broken},
		bad(broken, "two choices", `"choices":[`, `"choices":[{"finish_reason":"stop","message":{"content":"SENTINEL"}},`),
	})
}

func TestCancel(t *testing.T)        { wiretest.Cancel(t, mk) }
func TestRefusedUnsent(t *testing.T) { wiretest.RefusedUnsent(t, mk) }

func TestRedirectKeepsTheKey(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("followed a redirect") }))
	defer other.Close()
	s := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusPermanentRedirect))
	defer s.Close()
	if _, err := mk(t, wiretest.Endpoint(t, s.URL), 10*time.Second).Chat(context.Background(), wiretest.Request()); err == nil {
		t.Error("no error")
	}
}

// Anything in the caller's context that watches HTTP calls would see the key.
func TestTraceCannotSeeTheKey(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, good) }))
	defer s.Close()
	ctx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{
		WroteHeaderField: func(string, []string) { t.Error("a hook saw the headers") },
	})
	if _, err := mk(t, wiretest.Endpoint(t, s.URL), 10*time.Second).Chat(ctx, wiretest.Request()); err != nil {
		t.Error(err)
	}
}

func TestNewRefuses(t *testing.T) {
	good := Config{Endpoint: wiretest.Endpoint(t, "http://localhost:8000/v1"), Model: "m", Timeout: time.Second}
	for name, tc := range map[string]struct {
		change func(*Config)
		want   error
	}{
		"endpoint": {func(c *Config) { c.Endpoint = provider.Endpoint{} }, provider.InvalidEndpoint},
		"timeout":  {func(c *Config) { c.Timeout = 0 }, provider.InvalidHTTPLimits},
		"model":    {func(c *Config) { c.Model = "a b" }, provider.InvalidModel},
		"cloud":    {func(c *Config) { c.Model = "gpt-oss:120b-cloud" }, provider.NotLocal},
	} {
		c := good
		tc.change(&c)
		if p, err := New(c); err != tc.want || p != nil {
			t.Errorf("%s: got %v", name, err)
		}
	}
}
