package sqlite

import (
	"context"
	"database/sql/driver"
	"sync/atomic"

	"github.com/njdaniel/conch-agents/core"
)

// oneConn gives database/sql a single connection, ever. The file's lock belongs
// to it. If database/sql closed it and opened another, a second process could
// have taken the file in between without anyone noticing. Instead, everything
// fails from then on.
type oneConn struct {
	driver.Connector
	used atomic.Bool
}

func (o *oneConn) Connect(ctx context.Context) (driver.Conn, error) {
	if o.used.Swap(true) {
		return nil, core.StateUnavailable
	}
	c, err := o.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	all, ok := c.(sqliteConn)
	if !ok {
		_ = c.Close()
		return nil, core.StateUnavailable
	}
	return keptConn{all}, nil
}

// sqliteConn is what the driver's connections implement and database/sql uses.
type sqliteConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.Pinger
}

// keptConn stays in use after a cancelled query. The driver would have it
// closed, because SQLite's interrupted flag is still set. SQLite clears that
// flag itself when the next statement starts.
type keptConn struct{ sqliteConn }

func (keptConn) ResetSession(context.Context) error { return nil }
func (keptConn) IsValid() bool                      { return true }
