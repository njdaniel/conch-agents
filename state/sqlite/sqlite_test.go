package sqlite

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/state/statetest"
)

var general = core.Scope{
	Instance: "https://conch.example", Community: core.DefaultCommunity,
	ChannelID: 1, Audience: core.ChannelAudience,
}

func testConfig() Config {
	return Config{
		Instance: general.Instance, Community: general.Community, AgentID: 7,
		Channels: map[string]int64{"general": 1, "ops": 2},
	}
}

func mustOpen(t *testing.T, path string, cfg Config) *Store {
	t.Helper()
	s, err := Open(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func mustClose(t *testing.T, s *Store) {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func wantOpenError(t *testing.T, path string, cfg Config, want error) {
	t.Helper()
	s, err := Open(path, cfg)
	if err == nil {
		_ = s.Close()
	}
	if err != want {
		t.Fatalf("Open = %v, want %v", err, want)
	}
}

func claim(t *testing.T, s *Store, id int64, want bool) {
	t.Helper()
	if fresh, err := s.Claim(general, id, 0); err != nil || fresh != want {
		t.Fatalf("Claim(%d) = %v, %v; want %v", id, fresh, err, want)
	}
}

func execSQL(t *testing.T, db *sql.DB, query string) {
	t.Helper()
	if _, err := db.Exec(query); err != nil {
		t.Fatal(err)
	}
}

// appDB is a database as an application would open it.
func appDB(t *testing.T, path, synchronous string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+
		"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous("+synchronous+")")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func backups(t *testing.T, path string) []string {
	t.Helper()
	found, err := filepath.Glob(path + ".backup*")
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestShared(t *testing.T) {
	config := func(channels []core.Scope) Config {
		c := Config{Instance: channels[0].Instance, Community: channels[0].Community, AgentID: 7, Channels: map[string]int64{}}
		for i, s := range channels {
			c.Channels[string(rune('a'+i))] = s.ChannelID
		}
		return c
	}
	t.Run("own file", func(t *testing.T) {
		statetest.Run(t, func(t *testing.T, channels []core.Scope) core.State {
			return mustOpen(t, filepath.Join(t.TempDir(), "state.db"), config(channels))
		})
	})
	t.Run("application's database", func(t *testing.T) {
		statetest.Run(t, func(t *testing.T, channels []core.Scope) core.State {
			s, err := New(appDB(t, filepath.Join(t.TempDir(), "app.db"), "FULL"), config(channels))
			if err != nil {
				t.Fatal(err)
			}
			return s
		})
	})
}

func TestReopenKeepsEverything(t *testing.T) {
	// The path has characters that mean something in a URI.
	path := filepath.Join(t.TempDir(), "a b%20#1.db")
	s := mustOpen(t, path, testConfig())
	claim(t, s, 5, true)
	if err := errors.Join(s.Finish(general, 5, core.OutcomeReplied, 6), s.SetCursor(general, 5)); err != nil {
		t.Fatal(err)
	}
	mustClose(t, s)
	if _, err := s.Claim(general, 6, 0); err != core.StateUnavailable {
		t.Errorf("Claim after Close = %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Error("the file has another name")
	}

	s = mustOpen(t, path, testConfig())
	claim(t, s, 5, false)
	claim(t, s, 6, true)
	if id, ok, err := s.Cursor(general); id != 5 || !ok || err != nil {
		t.Errorf("Cursor = %d, %v, %v", id, ok, err)
	}
	if replied, err := s.RepliedInThread(general, 5); !replied || err != nil {
		t.Errorf("RepliedInThread = %v, %v", replied, err)
	}
}

func TestOpenRefusesAnotherOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	mustClose(t, mustOpen(t, path, testConfig()))
	tests := map[string]func(*Config){
		"server":            func(c *Config) { c.Instance = "https://other.example" },
		"community":         func(c *Config) { c.Community = "other" },
		"agent":             func(c *Config) { c.AgentID = 8 },
		"recreated channel": func(c *Config) { c.Channels = map[string]int64{"general": 9} },
		"recreated, one of two": func(c *Config) {
			c.Channels = map[string]int64{"general": 9, "ops": 2}
		},
		"names swapped with a stranger": func(c *Config) {
			c.Channels = map[string]int64{"ops": 1}
		},
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			cfg := testConfig()
			change(&cfg)
			// Also with an upgrade due, which must not happen or leave a backup.
			for _, c := range [][]Component{nil, {{Name: "app", Steps: []func(*sql.Tx) error{ddl(`CREATE TABLE app (x)`)}}}} {
				cfg.Components = c
				wantOpenError(t, path, cfg, core.StateMismatch)
			}
			if b := backups(t, path); len(b) > 0 {
				t.Errorf("left %v", b)
			}
			mustClose(t, mustOpen(t, path, testConfig()))
		})
	}
}

func TestRenamedChannelKeepsItsState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	s := mustOpen(t, path, testConfig())
	claim(t, s, 5, true)
	mustClose(t, s)
	cfg := testConfig()
	cfg.Channels = map[string]int64{"chat": 1, "general": 3} // and the old name was taken by a new channel
	s = mustOpen(t, path, cfg)
	claim(t, s, 5, false)
	mustClose(t, s)
	cfg.Channels = map[string]int64{"chat": 3, "general": 1} // swapped
	s = mustOpen(t, path, cfg)
	claim(t, s, 5, false)
}

func TestScopesOfOthersAreRefused(t *testing.T) {
	s := mustOpen(t, filepath.Join(t.TempDir(), "state.db"), testConfig())
	for name, change := range map[string]func(*core.Scope){
		"server":    func(s *core.Scope) { s.Instance = "https://other.example" },
		"community": func(s *core.Scope) { s.Community = "other" },
		"channel":   func(s *core.Scope) { s.ChannelID = 3 },
	} {
		sc := general
		change(&sc)
		if fresh, err := s.Claim(sc, 1, 0); fresh || err != core.StateMismatch {
			t.Errorf("%s: Claim = %v, %v", name, fresh, err)
		}
		if err := s.SetCursor(sc, 1); err != core.StateMismatch {
			t.Errorf("%s: SetCursor = %v", name, err)
		}
	}
}

func TestSecondOpenInOneProcessIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	s := mustOpen(t, path, testConfig())
	wantOpenError(t, path, testConfig(), core.StateLocked)
	claim(t, s, 1, true)
	mustClose(t, s)
	mustOpen(t, path, testConfig())
}

func TestReplacedFileStopsClaims(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("an open file can't be removed")
	}
	path := filepath.Join(t.TempDir(), "state.db")
	s := mustOpen(t, path, testConfig())
	claim(t, s, 1, true)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if fresh, err := s.Claim(general, 2, 0); fresh || err != core.StateMismatch {
		t.Errorf("deleted: %v, %v", fresh, err)
	}
	mustOpen(t, path, testConfig())
	if fresh, err := s.Claim(general, 2, 0); fresh || err != core.StateMismatch {
		t.Errorf("replaced: %v, %v", fresh, err)
	}
}

func TestDamagedAndForeignFiles(t *testing.T) {
	dir := t.TempDir()
	garbage := filepath.Join(dir, "garbage.db")
	if err := os.WriteFile(garbage, bytes.Repeat([]byte("not a database "), 1000), 0o600); err != nil {
		t.Fatal(err)
	}
	wantOpenError(t, garbage, testConfig(), core.StateCorrupt)

	foreign := filepath.Join(dir, "foreign.db")
	db := appDB(t, foreign, "FULL")
	execSQL(t, db, `CREATE TABLE theirs (x)`)
	_ = db.Close()
	wantOpenError(t, foreign, testConfig(), core.StateMismatch)

	for name, damage := range map[string]string{
		"owner":   `DELETE FROM conch_agents_file`,
		"version": `DELETE FROM conch_agents_components`,
	} {
		path := filepath.Join(dir, name+".db")
		s := mustOpen(t, path, testConfig())
		execSQL(t, s.DB(), damage)
		mustClose(t, s)
		wantOpenError(t, path, testConfig(), core.StateCorrupt)
	}

	wantOpenError(t, "", testConfig(), core.StateUnavailable)
	wantOpenError(t, dir, testConfig(), core.StateUnavailable)
	wantOpenError(t, filepath.Join(dir, "missing", "state.db"), testConfig(), core.StateUnavailable)
}

func TestInvalidConfig(t *testing.T) {
	step := []func(*sql.Tx) error{ddl(`CREATE TABLE app (x)`)}
	for name, change := range map[string]func(*Config){
		"no server":          func(c *Config) { c.Instance = "" },
		"no community":       func(c *Config) { c.Community = "" },
		"no agent":           func(c *Config) { c.AgentID = 0 },
		"no channel name":    func(c *Config) { c.Channels = map[string]int64{"": 1} },
		"no channel id":      func(c *Config) { c.Channels = map[string]int64{"general": 0} },
		"channel twice":      func(c *Config) { c.Channels = map[string]int64{"general": 1, "ops": 1} },
		"unnamed component":  func(c *Config) { c.Components = []Component{{Steps: step}} },
		"empty component":    func(c *Config) { c.Components = []Component{{Name: "app"}} },
		"component twice":    func(c *Config) { c.Components = []Component{{"app", step}, {"app", step}} },
		"library's own name": func(c *Config) { c.Components = []Component{{library.Name, step}} },
	} {
		cfg := testConfig()
		change(&cfg)
		path := filepath.Join(t.TempDir(), "state.db")
		if _, err := Open(path, cfg); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if _, err := os.Stat(path); err == nil {
			t.Errorf("%s: a file was made", name)
		}
	}
}

func TestFileIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Unix permissions")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	mustClose(t, mustOpen(t, path, testConfig()))
	if err := os.Chmod(path, 0o644); err != nil { // as a careless copy would be
		t.Fatal(err)
	}
	cfg := testConfig()
	cfg.Components = []Component{{Name: "app", Steps: []func(*sql.Tx) error{ddl(`CREATE TABLE app (x)`)}}}
	s := mustOpen(t, path, cfg)
	claim(t, s, 1, true)
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 3 { // the file, its journal and a backup
		t.Errorf("only %d files", len(files))
	}
	for _, f := range files {
		info, err := f.Info()
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %v", f.Name(), info.Mode())
		}
	}
}

// TestNoTextIsStored puts a sentinel in every place that a caller might
// confuse with an id: the event, and an error from the application.
func TestNoTextIsStored(t *testing.T) {
	const sentinel = "SENTINEL-the-dragon-is-asleep"
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	cfg := testConfig()
	cfg.OnReset = func(*sql.Tx, core.Scope, int64) error { return errors.New(sentinel) }
	s := mustOpen(t, path, cfg)
	e := core.Event{ID: 5, Scope: general, Text: sentinel, Author: core.Principal{ID: 3, Name: sentinel}}
	claim(t, s, e.ID, true)
	bad := e.Scope
	bad.Audience = sentinel
	_, claimErr := s.Claim(bad, e.ID, 0)
	resetErr := s.ResetCursor(general, 0)
	for _, err := range []error{claimErr, resetErr} {
		if err == nil || strings.Contains(err.Error(), sentinel) {
			t.Errorf("error is %v", err)
		}
	}
	if err := s.Finish(e.Scope, e.ID, core.OutcomeReplied, 6); err != nil {
		t.Fatal(err)
	}

	// The whole schema: a new column that could hold text must change this test.
	var columns string
	if err := s.DB().QueryRow(`SELECT group_concat(m.name || '.' || c.name || ' ' || c.type, ', ')
		FROM (SELECT name FROM sqlite_schema WHERE type = 'table' ORDER BY name) m, pragma_table_info(m.name) c
		WHERE c.type <> 'INTEGER'`).Scan(&columns); err != nil {
		t.Fatal(err)
	}
	if want := "conch_agents_channels.name TEXT, conch_agents_claims.audience TEXT, conch_agents_claims.outcome TEXT, " +
		"conch_agents_components.name TEXT, conch_agents_file.instance TEXT, conch_agents_file.community TEXT"; columns != want {
		t.Errorf("columns with text: %s", columns)
	}
	mustClose(t, s)

	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte(sentinel)) {
			t.Errorf("%s holds the sentinel", f.Name())
		}
		if f.Name() == "state.db" && bytes.Count(b, []byte(general.Instance)) != 1 {
			t.Error("the server should be stored exactly once")
		}
	}
}

func TestResetHook(t *testing.T) {
	var fail bool
	cfg := testConfig()
	cfg.Components = []Component{{Name: "app", Steps: []func(*sql.Tx) error{ddl(`CREATE TABLE notes (event INTEGER)`)}}}
	cfg.OnReset = func(tx *sql.Tx, sc core.Scope, id int64) error {
		if sc != general || id != 4 {
			t.Errorf("hook got %v, %d", sc, id)
		}
		if _, err := tx.Exec(`DELETE FROM notes WHERE event > ?`, id); err != nil {
			return err
		}
		if fail {
			return errors.New("no")
		}
		return nil
	}
	s := mustOpen(t, filepath.Join(t.TempDir(), "state.db"), cfg)
	execSQL(t, s.DB(), `INSERT INTO notes VALUES (3), (5)`)
	claim(t, s, 5, true)
	if err := s.SetCursor(general, 5); err != nil {
		t.Fatal(err)
	}
	check := func(cursor int64, notes int) {
		t.Helper()
		var n int
		if err := s.DB().QueryRow(`SELECT count(*) FROM notes`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if got, _, err := s.Cursor(general); err != nil || got != cursor || n != notes {
			t.Errorf("cursor %d, %d notes, %v; want %d, %d", got, n, err, cursor, notes)
		}
	}

	fail = true
	if err := s.ResetCursor(general, 4); err != core.StateUnavailable {
		t.Errorf("ResetCursor = %v", err)
	}
	check(5, 2)
	claim(t, s, 5, false)

	fail = false
	if err := s.ResetCursor(general, 4); err != nil {
		t.Fatal(err)
	}
	check(4, 1)
	claim(t, s, 5, true)
}

func TestSuppliedDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	db := appDB(t, path, "FULL")
	execSQL(t, db, `CREATE TABLE theirs (x)`)
	execSQL(t, db, `INSERT INTO theirs VALUES (42)`)
	s, err := New(db, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	claim(t, s, 5, true)
	mustClose(t, s)
	var x int
	if err := db.QueryRow(`SELECT x FROM theirs`).Scan(&x); err != nil || x != 42 {
		t.Errorf("after Close: %d, %v", x, err)
	}
	if len(backups(t, path)) != 1 {
		t.Error("an existing database should be backed up before tables are added")
	}
	if s, err = New(db, testConfig()); err != nil {
		t.Fatal(err)
	}
	claim(t, s, 5, false)
	cfg := testConfig()
	cfg.AgentID = 8
	if _, err := New(db, cfg); err != core.StateMismatch {
		t.Errorf("wrong agent: %v", err)
	}
}

func TestUndurableDatabaseIsRefused(t *testing.T) {
	if _, err := New(appDB(t, filepath.Join(t.TempDir(), "app.db"), "NORMAL"), testConfig()); err != core.StateUnavailable {
		t.Errorf("synchronous=NORMAL: %v", err)
	}
	memory, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = memory.Close() }()
	memory.SetMaxOpenConns(1)
	if _, err := New(memory, testConfig()); err != core.StateUnavailable {
		t.Errorf("in memory: %v", err)
	}

	// A setting that changes later is noticed too.
	db := appDB(t, filepath.Join(t.TempDir(), "app.db"), "FULL")
	db.SetMaxOpenConns(1)
	s, err := New(db, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, db, `PRAGMA synchronous = OFF`)
	if fresh, err := s.Claim(general, 1, 0); fresh || err != core.StateUnavailable {
		t.Errorf("Claim = %v, %v", fresh, err)
	}
}

func TestOwnFileIsDurable(t *testing.T) {
	s := mustOpen(t, filepath.Join(t.TempDir(), "state.db"), testConfig())
	for pragma, want := range map[string]string{
		"synchronous": "3", "journal_mode": "truncate", "locking_mode": "exclusive", "fullfsync": "1",
	} {
		var got string
		if err := s.DB().QueryRow(`PRAGMA ` + pragma).Scan(&got); err != nil || got != want {
			t.Errorf("%s = %s, %v; want %s", pragma, got, err, want)
		}
	}
}
