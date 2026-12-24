package boundedhttp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// within waits for something that happens in the background.
func within(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Errorf("%s: not after 3 seconds", what)
			return
		}
	}
}

// goroutinesIn counts the goroutines with a function whose name has part in it.
func goroutinesIn(part string) int {
	buf := make([]byte, 1<<20)
	n := 0
	for g := range strings.SplitSeq(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
		if strings.Contains(g, part) {
			n++
		}
	}
	return n
}

// silent accepts connections, reads, and never answers.
func silent(t *testing.T) (address string, opened, closed *atomic.Int32) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	opened, closed = new(atomic.Int32), new(atomic.Int32)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			opened.Add(1)
			go func() {
				_, _ = io.Copy(io.Discard, conn)
				closed.Add(1)
				_ = conn.Close()
			}()
		}
	}()
	return l.Addr().String(), opened, closed
}

// Do returning isn't enough: the handshake behind it must stop too.
func TestStalledHandshakeEndsWithTheCall(t *testing.T) {
	address, opened, closed := silent(t)
	c := client(t, Options{Timeout: 50 * time.Millisecond})
	for range 10 {
		_, err := get(c, "https://"+address)
		wantErr(t, err, NotConnected)
	}

	// Cancelling must work as well as the deadline.
	c = client(t, Options{Timeout: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		within(t, "last connection", func() bool { return opened.Load() == 11 })
		cancel()
	}()
	_, err := c.Do(ctx, "GET", "https://"+address, nil, nil)
	wantErr(t, err, Canceled)

	within(t, "all connections closed", func() bool { return opened.Load() == 11 && closed.Load() == 11 })
	within(t, "no handshake left", func() bool { return goroutinesIn("crypto/tls.(*Dialer)") == 0 })
}

func TestHungLookupEndsWithTheCall(t *testing.T) {
	hole, err := net.ListenPacket("udp", "127.0.0.1:0") // never answers
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hole.Close() }()
	c := client(t, Options{Timeout: 50 * time.Millisecond})
	c.dialer.Resolver = newResolver(func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "udp", hole.LocalAddr().String())
	})
	for range 5 {
		_, err := get(c, "http://name.test")
		wantErr(t, err, NotConnected)
	}
	// Calls that overlap must not share a lookup, which would outlive them all.
	var calls sync.WaitGroup
	for i := range 20 {
		calls.Go(func() {
			time.Sleep(time.Duration(i) * 5 * time.Millisecond)
			_, err := get(c, []string{"http://name.test", "https://name.test"}[i%2])
			wantErr(t, err, NotConnected)
		})
	}
	calls.Wait()
	within(t, "no lookup left", func() bool { return goroutinesIn("net.(*Resolver)") == 0 })
}

func TestDefaultResolverCanBeCancelled(t *testing.T) {
	if r := client(t, Options{}).dialer.Resolver; r == nil || !r.PreferGo || r.Dial == nil {
		t.Error("lookups could outlive their call")
	}
}

// net/http logs whatever arrives before it expects an answer.
func TestEarlyServerTextIsNotLogged(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged) // safe for concurrent use: the logger locks it
	defer log.SetOutput(os.Stderr)

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = io.WriteString(conn, sentinel+"\r\n\r\n")
			go func() {
				_, _ = http.ReadRequest(bufio.NewReader(conn))
				_ = conn.Close()
			}()
		}
	}()

	// The race is rare, so make it certain: pause once net/http is reading the
	// connection but hasn't yet sent the request.
	ctx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { time.Sleep(20 * time.Millisecond) },
	})
	c := client(t, Options{})
	for range 10 {
		if _, err := c.Do(ctx, "GET", "http://"+l.Addr().String(), nil, nil); err != error(BadResponse) {
			t.Errorf("got %v", err)
		}
	}
	log.SetOutput(io.Discard) // waits for a write in progress
	if logged.Len() > 0 {
		t.Errorf("logged %.200q", logged.String())
	}
}

func pipe(t *testing.T) (q *quietConn, server net.Conn) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if server, err = l.Accept(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(); _ = server.Close() })
	return newQuietConn(c), server
}

func TestQuietConn(t *testing.T) {
	type result struct {
		n   int
		err error
	}
	for name, tc := range map[string]struct {
		act  func(*quietConn) error
		want error // nil: the server's byte is read
	}{
		"write":         {func(q *quietConn) error { _, err := q.Write([]byte("x")); return err }, nil},
		"close":         {func(q *quietConn) error { return q.Close() }, net.ErrClosed},
		"deadline":      {func(q *quietConn) error { return q.SetDeadline(time.Now().Add(20 * time.Millisecond)) }, os.ErrDeadlineExceeded},
		"read deadline": {func(q *quietConn) error { return q.SetReadDeadline(time.Now().Add(20 * time.Millisecond)) }, os.ErrDeadlineExceeded},
		"past deadline": {func(q *quietConn) error { return q.SetDeadline(time.Unix(1, 0)) }, os.ErrDeadlineExceeded},
	} {
		t.Run(name, func(t *testing.T) {
			q, server := pipe(t)
			if _, err := server.Write([]byte("y")); err != nil {
				t.Fatal(err)
			}
			done := make(chan result, 1)
			go func() { n, err := q.Read(make([]byte, 1)); done <- result{n, err} }()

			// A deadline that is taken back, or is only for writing, releases nothing.
			_ = q.SetDeadline(time.Now().Add(10 * time.Millisecond))
			_ = q.SetDeadline(time.Time{})
			_ = q.SetWriteDeadline(time.Now().Add(time.Hour))
			select {
			case r := <-done:
				t.Fatalf("read %+v too early", r)
			case <-time.After(50 * time.Millisecond):
			}

			if err := tc.act(q); err != nil {
				t.Fatal(err)
			}
			select {
			case r := <-done:
				if !errors.Is(r.err, tc.want) {
					t.Errorf("got %+v, want %v", r, tc.want)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("Read is still waiting")
			}
		})
	}
	within(t, "no reader left", func() bool { return goroutinesIn("quietConn") == 0 })
}
