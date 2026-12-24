package boundedhttp

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const sentinel = "SENTINEL-do-not-print"

func client(t *testing.T, o Options) *Client {
	t.Helper()
	if o.Timeout == 0 {
		o.Timeout = 10 * time.Second
	}
	if o.MaxResponse == 0 {
		o.MaxResponse = 1000
	}
	c, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func serve(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.URL
}

// raw answers every connection with the same bytes, once the request is in.
func raw(t *testing.T, answer string) (url string, requests *atomic.Int32) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	requests = new(atomic.Int32)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			if _, err := http.ReadRequest(bufio.NewReader(conn)); err == nil {
				requests.Add(1)
				_, _ = io.WriteString(conn, answer)
			}
			_ = conn.Close()
		}
	}()
	return "http://" + l.Addr().String(), requests
}

func get(c *Client, url string) (Response, error) {
	return c.Do(context.Background(), http.MethodGet, url, http.Header{"Authorization": {sentinel}}, nil)
}

func wantErr(t *testing.T, err error, want Error) {
	t.Helper()
	if err != error(want) { // the bare code, with nothing wrapped around it
		t.Errorf("got %v, want %v", err, want)
	}
}

func TestOptionsAreRequired(t *testing.T) {
	for _, o := range []Options{
		{},
		{Timeout: time.Second},
		{MaxResponse: 1},
		{Timeout: -1, MaxResponse: 1},
		{Timeout: 1, MaxResponse: -1},
		{Timeout: 1, MaxResponse: maxResponse + 1},
	} {
		_, err := New(o)
		wantErr(t, err, InvalidOptions)
	}
}

func TestRequestIsSent(t *testing.T) {
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.WriteHeader(http.StatusCreated)
		_, _ = fmt.Fprintf(w, "%s %s %s %s", r.Method, r.URL.Path, r.Header.Get("X-Test"), b)
	})
	res, err := client(t, Options{LocalOnly: true}).Do(context.Background(), "POST", url+"/p", http.Header{"X-Test": {"h"}}, []byte("body"))
	if err != nil || res.Status != 201 || string(res.Body) != "POST /p h body" {
		t.Fatalf("got %v %q, %v", res, res.Body, err)
	}
}

func TestSizeLimit(t *testing.T) {
	for _, tc := range []struct {
		size    int
		chunked bool
		want    error
	}{
		{1000, false, nil}, {1000, true, nil}, {1001, false, TooLarge}, {1001, true, TooLarge},
	} {
		url := serve(t, func(w http.ResponseWriter, _ *http.Request) {
			if tc.chunked {
				w.(http.Flusher).Flush()
			}
			_, _ = io.WriteString(w, strings.Repeat("x", tc.size))
		})
		res, err := get(client(t, Options{}), url)
		if err != tc.want || (err == nil && len(res.Body) != tc.size) {
			t.Errorf("%+v: got %d bytes, %v", tc, len(res.Body), err)
		}
	}
}

// A body that never ends must be cut off at the limit, not at the deadline.
func TestEndlessBodyStopsAtLimit(t *testing.T) {
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		for r.Context().Err() == nil {
			if _, err := w.Write(make([]byte, 4096)); err != nil {
				return
			}
		}
	})
	start := time.Now()
	_, err := get(client(t, Options{Timeout: 30 * time.Second}), url)
	wantErr(t, err, TooLarge)
	if d := time.Since(start); d > 15*time.Second {
		t.Errorf("took %v", d)
	}
}

// Every byte arrives promptly, so only an overall deadline can end these.
func TestDeadlineCoversDripping(t *testing.T) {
	drip := func(first string) string {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		go func() {
			for {
				conn, err := l.Accept()
				if err != nil {
					return
				}
				go func() {
					defer func() { _ = conn.Close() }()
					_, err := io.WriteString(conn, first)
					for err == nil {
						time.Sleep(10 * time.Millisecond)
						_, err = io.WriteString(conn, "x")
					}
				}()
			}
		}()
		return "http://" + l.Addr().String()
	}
	for name, first := range map[string]string{
		"header": "HTTP/1.1 200 OK\r\nX-Slow: ",
		"body":   "HTTP/1.1 200 OK\r\nContent-Length: 900\r\n\r\n",
	} {
		start := time.Now()
		_, err := get(client(t, Options{Timeout: 200 * time.Millisecond}), drip(first))
		if err != error(Timeout) {
			t.Errorf("%s: got %v", name, err)
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%s: took %v", name, d)
		}
	}
}

func TestCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	url := serve(t, func(_ http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	})
	_, err := client(t, Options{}).Do(ctx, "GET", url, nil, nil)
	wantErr(t, err, Canceled)
}

func TestMalformedAnswers(t *testing.T) {
	for name, answer := range map[string]string{
		"not HTTP":     sentinel + "\r\n\r\n",
		"bad status":   "HTTP/1.1 " + sentinel + "\r\n\r\n",
		"cut short":    "HTTP/1.1 200 OK\r\nContent-Length: 50\r\n\r\n" + sentinel,
		"bad chunk":    "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n" + sentinel,
		"huge header":  "HTTP/1.1 200 OK\r\nX: " + strings.Repeat("x", 2*maxHeader) + "\r\n\r\n",
		"wrong length": "HTTP/1.1 200 OK\r\nContent-Length: -5\r\n\r\n",
		"switching":    "HTTP/1.1 101 Switching Protocols\r\n\r\n",
		"compressed":   "HTTP/1.1 200 OK\r\nContent-Encoding: br\r\nContent-Length: 1\r\n\r\nx",
	} {
		url, _ := raw(t, answer)
		if _, err := get(client(t, Options{}), url); err != error(BadResponse) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	url, _ := raw(t, "")
	_, err := get(client(t, Options{}), url)
	wantErr(t, err, Unavailable)
}

func TestCompressedBodyIsNotExpanded(t *testing.T) {
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept-Encoding") != "" {
			t.Error("asked for compression")
		}
		w.Header().Set("Content-Encoding", "gzip")
		z := gzip.NewWriter(w)
		_, _ = z.Write(make([]byte, 100))
		_ = z.Close()
	})
	_, err := get(client(t, Options{}), url)
	wantErr(t, err, BadResponse)
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	var reached atomic.Bool
	target := serve(t, func(http.ResponseWriter, *http.Request) { reached.Store(true) })
	for _, code := range []int{300, 301, 302, 303, 304, 307, 308} {
		url := serve(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", target)
			w.WriteHeader(code)
		})
		if _, err := get(client(t, Options{}), url); err != error(Redirected) {
			t.Errorf("%d: got %v", code, err)
		}
	}
	if reached.Load() {
		t.Error("followed a redirect")
	}
}

// net/http reads proxy variables once per process and never uses a proxy for
// loopback, so this checks the setting itself.
func TestTransportSettings(t *testing.T) {
	if client(t, Options{}).transport.Proxy != nil {
		t.Error("a proxy could be used")
	}
}

func TestTLSIsVerified(t *testing.T) {
	var requests atomic.Int32
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	s.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, 0)
	s.StartTLS()
	defer s.Close()

	c := client(t, Options{})
	_, err := get(c, s.URL)
	wantErr(t, err, NotConnected)
	if requests.Load() != 0 {
		t.Error("sent a request to an untrusted server")
	}

	// The same server works once trusted, so the failure above was the check.
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())
	c = client(t, Options{})
	c.tls.RootCAs = roots
	if _, err := get(c, s.URL); err != nil {
		t.Error(err)
	}
}

func TestOldTLSIsRefused(t *testing.T) {
	for version, want := range map[uint16]error{tls.VersionTLS11: NotConnected, tls.VersionTLS12: nil} {
		s := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		s.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, 0)
		s.TLS = &tls.Config{MinVersion: tls.VersionTLS10, MaxVersion: version}
		s.StartTLS()
		c := client(t, Options{})
		c.tls.RootCAs = x509.NewCertPool()
		c.tls.RootCAs.AddCert(s.Certificate())
		if _, err := get(c, s.URL); err != want {
			t.Errorf("%s: got %v, want %v", tls.VersionName(version), err, want)
		}
		s.Close()
	}
	// Go's own default could be lowered by an environment variable.
	if v := client(t, Options{}).tls.MinVersion; v != tls.VersionTLS12 {
		t.Errorf("minimum is %s", tls.VersionName(v))
	}
}

// With connection reuse, net/http would send the second request twice.
func TestOneAttempt(t *testing.T) {
	var requests atomic.Int32
	url := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) > 1 {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		}
	})
	c := client(t, Options{})
	if _, err := get(c, url); err != nil {
		t.Fatal(err)
	}
	_, err := get(c, url)
	wantErr(t, err, Unavailable)
	if n := requests.Load(); n != 2 {
		t.Errorf("2 calls sent %d requests", n)
	}
}

// An error status is still reported when its body can't be read.
func TestErrorStatusSurvivesBadBody(t *testing.T) {
	for _, answer := range []string{
		"Content-Length: 5000\r\n\r\n" + strings.Repeat("x", 5000),
		"Content-Length: 50\r\n\r\nshort",
	} {
		url, _ := raw(t, "HTTP/1.1 429 Slow Down\r\nRetry-After: 7\r\n"+answer)
		res, err := get(client(t, Options{}), url)
		if err != nil || res.Status != 429 || res.RetryAfter != 7*time.Second || res.Body != nil {
			t.Errorf("got %v after %v, %v", res, res.RetryAfter, err)
		}
	}
}

func TestInvalidRequests(t *testing.T) {
	for _, url := range []string{
		"", "/x", "ftp://127.0.0.1/", "file:///etc/passwd", "http://", "http://:80/",
		"http://user:" + sentinel + "@127.0.0.1/", "http://127.0.0.1/%zz" + sentinel,
	} {
		if _, err := get(client(t, Options{}), url); err != error(InvalidRequest) {
			t.Errorf("%q: got %v", url, err)
		}
	}
}

func TestDialCheck(t *testing.T) {
	for _, tc := range []struct {
		address            string
		anywhere, onlyHere bool
	}{
		{"127.0.0.1:80", true, true},
		{"[::1]:80", true, true},
		{"[::ffff:10.0.0.1]:80", true, true},
		{"8.8.8.8:80", true, false},
		{"169.254.169.254:80", false, false},
		{"[fd00:ec2::254]:80", false, false},
		{"[fe80::1%eth0]:80", false, false},
		{"0.0.0.0:80", false, false},
		{"[::]:80", false, false},
		{"localhost:80", false, false}, // not an address: something is wrong
		{"", false, false},
	} {
		if err := checkDial(false)(nil, "tcp", tc.address, nil); (err == nil) != tc.anywhere {
			t.Errorf("%q anywhere: %v", tc.address, err)
		}
		if err := checkDial(true)(nil, "tcp", tc.address, nil); (err == nil) != tc.onlyHere {
			t.Errorf("%q local only: %v", tc.address, err)
		}
	}
	// The check is really in the path, before any packet is sent.
	_, err := get(client(t, Options{LocalOnly: true}), "http://8.8.8.8/")
	wantErr(t, err, Blocked)
	_, err = get(client(t, Options{}), "http://169.254.169.254/")
	wantErr(t, err, Blocked)
}

// A name is judged by what it resolves to at the moment of the call.
func TestNameLeadingElsewhereIsBlocked(t *testing.T) {
	url := serve(t, func(http.ResponseWriter, *http.Request) {})
	port := url[strings.LastIndexByte(url, ':'):]
	for _, tc := range []struct {
		answer    string
		localOnly bool
		want      error
	}{
		{"127.0.0.1", true, nil},
		{"127.0.0.1", false, nil},
		{"8.8.8.8", true, Blocked},
		{"169.254.169.254", true, Blocked},
		{"169.254.169.254", false, Blocked},
		{"0.0.0.0", true, Blocked}, // would reach this machine
		{"0.0.0.0", false, Blocked},
	} {
		c := client(t, Options{LocalOnly: tc.localOnly})
		c.dialer.Resolver = resolver(t, netip.MustParseAddr(tc.answer))
		if _, err := get(c, "http://name.test"+port); err != tc.want {
			t.Errorf("%+v: got %v", tc, err)
		}
	}
}

func TestUnknownHost(t *testing.T) {
	c := client(t, Options{})
	c.dialer.Resolver = resolver(t, netip.Addr{}) // an answer without an address
	for _, scheme := range []string{"http", "https"} {
		if _, err := get(c, scheme+"://name.test"); err != error(UnknownHost) {
			t.Errorf("%s: got %v", scheme, err)
		}
	}
}

// resolver answers every IPv4 question with ip, if valid, and every other with nothing.
func resolver(t *testing.T, ip netip.Addr) *net.Resolver {
	t.Helper()
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			end := 12 // after the header, the name: labels up to a zero byte
			for end < n && buf[end] != 0 {
				end += int(buf[end]) + 1
			}
			end += 5 // the zero byte, type and class
			if end > n {
				continue
			}
			isA := ip.IsValid() && binary.BigEndian.Uint16(buf[end-4:]) == 1
			out := append([]byte{}, buf[:end]...)
			out[2], out[3] = 0x81, 0x80 // an answer, without error
			clear(out[6:12])
			if isA {
				out[7] = 1
				out = append(out, 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 0, 0, 4)
				out = append(out, ip.AsSlice()...)
			}
			_, _ = conn.WriteTo(out, from)
		}
	}()
	return newResolver(func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "udp", conn.LocalAddr().String())
	})
}

func TestErrorsAndResponsesPrintNoText(t *testing.T) {
	for i := range 256 {
		if s := Error(i).Error(); strings.Trim(s, "abcdefghijklmnopqrstuvwxyz_: ") != "" {
			t.Errorf("Error(%d) = %q", i, s)
		}
	}
	if !errors.Is(fmt.Errorf("x: %w", Timeout), Timeout) {
		t.Error("errors.Is doesn't match")
	}
	res := Response{Status: 200, Body: []byte(sentinel)}
	var log strings.Builder
	slog.New(slog.NewJSONHandler(&log, nil)).Info("x", "res", res, "ptr", &res)
	for _, s := range []string{fmt.Sprintf("%v %+v %#v %s %x", res, &res, res, res, res), log.String()} {
		if strings.Contains(s, sentinel) || strings.Contains(s, fmt.Sprintf("%x", sentinel)) || !strings.Contains(s, "21 bytes") {
			t.Errorf("printed %s", s)
		}
	}
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	date := func(d time.Duration) string { return now.Add(d).Format(http.TimeFormat) }
	for v, want := range map[string]time.Duration{
		"":                              0,
		"0":                             0,
		"30":                            30 * time.Second,
		" 30 ":                          30 * time.Second,
		"3600":                          time.Hour,
		"3601":                          time.Hour,
		"9223372036854775807":           time.Hour,
		"18446744073709551616":          time.Hour,
		strings.Repeat("9", 400):        time.Hour,
		"-5":                            0,
		"+5":                            0,
		"1.5":                           0,
		"1e9":                           0,
		"soon":                          0,
		date(time.Minute):               time.Minute,
		date(-time.Minute):              0,
		date(48 * time.Hour):            time.Hour,
		"Fri, 31 Dec 9999 23:59:59 GMT": time.Hour,
		"Mon, 01 Jan 0001 00:00:00 GMT": 0,
	} {
		if got := retryAfter(v, now); got != want {
			t.Errorf("%q: got %v, want %v", v, got, want)
		}
	}
}
