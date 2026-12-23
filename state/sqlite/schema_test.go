package sqlite

import (
	"database/sql"
	"errors"
	"maps"
	"path/filepath"
	"testing"

	"github.com/njdaniel/conch-agents/core"
)

func ddl(query string) func(*sql.Tx) error {
	return func(tx *sql.Tx) error {
		_, err := tx.Exec(query)
		return err
	}
}

// withLibrary runs the rest of the test as if the library had these steps.
func withLibrary(t *testing.T, steps ...func(*sql.Tx) error) {
	old := library.Steps
	library.Steps = steps
	t.Cleanup(func() { library.Steps = old })
}

func wantVersions(t *testing.T, s *Store, want map[string]int) {
	t.Helper()
	got, _, err := s.versions()
	if err != nil || !maps.Equal(got, want) {
		t.Fatalf("versions = %v, %v; want %v", got, err, want)
	}
}

func TestComponentsUpgradeSeparately(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	cfg := testConfig()
	one := ddl(`CREATE TABLE app (x INTEGER)`)
	two := ddl(`ALTER TABLE app ADD COLUMN y INTEGER`)
	cfg.Components = []Component{{Name: "app", Steps: []func(*sql.Tx) error{one}}}
	s := mustOpen(t, path, cfg)
	wantVersions(t, s, map[string]int{budget.Name: 1, library.Name: 1, "app": 1})
	claim(t, s, 5, true)
	execSQL(t, s.DB(), `INSERT INTO app VALUES (1)`)
	mustClose(t, s)
	if b := backups(t, path); len(b) != 0 {
		t.Fatalf("a new file needs no backup: %v", b)
	}

	// The application's component alone.
	old := cfg
	cfg.Components = []Component{{Name: "app", Steps: []func(*sql.Tx) error{one, two}}}
	s = mustOpen(t, path, cfg)
	wantVersions(t, s, map[string]int{budget.Name: 1, library.Name: 1, "app": 2})
	claim(t, s, 5, false)
	execSQL(t, s.DB(), `UPDATE app SET y = x`)
	mustClose(t, s)
	kept := backups(t, path)
	if len(kept) != 1 {
		t.Fatalf("backups: %v", kept)
	}
	wantOpenError(t, path, old, core.StateNewerSchema)

	// The library's alone.
	v1 := library.Steps[0]
	t.Run("library", func(t *testing.T) {
		withLibrary(t, v1, ddl(`CREATE TABLE conch_agents_later (x INTEGER) STRICT`))
		s := mustOpen(t, path, cfg)
		wantVersions(t, s, map[string]int{budget.Name: 1, library.Name: 2, "app": 2})
		claim(t, s, 5, false)
		claim(t, s, 6, true)
		mustClose(t, s)
		if n := len(backups(t, path)); n != 2 {
			t.Errorf("%d backups", n)
		}
	})
	wantOpenError(t, path, cfg, core.StateNewerSchema)

	// The first backup is the state as it was, and opens with the old code.
	s = mustOpen(t, kept[0], old)
	claim(t, s, 5, false)
}

func TestUnknownComponentIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	cfg := testConfig()
	cfg.Components = []Component{{Name: "app", Steps: []func(*sql.Tx) error{ddl(`CREATE TABLE app (x)`)}}}
	mustClose(t, mustOpen(t, path, cfg))
	wantOpenError(t, path, testConfig(), core.StateNewerSchema)
}

func TestFailedUpgradeChangesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	s := mustOpen(t, path, testConfig())
	claim(t, s, 5, true)
	mustClose(t, s)
	cfg := testConfig()
	cfg.Components = []Component{{Name: "app", Steps: []func(*sql.Tx) error{
		ddl(`CREATE TABLE app (x)`),
		func(*sql.Tx) error { return errors.New("no") },
	}}}
	for range 3 { // a program that keeps restarting doesn't fill the disk
		wantOpenError(t, path, cfg, core.StateUnavailable)
	}
	if b := backups(t, path); len(b) != 1 {
		t.Errorf("backups: %v", b)
	}
	s = mustOpen(t, path, testConfig())
	wantVersions(t, s, map[string]int{budget.Name: 1, library.Name: 1})
	claim(t, s, 5, false)
	execSQL(t, s.DB(), `CREATE TABLE app (x)`) // fails if the first step's table were left
}

func TestStepThatHidesARollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	mustClose(t, mustOpen(t, path, testConfig()))
	cfg := testConfig()
	cfg.Components = []Component{{Name: "app", Steps: []func(*sql.Tx) error{func(tx *sql.Tx) error {
		_, _ = tx.Exec(`CREATE TABLE app (x UNIQUE)`)
		_, _ = tx.Exec(`INSERT INTO app VALUES (1)`)
		_, _ = tx.Exec(`INSERT OR ROLLBACK INTO app VALUES (1)`)
		return nil
	}}}}
	wantOpenError(t, path, cfg, core.StateUnavailable)
	wantVersions(t, mustOpen(t, path, testConfig()), map[string]int{budget.Name: 1, library.Name: 1})
}

func TestTriggers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	cfg := testConfig()
	cfg.Components = []Component{{Name: "app", Steps: []func(*sql.Tx) error{
		ddl(`CREATE TABLE app (x)`),
		ddl(`CREATE TRIGGER fine AFTER INSERT ON app BEGIN DELETE FROM app WHERE x < 0; END`),
	}}}
	s := mustOpen(t, path, cfg)
	wantVersions(t, s, map[string]int{budget.Name: 1, library.Name: 1, "app": 2})
	mustClose(t, s)

	const bad = `CREATE TRIGGER bad AFTER INSERT ON conch_agents_claims
		BEGIN DELETE FROM conch_agents_claims WHERE event_id = NEW.event_id; END`
	more := cfg
	more.Components = []Component{{Name: "app", Steps: append(cfg.Components[0].Steps[:2:2], ddl(bad))}}
	wantOpenError(t, path, more, core.StateCorrupt)
	s = mustOpen(t, path, cfg)
	execSQL(t, s.DB(), bad)
	mustClose(t, s)
	wantOpenError(t, path, cfg, core.StateCorrupt)
}
