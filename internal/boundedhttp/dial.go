package boundedhttp

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"syscall"
	"time"
)

type dialFunc = func(ctx context.Context, network, address string) (net.Conn, error)

// callKey finds a call's own context inside the one that net/http dials with.
type callKey struct{}

// forCall makes a dial end when its call does. net/http dials with a context
// that keeps only the call's values, so that a finished connection could serve
// another call. A server that never completes a handshake would otherwise hold a
// connection open for good.
func forCall(dial dialFunc) dialFunc {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		if call, ok := ctx.Value(callKey{}).(context.Context); ok {
			ctx = call
		}
		c, err := dial(ctx, network, address)
		if err != nil {
			return nil, err
		}
		return newQuietConn(c), nil
	}
}

// checkDial judges the address of every connection just before it is made. A
// check on the name alone could be undone by DNS or the hosts file.
func checkDial(localOnly bool) func(context.Context, string, string, syscall.RawConn) error {
	return func(_ context.Context, _, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil || IsForbidden(ap.Addr()) || (localOnly && !IsLocal(ap.Addr())) {
			return Blocked
		}
		return nil
	}
}

// newResolver uses Go's own resolver, because a lookup in the C library can't be
// cancelled. Go's stops waiting too, but leaves its query open for some seconds,
// so the query's connection is closed as soon as the lookup ends.
func newResolver(dial dialFunc) *net.Resolver {
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		c, err := dial(ctx, network, address)
		if err != nil {
			return nil, err
		}
		context.AfterFunc(ctx, func() { _ = c.Close() })
		return c, nil // not wrapped: the resolver checks its type
	}}
}

// ownLookup returns a copy of d for one call. A resolver merges lookups of the
// same name, and a merged lookup doesn't end when its calls do.
func ownLookup(d *net.Dialer) *net.Dialer {
	own := *d
	own.Resolver = &net.Resolver{PreferGo: d.Resolver.PreferGo, Dial: d.Resolver.Dial}
	return &own
}

// quietConn holds back everything the server sends until we have sent
// something. net/http prints what arrives earlier to the standard logger, and a
// server can put anything in it.
type quietConn struct {
	net.Conn
	mu       sync.Mutex
	wake     *sync.Cond
	open     bool // Write or Close was called
	expired  bool // the read deadline has passed
	deadline *time.Timer
}

func newQuietConn(c net.Conn) *quietConn {
	q := &quietConn{Conn: c}
	q.wake = sync.NewCond(&q.mu)
	return q
}

func (q *quietConn) Read(b []byte) (int, error) {
	q.mu.Lock()
	for !q.open && !q.expired {
		q.wake.Wait()
	}
	q.mu.Unlock()
	return q.Conn.Read(b)
}

func (q *quietConn) Write(b []byte) (int, error) {
	q.release()
	return q.Conn.Write(b)
}

// Close closes first, so that a waiting Read finds a closed connection.
func (q *quietConn) Close() error {
	err := q.Conn.Close()
	q.release()
	return err
}

func (q *quietConn) release() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.open = true
	if q.deadline != nil {
		q.deadline.Stop()
	}
	q.wake.Broadcast()
}

func (q *quietConn) SetDeadline(t time.Time) error {
	err := q.Conn.SetDeadline(t)
	q.expireAt(t)
	return err
}

func (q *quietConn) SetReadDeadline(t time.Time) error {
	err := q.Conn.SetReadDeadline(t)
	q.expireAt(t)
	return err
}

// expireAt lets a waiting Read through at t, to fail with the connection's own
// timeout.
func (q *quietConn) expireAt(t time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.deadline != nil {
		q.deadline.Stop()
	}
	q.expired, q.deadline = false, nil
	if q.open || t.IsZero() {
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(time.Until(t), func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		if q.deadline == timer { // not replaced since
			q.expired = true
			q.wake.Broadcast()
		}
	})
	q.deadline = timer
}
