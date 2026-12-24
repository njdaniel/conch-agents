package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/internal/boundedhttp"
	"github.com/njdaniel/conch-agents/secret"
)

const (
	keySentinel    = "SENTINEL-key"
	promptSentinel = "SENTINEL-prompt"
	answerSentinel = "SENTINEL-answer"
)

type answer struct {
	Text string `json:"text"`
	In   *int   `json:"in"`
	Out  *int   `json:"out"`
}

func newClient(t *testing.T, url string, timeout time.Duration) *Client {
	t.Helper()
	e, err := NewEndpoint(url, local, "")
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewClient(e, timeout, 1000)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPostJSON(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Method != "POST" || r.URL.Path != "/v1/chat" || r.Header.Get("Authorization") != "Bearer k" ||
			r.Header.Get("Content-Type") != "application/json" || string(b) != `{"q":"hi"}` {
			t.Errorf("got %s %s %v %s", r.Method, r.URL.Path, r.Header, b)
		}
		_, _ = io.WriteString(w, `{"text":"yes","in":3,"out":4,"new_field":1}`)
	}))
	defer s.Close()
	header := http.Header{"Authorization": {"Bearer k"}}
	var out answer
	err := newClient(t, s.URL+"/v1", 10*time.Second).PostJSON(context.Background(), "/chat", header, map[string]string{"q": "hi"}, &out)
	if err != nil || out.Text != "yes" || *out.In != 3 || *out.Out != 4 {
		t.Errorf("got %+v, %v", out, err)
	}
	if len(header) != 1 {
		t.Error("the caller's header was changed")
	}
}

func TestNewClientRefuses(t *testing.T) {
	if _, err := NewClient(Endpoint{}, time.Second, 1); err != InvalidEndpoint {
		t.Errorf("zero endpoint: %v", err)
	}
	e, err := NewEndpoint("http://localhost", local, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewClient(e, 0, 1); err != InvalidHTTPLimits {
		t.Errorf("no timeout: %v", err)
	}
	if _, err := NewClient(e, time.Second, 0); err != InvalidHTTPLimits {
		t.Errorf("no size limit: %v", err)
	}
}

// Builds the endpoint by hand, to stand in for a "localhost" that the hosts file
// or DNS sends elsewhere.
func TestLocalEndpointIsCheckedWhenDialling(t *testing.T) {
	for _, h := range []core.Hosting{local, 0} {
		c, err := NewClient(Endpoint{"http://8.8.8.8", h}, 10*time.Second, 1000)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		err = c.PostJSON(context.Background(), "/chat", nil, 1, new(answer))
		if !errors.Is(err, core.ProviderUnavailable) || time.Since(start) > 5*time.Second {
			t.Errorf("hosting %v: got %v after %v", h, err, time.Since(start))
		}
	}
}

func TestPathCannotLeaveTheEndpoint(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("sent a request for %s", r.RequestURI)
	}))
	defer s.Close()
	c := newClient(t, s.URL+"/team-a/v1", time.Second)
	for _, path := range []string{
		"", ".example.com/", "@example.com/", ":81/", ".example.com", "chat",
		"/", "//x", "/x/", "/.", "/models/../../../team-b/v1/chat", "/x/..",
		"/%2e%2e/x", "/x?key=1", "/x?", "/x#f", "/a\\..\\b", "/x HTTP/1.1", "/x\r\nEvil: 1", "/\u00e9",
	} {
		if err := c.PostJSON(context.Background(), path, nil, 1, new(answer)); !errors.Is(err, core.ProviderRefused) {
			t.Errorf("%q: got %v", path, err)
		}
	}
}

// Every way a call can fail gives the right kind, and shows no key, prompt or
// answer in the error or in a log of it.
func TestFailures(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(keyFile, []byte(keySentinel), 0o600); err != nil {
		t.Fatal(err)
	}
	key, err := secret.FromFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}

	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "99999999")
			w.WriteHeader(code)
			// Real providers do repeat keys and prompts in their errors.
			_, _ = fmt.Fprint(w, r.Header.Get("Authorization"))
			_, _ = io.Copy(w, r.Body)
		}
	}
	body := func(s string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, s) }
	}
	type tc struct {
		handler http.HandlerFunc
		want    core.ProviderErrorKind
		retry   time.Duration
	}
	cases := map[string]tc{
		"slow": {func(_ http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body) // or the server won't notice us leaving
			<-r.Context().Done()
		}, core.ProviderTimeout, 0},
		"oversized":     {body(`"` + strings.Repeat(answerSentinel, 100) + `"`), core.ProviderBadResponse, 0},
		"not JSON":      {body("<html>" + answerSentinel), core.ProviderBadResponse, 0},
		"wrong type":    {body(`{"text":["` + answerSentinel + `"]}`), core.ProviderBadResponse, 0},
		"trailing data": {body(`{"text":"a"}` + answerSentinel), core.ProviderBadResponse, 0},
		"empty":         {body(""), core.ProviderBadResponse, 0},
		"redirect": {func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/"+answerSentinel, http.StatusTemporaryRedirect)
		}, core.ProviderUnavailable, 0},
		"dropped": {func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, core.ProviderUnavailable, 0},
	}
	for code, kind := range map[int]core.ProviderErrorKind{
		400: core.ProviderRefused, 401: core.ProviderAuth, 403: core.ProviderAuth, 404: core.ProviderRefused,
		413: core.ProviderRefused, 422: core.ProviderRefused, 429: core.ProviderRateLimited,
		418: core.ProviderUnavailable, 500: core.ProviderUnavailable, 503: core.ProviderUnavailable,
	} {
		cases[fmt.Sprint(code)] = tc{status(code), kind, time.Hour}
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := httptest.NewServer(tc.handler)
			defer s.Close()
			timeout := 10 * time.Second
			if tc.want == core.ProviderTimeout {
				timeout = 200 * time.Millisecond
			}
			err := newClient(t, s.URL, timeout).PostJSON(context.Background(), "/chat",
				http.Header{"Authorization": {"Bearer " + key.Reveal()}},
				map[string]string{"prompt": promptSentinel}, new(answer))

			var pe *core.ProviderError
			if !errors.As(err, &pe) || pe.Kind != tc.want || pe.RetryAfter != tc.retry {
				t.Fatalf("got %#v, want %v after %v", err, tc.want, tc.retry)
			}
			var log bytes.Buffer
			slog.New(slog.NewJSONHandler(&log, nil)).Error("call failed", "err", err, "key", key)
			js, _ := json.Marshal(err)
			out := fmt.Sprintf("%v %+v %#v %s %s", err, err, err, js, log.String())
			if strings.Contains(out, "SENTINEL") {
				t.Errorf("leaked: %s", out)
			}
			if pe.NotSent {
				t.Error("the server got it, so it may have cost something")
			}
		})
	}
}

func TestNotSent(t *testing.T) {
	closed := httptest.NewServer(nil)
	closed.Close() // nothing listens there now
	// It accepts, but never answers the TLS handshake, so no request is sent.
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = silent.Close() }()
	for name, url := range map[string]string{
		"refused":     closed.URL,
		"never ready": "https://" + silent.Addr().String(),
	} {
		err := newClient(t, url, 500*time.Millisecond).PostJSON(context.Background(), "/chat", nil, 1, new(answer))
		var pe *core.ProviderError
		if !errors.As(err, &pe) || pe.Kind != core.ProviderUnavailable || !pe.NotSent {
			t.Errorf("%s: got %#v", name, err)
		}
	}
	for err, want := range map[boundedhttp.Error]bool{
		boundedhttp.NotConnected: true, boundedhttp.UnknownHost: true, boundedhttp.Blocked: true,
		boundedhttp.Unavailable: false, boundedhttp.Timeout: false, boundedhttp.Canceled: false,
		boundedhttp.TooLarge: false, boundedhttp.BadResponse: false, boundedhttp.Redirected: false,
	} {
		if notSent(err) != want {
			t.Errorf("%v: %v", err, !want)
		}
	}
}

func TestUsage(t *testing.T) {
	n := func(i int) *int { return &i }
	for _, tc := range []struct {
		in, out *int
		ok      bool
	}{
		{n(3), n(4), true}, {n(0), n(0), true},
		{nil, nil, false}, {n(3), nil, false}, {nil, n(4), false}, {n(-1), n(4), false}, {n(3), n(-1), false},
	} {
		got := Usage(tc.in, tc.out)
		if (got != nil) != tc.ok || (tc.ok && (got.InputTokens != *tc.in || got.OutputTokens != *tc.out)) {
			t.Errorf("got %+v, want ok=%v", got, tc.ok)
		}
	}
}
