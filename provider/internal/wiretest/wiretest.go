// Package wiretest is the tests that every model adapter must pass, whatever
// its API looks like. It uses only servers on this machine.
package wiretest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/provider"
	"github.com/njdaniel/conch-agents/provider/internal/wire"
)

// Sentinel marks text that must never appear in an error or a log.
const Sentinel = "SENTINEL"

// Request is a valid request whose text is marked.
func Request() core.ChatRequest {
	return core.ChatRequest{
		System:          Sentinel + " system",
		Messages:        []core.ChatMessage{{Role: core.RoleUser, Text: Sentinel + " question"}},
		MaxOutputTokens: 50,
		Temperature:     0.5,
	}
}

// Endpoint declares a test server local.
func Endpoint(t *testing.T, url string) provider.Endpoint {
	t.Helper()
	e, err := provider.NewEndpoint(url, core.HostingLocal, "")
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// Maker makes the adapter under test for one server.
type Maker func(t *testing.T, e provider.Endpoint, timeout time.Duration) core.Provider

// Answer serves one body with status 200 and returns what the adapter made of it.
func Answer(t *testing.T, mk Maker, body string) (core.ChatResponse, error) {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, body)
	}))
	defer s.Close()
	return mk(t, Endpoint(t, s.URL), 10*time.Second).Chat(context.Background(), Request())
}

// Bad is an answer with status 200 that must fail.
type Bad struct {
	Name, Body string
	Want       core.ProviderErrorKind
}

// Failures checks that everything that can go wrong gives the right kind after
// one attempt, and shows none of the texts involved. good is an answer that the
// adapter accepts.
func Failures(t *testing.T, mk Maker, good string, bad []Bad) {
	if _, err := Answer(t, mk, good); err != nil {
		t.Fatalf("the good answer failed: %v", err)
	}
	type tc struct {
		handler http.HandlerFunc
		want    core.ProviderErrorKind
		retry   time.Duration
	}
	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(code)
			// Real servers do repeat keys, model names and prompts in errors.
			_, _ = fmt.Fprint(w, r.Header)
			_, _ = io.Copy(w, r.Body)
		}
	}
	body := func(s string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, s) }
	}
	cases := map[string]tc{
		"slow": {func(_ http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			<-r.Context().Done()
		}, core.ProviderTimeout, 0},
		"dropped": {func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, core.ProviderUnavailable, 0},
		"redirect": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "/"+Sentinel)
			w.WriteHeader(http.StatusTemporaryRedirect)
		}, core.ProviderUnavailable, 0},
		"cut short": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", fmt.Sprint(len(good)+1))
			_, _ = io.WriteString(w, good)
		}, core.ProviderBadResponse, 0},
		"no content": {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }, core.ProviderBadResponse, 0},
		"switching protocols": {func(w http.ResponseWriter, _ *http.Request) {
			c, _, err := http.NewResponseController(w).Hijack()
			if err == nil {
				_, _ = io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: x\r\n\r\n")
				_ = c.Close()
			}
		}, core.ProviderBadResponse, 0},
		"oversized":         {body(good + strings.Repeat(" ", wire.MaxResponse)), core.ProviderBadResponse, 0},
		"empty":             {body(""), core.ProviderBadResponse, 0},
		"not JSON":          {body("<html>" + Sentinel), core.ProviderBadResponse, 0},
		"list":              {body("[" + good + "]"), core.ProviderBadResponse, 0},
		"trailing data":     {body(good + good), core.ProviderBadResponse, 0},
		"repeated key":      {body(`{"x":1,"x":2,` + good[1:]), core.ProviderBadResponse, 0},
		"invalid UTF-8":     {body("{\"x\":\"\xff\"," + good[1:]), core.ProviderBadResponse, 0},
		"deep":              {body(`{"x":` + strings.Repeat("[", 500) + strings.Repeat("]", 500) + "," + good[1:]), core.ProviderBadResponse, 0},
		"error, status 200": {body(`{"error":"` + Sentinel + `",` + good[1:]), core.ProviderUnavailable, 0},
	}
	for code, kind := range map[int]core.ProviderErrorKind{
		400: core.ProviderRefused, 401: core.ProviderAuth, 403: core.ProviderAuth, 404: core.ProviderRefused,
		408: core.ProviderUnavailable, 413: core.ProviderRefused, 422: core.ProviderRefused,
		429: core.ProviderRateLimited, 500: core.ProviderUnavailable, 502: core.ProviderUnavailable,
		503: core.ProviderUnavailable, 504: core.ProviderUnavailable,
	} {
		cases[fmt.Sprint(code)] = tc{status(code), kind, 7 * time.Second}
	}
	for _, b := range bad {
		cases[b.Name] = tc{body(b.Body), b.Want, 0}
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				tc.handler(w, r)
			}))
			defer s.Close()
			timeout := 10 * time.Second
			if tc.want == core.ProviderTimeout {
				timeout = 200 * time.Millisecond
			}
			p := mk(t, Endpoint(t, s.URL), timeout)
			out, err := p.Chat(context.Background(), Request())
			var pe *core.ProviderError
			if !errors.As(err, &pe) || pe.Kind != tc.want || pe.RetryAfter != tc.retry {
				t.Fatalf("got %#v, want %v after %v", err, tc.want, tc.retry)
			}
			if out != (core.ChatResponse{}) {
				t.Error("a failure came with an answer")
			}
			if n := calls.Load(); n != 1 {
				t.Errorf("made %d attempts", n)
			}
			var log bytes.Buffer
			slog.New(slog.NewJSONHandler(&log, nil)).Error("failed", "err", err, "provider", p)
			js, _ := json.Marshal(err)
			// Only the provider itself may show its model's name.
			shown := strings.ReplaceAll(fmt.Sprintf("%v %+v %#v", p, p, p), p.Identity().Model, "")
			if out := fmt.Sprintf("%v %+v %#v %s %s %s", err, err, err, js, log.String(), shown); strings.Contains(out, Sentinel) {
				t.Errorf("leaked: %s", out)
			}
		})
	}
}

// Cancel checks that ending the context ends the request at the server too.
func Cancel(t *testing.T, mk Maker) {
	arrived, left := make(chan struct{}), make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // or the server won't notice us leaving
		close(arrived)
		<-r.Context().Done()
		close(left)
	}))
	defer s.Close()
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-arrived; cancel() }()
	_, err := mk(t, Endpoint(t, s.URL), 30*time.Second).Chat(ctx, Request())
	if !errors.Is(err, core.ProviderUnavailable) || ctx.Err() == nil {
		t.Errorf("got %v", err)
	}
	past, cancelPast := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelPast()
	if _, err := mk(t, Endpoint(t, s.URL), 30*time.Second).Chat(past, Request()); !errors.Is(err, core.ProviderTimeout) {
		t.Errorf("a deadline in the past: got %v", err)
	}
	select {
	case <-left:
	case <-time.After(10 * time.Second):
		t.Error("the request went on after it was cancelled")
	}
}

// RefusedUnsent checks that a request without an output limit never leaves.
func RefusedUnsent(t *testing.T, mk Maker) {
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("sent") }))
	defer s.Close()
	r := Request()
	r.MaxOutputTokens = 0
	if _, err := mk(t, Endpoint(t, s.URL), 10*time.Second).Chat(context.Background(), r); !errors.Is(err, core.ProviderRefused) {
		t.Errorf("got %v", err)
	}
}
