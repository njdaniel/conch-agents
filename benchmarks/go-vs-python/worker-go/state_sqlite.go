//go:build sqlite

package main

import (
	"database/sql"

	_ "modernc.org/sqlite"
)

type sqlState struct {
	db                 *sql.DB
	claimQ, finQ, curQ *sql.Stmt
}

func openState(dir string) (state, map[int]int64, error) {
	db, err := sql.Open("sqlite", "file:"+dir+"/state.db?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS claims (agent INTEGER, key TEXT, outcome TEXT, PRIMARY KEY (agent, key)) WITHOUT ROWID;
		CREATE TABLE IF NOT EXISTS cursors (agent INTEGER PRIMARY KEY, id INTEGER NOT NULL)`); err != nil {
		return nil, nil, err
	}
	cursors := map[int]int64{}
	rows, err := db.Query("SELECT agent, id FROM cursors")
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var a int
		var id int64
		if err := rows.Scan(&a, &id); err != nil {
			return nil, nil, err
		}
		cursors[a] = id
	}
	if err := rows.Close(); err != nil {
		return nil, nil, err
	}
	s := &sqlState{db: db}
	for _, q := range []struct {
		st  **sql.Stmt
		sql string
	}{{&s.claimQ, "INSERT OR IGNORE INTO claims (agent, key) VALUES (?, ?)"}, {&s.finQ, "UPDATE claims SET outcome = ? WHERE agent = ? AND key = ?"},
		{&s.curQ, "INSERT INTO cursors VALUES (?, ?) ON CONFLICT(agent) DO UPDATE SET id = excluded.id"}} {
		if *q.st, err = db.Prepare(q.sql); err != nil {
			return nil, nil, err
		}
	}
	return s, cursors, nil
}

func (s *sqlState) claim(agent int, key string) (bool, error) {
	r, err := s.claimQ.Exec(agent, key)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n == 1, err
}

func (s *sqlState) finish(agent int, key, outcome string) error {
	_, err := s.finQ.Exec(outcome, agent, key)
	return err
}

func (s *sqlState) setCursor(agent int, id int64) error {
	_, err := s.curQ.Exec(agent, id)
	return err
}

func (s *sqlState) close() { _ = s.db.Close() }
