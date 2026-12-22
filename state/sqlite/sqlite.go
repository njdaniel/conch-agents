// Package sqlite is a core.State in a SQLite file. It holds ids, outcomes and
// the names of the agent's channels, and never message text.
//
// Open uses a file of its own and keeps every other process out of it. New
// uses a database that the application already has, and then the application
// must keep other processes out.
//
// A claim is on disk before Claim returns. Restoring an old copy of the file
// forgets the claims made since, so wait longer than the trigger age limit
// before restarting on one.
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/njdaniel/conch-agents/core"

	_ "modernc.org/sqlite" // the "sqlite" driver
)

// Config says whom the state belongs to. A file made for another server,
// community or agent is refused with core.StateMismatch.
type Config struct {
	Instance  string // as core.NormalizeOrigin returns it
	Community string
	AgentID   int64

	// Channels are the ids of the agent's channels by name, as Conch gives
	// them now. Other channels are refused later. If a name has moved to
	// another id, the channel was recreated and the file is refused. A known
	// id with a new name was renamed and keeps its state.
	Channels map[string]int64

	// Components are the application's own tables. List every one the
	// database has, each time: an unlisted one is refused with
	// core.StateNewerSchema, as if newer code had made it.
	Components []Component

	// OnReset, if set, runs inside ResetCursor's transaction, so that the
	// application can forget what it derived from messages past id. An error
	// undoes the whole reset and is reported only as core.StateUnavailable.
	// It must use tx alone and not end it: calling the Store would deadlock.
	OnReset func(tx *sql.Tx, channel core.Scope, id int64) error
}

func (c Config) validate() error {
	s := core.Scope{Instance: c.Instance, Community: c.Community, ChannelID: 1, Audience: core.ChannelAudience}
	if err := s.Validate(); err != nil {
		return err
	}
	if c.AgentID <= 0 {
		return errors.New("sqlite: the agent's id is missing")
	}
	seen := map[int64]bool{}
	for name, id := range c.Channels {
		if name == "" || id <= 0 || seen[id] {
			return errors.New("sqlite: each channel needs one name and one id")
		}
		seen[id] = true
	}
	return nil
}

// Store is a core.State. Its methods may be called concurrently.
//
// Input that could belong to no state at all, such as an event id of zero, is
// refused with core.StateMismatch.
type Store struct {
	db        *sql.DB
	mu        sync.Mutex // one write at a time, so that they don't fail as busy
	instance  string
	community string
	channels  map[int64]bool
	onReset   func(*sql.Tx, core.Scope, int64) error

	// Only for a file that Open opened.
	path string
	file os.FileInfo
}

var _ core.State = (*Store)(nil)

// Open opens or creates a file that only this Store may use. While it is open,
// another process, or another Open in this one, gets core.StateLocked. The
// operating system drops the lock if the process dies.
//
// The lock is SQLite's own, held on the file for as long as it is open. It
// needs a local disk: network file systems often don't lock properly. Nothing
// else in this process may open the file, not even to copy it, because on Unix
// closing any handle to a file drops the process's locks on it.
//
// On Unix the file is made readable only by its owner. On Windows it gets the
// directory's permissions, so use a private directory.
func Open(path string, cfg Config) (*Store, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	components, err := cfg.components()
	if err != nil {
		return nil, err
	}
	if path == "" {
		return nil, core.StateUnavailable // SQLite would use a temporary file
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return nil, core.StateUnavailable
	}
	info, err := private(path)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		return nil, core.StateUnavailable
	}
	// The lock belongs to the connection, so there is one and it stays open.
	db.SetMaxOpenConns(1)

	s := newStore(db, cfg)
	s.path, s.file = path, info
	if err := s.lock(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := s.setUp(cfg, components); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// New puts the state in the application's own SQLite database. The application
// opens and closes it, limits who can read it, and must stop a second process
// from using it: without that lock, two processes could both run one agent.
//
// Each connection needs PRAGMA synchronous to be FULL or EXTRA, and a journal
// on disk. Otherwise a power cut could undo a claim, so writes are refused with
// core.StateUnavailable. On macOS, also set PRAGMA fullfsync.
func New(db *sql.DB, cfg Config) (*Store, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	components, err := cfg.components()
	if err != nil {
		return nil, err
	}
	s := newStore(db, cfg)
	if err := s.setUp(cfg, components); err != nil {
		return nil, err
	}
	return s, nil
}

func newStore(db *sql.DB, cfg Config) *Store {
	s := &Store{db: db, instance: cfg.Instance, community: cfg.Community, channels: map[int64]bool{}, onReset: cfg.OnReset}
	for _, id := range cfg.Channels {
		s.channels[id] = true
	}
	return s
}

// DB is the database, for the application's own tables. With Open it has a
// single connection: finish each query or transaction before calling the
// Store, or both wait forever. Don't close it.
func (s *Store) DB() *sql.DB { return s.db }

// Close releases a file opened with Open. After New it does nothing, because
// the database belongs to the application.
func (s *Store) Close() error {
	if s.path == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reduce(s.db.Close())
}

// private makes sure that the file exists and only its owner can read it. It
// never opens an existing file, because closing it would drop the lock of
// another Store in this process.
func private(path string) (os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err == nil {
		err = f.Close()
	} else if errors.Is(err, os.ErrExist) {
		err = nil
	}
	if err != nil {
		return nil, core.StateUnavailable
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, core.StateUnavailable
	}
	if info.Mode().Perm()&0o077 != 0 && os.Chmod(path, 0o600) != nil {
		return nil, core.StateUnavailable
	}
	return info, nil
}

// dsn applies the settings to every connection. The journal is truncated and
// not a write-ahead log, so that a copy of the closed file is complete.
func dsn(path string) string {
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path // C:/state.db
	}
	q := url.Values{"_pragma": {
		"busy_timeout(0)",
		"locking_mode(EXCLUSIVE)",
		"journal_mode(TRUNCATE)",
		"synchronous(EXTRA)",
		"fullfsync(1)", // macOS
	}}
	return (&url.URL{Scheme: "file", Path: path, RawQuery: q.Encode()}).String()
}

// lock takes the file's exclusive lock, which locking_mode then keeps, and
// refuses a damaged file, which could have lost claims.
func (s *Store) lock() error {
	ctx := context.Background()
	return s.reduce(s.withConn(func(c *sql.Conn) error {
		if _, err := c.ExecContext(ctx, `BEGIN EXCLUSIVE`); err != nil {
			return err
		}
		if _, err := c.ExecContext(ctx, `COMMIT`); err != nil {
			return err
		}
		var mode, check string
		if err := c.QueryRowContext(ctx, `PRAGMA locking_mode`).Scan(&mode); err != nil {
			return err
		}
		if mode != "exclusive" {
			return core.StateUnavailable
		}
		if err := c.QueryRowContext(ctx, `PRAGMA quick_check(1)`).Scan(&check); err != nil {
			return err
		}
		if check != "ok" {
			return core.StateCorrupt
		}
		return nil
	}))
}
