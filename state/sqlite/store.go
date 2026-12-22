package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"os"

	"github.com/njdaniel/conch-agents/core"
)

// atStep is called between steps that a crash could separate. Tests replace it
// to kill the process there.
var atStep = func(string) {}

func (s *Store) Cursor(sc core.Scope) (int64, bool, error) {
	if err := s.checkChannel(sc, 0); err != nil {
		return 0, false, err
	}
	var id sql.NullInt64
	err := s.db.QueryRow(`SELECT cursor FROM conch_agents_channels WHERE id = ?`, sc.ChannelID).Scan(&id)
	if err != nil {
		return 0, false, s.reduce(err)
	}
	if id.Int64 < 0 {
		return 0, false, core.StateCorrupt
	}
	return id.Int64, id.Valid, nil
}

func (s *Store) SetCursor(sc core.Scope, id int64) error {
	if err := s.checkChannel(sc, id); err != nil {
		return err
	}
	return s.write(func(tx *sql.Tx) error {
		return one(tx.Exec(`UPDATE conch_agents_channels SET cursor = max(ifnull(cursor, 0), ?) WHERE id = ?`,
			id, sc.ChannelID))
	})
}

// ResetCursor refuses an id ahead of the cursor: that would skip messages.
func (s *Store) ResetCursor(sc core.Scope, id int64) error {
	if err := s.checkChannel(sc, id); err != nil {
		return err
	}
	return s.write(func(tx *sql.Tx) error {
		if err := one(tx.Exec(`UPDATE conch_agents_channels SET cursor = ?1
			WHERE id = ?2 AND ifnull(cursor, ?1) >= ?1`, id, sc.ChannelID)); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM conch_agents_claims WHERE channel_id = ? AND event_id > ?`,
			sc.ChannelID, id); err != nil {
			return err
		}
		if s.onReset != nil && s.onReset(tx, sc, id) != nil {
			return core.StateUnavailable
		}
		return nil
	})
}

func (s *Store) Claim(sc core.Scope, id, threadRootID int64) (bool, error) {
	if err := s.check(sc); err != nil {
		return false, err
	}
	if id <= 0 || threadRootID < 0 || threadRootID >= id {
		return false, core.StateMismatch
	}
	if threadRootID == 0 {
		threadRootID = id
	}
	fresh := false
	err := s.write(func(tx *sql.Tx) error {
		if err := s.checkFile(); err != nil {
			return err
		}
		r, err := tx.Exec(`INSERT INTO conch_agents_claims (channel_id, audience, event_id, thread_id)
			VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`, sc.ChannelID, string(sc.Audience), id, threadRootID)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		fresh = n == 1
		return err
	})
	return fresh && err == nil, err
}

// Finish may be repeated with the same result, but the first result stands.
func (s *Store) Finish(sc core.Scope, id int64, o core.Outcome, replyID int64) error {
	if err := s.check(sc); err != nil {
		return err
	}
	if _, err := core.ParseOutcome(o.String()); err != nil ||
		replyID < 0 || (o == core.OutcomeReplied) != (replyID > 0) {
		return core.StateMismatch
	}
	return s.write(func(tx *sql.Tx) error {
		return one(tx.Exec(`UPDATE conch_agents_claims SET outcome = ?1, reply_id = ?2
			WHERE channel_id = ?3 AND audience = ?4 AND event_id = ?5
			AND (outcome IS NULL OR (outcome = ?1 AND reply_id = ?2))`,
			o.String(), replyID, sc.ChannelID, string(sc.Audience), id))
	})
}

func (s *Store) RepliedInThread(sc core.Scope, threadRootID int64) (bool, error) {
	if err := s.check(sc); err != nil {
		return false, err
	}
	if threadRootID <= 0 {
		return false, core.StateMismatch
	}
	var replied bool
	err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM conch_agents_claims
		WHERE channel_id = ? AND audience = ? AND thread_id = ? AND outcome = 'replied')`,
		sc.ChannelID, string(sc.Audience), threadRootID).Scan(&replied)
	return replied, s.reduce(err)
}

// check accepts a well-formed Scope in one of this agent's channels. The
// channel and audience are then the only parts of its Key left to store.
func (s *Store) check(sc core.Scope) error {
	if _, err := sc.Key(); err != nil ||
		sc.Instance != s.instance || sc.Community != s.community || !s.channels[sc.ChannelID] {
		return core.StateMismatch
	}
	return nil
}

// checkChannel is check for the cursor methods, which cover a whole channel.
func (s *Store) checkChannel(sc core.Scope, id int64) error {
	if sc.Audience != core.ChannelAudience || id < 0 {
		return core.StateMismatch
	}
	return s.check(sc)
}

// checkFile notices that the file was deleted or replaced while it was open.
// A second process could then be using the new one.
func (s *Store) checkFile() error {
	if s.path == "" {
		return nil
	}
	now, err := os.Stat(s.path)
	if err != nil || !os.SameFile(now, s.file) {
		return core.StateMismatch
	}
	return nil
}

// one requires that a statement changed exactly one row.
func one(r sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return core.StateMismatch
	}
	return nil
}

// write runs f in one transaction. After an error the change may still have
// been stored, but only if the commit itself failed.
func (s *Store) write(f func(*sql.Tx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return s.reduce(err)
	}
	defer func() { _ = tx.Rollback() }() // does nothing after a commit
	if err := durable(tx); err != nil {
		return s.reduce(err)
	}
	atStep("begun")
	if err := f(tx); err != nil {
		return s.reduce(err)
	}
	atStep("written")
	if err := tx.Commit(); err != nil {
		return s.reduce(err)
	}
	atStep("committed")
	return nil
}

// durable refuses a connection on which a finished commit could be lost. Each
// connection has its own settings, so this is checked every time.
func durable(tx *sql.Tx) error {
	var synchronous int
	var journal string
	if err := tx.QueryRow(`PRAGMA synchronous`).Scan(&synchronous); err != nil {
		return err
	}
	if err := tx.QueryRow(`PRAGMA journal_mode`).Scan(&journal); err != nil {
		return err
	}
	const full, extra = 2, 3
	switch journal {
	case "wal", "truncate", "persist": // a commit ends with a sync of the journal
		if synchronous >= full {
			return nil
		}
	case "delete": // it ends with a deletion, which only extra makes durable
		if synchronous >= extra {
			return nil
		}
	}
	return core.StateUnavailable
}

// withConn runs f on one connection.
func (s *Store) withConn(f func(*sql.Conn) error) error {
	c, err := s.db.Conn(context.Background())
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	return f(c)
}

// reduce turns any error into a core.StateError, dropping its text.
func (s *Store) reduce(err error) error {
	if err == nil {
		return nil
	}
	var known core.StateError
	if errors.As(err, &known) {
		return known
	}
	var coded interface{ Code() int } // the driver's error
	if errors.As(err, &coded) {
		switch coded.Code() & 0xff {
		case 5, 6: // SQLITE_BUSY, SQLITE_LOCKED
			if s.path != "" {
				return core.StateLocked
			}
			// Another connection of the application is writing.
		case 11, 26: // SQLITE_CORRUPT, SQLITE_NOTADB
			return core.StateCorrupt
		}
	}
	return core.StateUnavailable
}
