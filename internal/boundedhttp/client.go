// Package boundedhttp makes HTTP calls that can't run forever, grow without
// limit or end up somewhere unexpected. Model providers and the Conch transport
// share it, so it knows nothing about either.
//
// Each call is one attempt on its own connection. There is no option to follow
// redirects, use a proxy or skip TLS verification.
package boundedhttp

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

// Error is why a call failed. It is only a code, because the errors of net/http
// can repeat addresses and header values.
type Error uint8

const (
	InvalidOptions Error = iota + 1
	InvalidRequest       // nothing was sent
	Timeout
	Canceled    // the caller's context was cancelled
	Blocked     // the name or address leads somewhere not allowed
	Unavailable // the connection closed before any answer
	Redirected
	TooLarge
	BadResponse // the answer wasn't valid HTTP, or was cut short
	UnknownHost // the name has no address, or couldn't be looked up
	// NotConnected means that there was no connection, even if that took all of
	// Options.Timeout, so nothing was sent. If the caller's own deadline passed
	// first, it is Timeout.
	NotConnected
)

var errorNames = [...]string{
	InvalidOptions: "invalid_options",
	InvalidRequest: "invalid_request",
	Timeout:        "timeout",
	Canceled:       "canceled",
	Blocked:        "blocked",
	Unavailable:    "unavailable",
	Redirected:     "redirected",
	TooLarge:       "too_large",
	BadResponse:    "bad_response",
	UnknownHost:    "unknown_host",
	NotConnected:   "not_connected",
}

func (e Error) Error() string {
	if int(e) < len(errorNames) && errorNames[e] != "" {
		return "http: " + errorNames[e]
	}
	return "http: invalid"
}

const (
	// maxResponse stops a mistaken setting from removing the limit in effect.
	maxResponse = 64 << 20
	maxHeader   = 64 << 10
)

// Options must all be chosen by the caller: a zero Timeout or MaxResponse is
// refused, and never means unlimited.
type Options struct {
	Timeout     time.Duration // for the whole call, from name lookup to last byte
	MaxResponse int           // bytes of body, at most 64 MiB
	LocalOnly   bool          // connect only to addresses for which IsLocal is true
}

// Client is safe for concurrent use.
type Client struct {
	timeout   time.Duration
	limit     int
	localOnly bool
	dialer    *net.Dialer
	tls       *tls.Config
	transport *http.Transport
}

func New(o Options) (*Client, error) {
	if o.Timeout <= 0 || o.MaxResponse <= 0 || o.MaxResponse > maxResponse {
		return nil, InvalidOptions
	}
	d := &net.Dialer{
		ControlContext: checkDial(o.LocalOnly),
		Resolver:       newResolver(new(net.Dialer).DialContext),
	}
	config := &tls.Config{MinVersion: tls.VersionTLS12}
	// Reused connections and HTTP/2 are off because net/http silently sends a
	// request again when either fails in certain ways.
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	t := &http.Transport{
		Proxy: nil, // not http.ProxyFromEnvironment
		DialContext: forCall(func(ctx context.Context, network, address string) (net.Conn, error) {
			return ownLookup(d).DialContext(ctx, network, address)
		}),
		DialTLSContext: forCall(func(ctx context.Context, network, address string) (net.Conn, error) {
			return (&tls.Dialer{NetDialer: ownLookup(d), Config: config}).DialContext(ctx, network, address)
		}),
		Protocols:              protocols,
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: maxHeader,
	}
	return &Client{timeout: o.Timeout, limit: o.MaxResponse, localOnly: o.LocalOnly, dialer: d, tls: config, transport: t}, nil
}

// LocalOnly reports whether the client connects only to local addresses.
func (c *Client) LocalOnly() bool { return c.localOnly }

// Response is an answer with any status except a redirect. Printing it shows
// only the status and size.
type Response struct {
	Status     int
	RetryAfter time.Duration // between zero and MaxRetryAfter; zero if absent
	Body       []byte        `json:"-"` // untrusted
}

func (r Response) Format(f fmt.State, _ rune) {
	_, _ = fmt.Fprintf(f, "status %d (%d bytes)", r.Status, len(r.Body))
}

func (r Response) LogValue() slog.Value { return slog.StringValue(fmt.Sprint(r)) }

// Do makes one attempt. Its errors are always an Error. A caller must not
// assume that a failed request had no effect.
//
// If the status is 400 or above and the body is too large or broken, Do returns
// the status with no body, because the status already says what went wrong.
//
// The header may not name anything net/http sets itself, such as Host or
// Content-Length. An httptrace hook already in ctx sees every header sent,
// Authorization included, so never pass a context that has one.
func (c *Client) Do(ctx context.Context, method, rawURL string, header http.Header, body []byte) (Response, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return Response{}, InvalidRequest
	}
	clean, ok := cleanHeader(header)
	if !ok {
		return Response{}, InvalidRequest
	}
	caller := ctx
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	var connected, answered atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn:              func(httptrace.GotConnInfo) { connected.Store(true) },
		GotFirstResponseByte: func() { answered.Store(true) },
	})
	ctx = context.WithValue(ctx, callKey{}, ctx)
	req, err := http.NewRequestWithContext(ctx, method, rawURL, bytes.NewReader(body))
	if err != nil {
		return Response{}, InvalidRequest
	}
	req.Header = clean

	// RoundTrip, unlike http.Client, never follows a redirect.
	res, err := c.transport.RoundTrip(req)
	if err != nil {
		e := reduce(ctx, err, answered.Load())
		if !connected.Load() && (e == Unavailable || e == Timeout && caller.Err() == nil) {
			e = NotConnected
		}
		return Response{}, e
	}
	defer func() { _ = res.Body.Close() }()

	switch {
	case res.StatusCode < 200:
		return Response{}, BadResponse
	case res.StatusCode >= 300 && res.StatusCode < 400:
		return Response{}, Redirected
	}
	out := Response{
		Status:     res.StatusCode,
		RetryAfter: retryAfter(res.Header.Get("Retry-After"), time.Now()),
	}
	out.Body, err = c.read(res)
	if err != nil && res.StatusCode < 400 {
		return Response{}, reduce(ctx, err, true)
	}
	return out, nil
}

// read stops one byte past the limit, whatever length the server declared.
func (c *Client) read(res *http.Response) ([]byte, error) {
	if res.ContentLength > int64(c.limit) {
		return nil, TooLarge
	}
	// We didn't ask for compression, and a small body can expand to a huge one.
	if e := res.Header.Get("Content-Encoding"); e != "" && !strings.EqualFold(e, "identity") {
		return nil, BadResponse
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, int64(c.limit)+1))
	if err != nil {
		return nil, err
	}
	if len(b) > c.limit {
		return nil, TooLarge
	}
	return b, nil
}

// reduce turns any error into an Error, dropping its text.
func reduce(ctx context.Context, err error, answered bool) Error {
	switch ctx.Err() {
	case context.DeadlineExceeded:
		return Timeout
	case context.Canceled:
		return Canceled
	}
	if e, ok := errors.AsType[Error](err); ok {
		return e
	}
	if e, ok := errors.AsType[net.Error](err); ok && e.Timeout() {
		return Timeout
	}
	if answered {
		return BadResponse
	}
	if _, ok := errors.AsType[*net.DNSError](err); ok {
		return UnknownHost
	}
	return Unavailable
}
