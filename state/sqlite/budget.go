package sqlite

import (
	"database/sql"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/state"
)

// budget is always part of the file, used or not, so that one agent's code can
// always open what another version of it wrote.
var budget = Component{Name: reserved + ".budget", Steps: []func(*sql.Tx) error{
	func(tx *sql.Tx) error {
		return execAll(tx, `CREATE TABLE conch_agents_budget (
			day    INTEGER PRIMARY KEY, -- as core.Day numbers them
			tokens INTEGER NOT NULL CHECK (tokens >= 0)
		) STRICT`)
	},
}}

var _ state.Budget = (*Store)(nil)

// Reserve is state.Budget's. The charge is on disk before it returns.
func (s *Store) Reserve(day, tokens, limit int64) (bool, error) {
	if tokens <= 0 || limit < 0 {
		return false, core.StateMismatch
	}
	if tokens > limit {
		return false, nil
	}
	ok := false
	err := s.write(func(tx *sql.Tx) error {
		if err := s.checkFile(); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO conch_agents_budget VALUES (?, 0) ON CONFLICT DO NOTHING`, day); err != nil {
			return err
		}
		r, err := tx.Exec(`UPDATE conch_agents_budget SET tokens = tokens + ?1 WHERE day = ?2 AND tokens <= ?3 - ?1`,
			tokens, day, limit)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		ok = n == 1
		return err
	})
	return ok && err == nil, err
}

// Settle is state.Budget's.
func (s *Store) Settle(day, reserved, used int64) error {
	if reserved <= 0 || used < 0 {
		return core.StateMismatch
	}
	return s.write(func(tx *sql.Tx) error {
		return one(tx.Exec(`UPDATE conch_agents_budget SET tokens = tokens - ?1 + ?2 WHERE day = ?3 AND tokens >= ?1`,
			reserved, used, day))
	})
}
