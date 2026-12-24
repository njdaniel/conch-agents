package sqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"hash/fnv"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/njdaniel/conch-agents/core"
)

// Component is a set of tables with a version of its own. The version is the
// number of Steps that have run, so only ever add to the end of Steps.
//
// All pending steps of all components run in one transaction, after a backup.
// A step must not end that transaction, and INSERT OR ROLLBACK can end it too.
// Its error is reported only as core.StateUnavailable, because its text may
// hold anything. It can't add a trigger to the library's tables.
type Component struct {
	Name  string
	Steps []func(*sql.Tx) error
}

// reserved starts the names of the library's own components. Its tables start
// with conch_agents_.
const reserved = "conch-agents"

// library is the version history of this package's tables. A later feature
// adds a step here, or a component of its own beside it in components.
var library = Component{Name: reserved + ".state", Steps: []func(*sql.Tx) error{
	func(tx *sql.Tx) error {
		return execAll(tx,
			// Server and community are here and not in each row. A channel id
			// and an audience are the rest of a Scope.Key.
			`CREATE TABLE conch_agents_file (
				one       INTEGER PRIMARY KEY CHECK (one = 1),
				instance  TEXT    NOT NULL,
				community TEXT    NOT NULL,
				agent_id  INTEGER NOT NULL
			) STRICT`,
			`CREATE TABLE conch_agents_channels (
				id     INTEGER PRIMARY KEY,
				name   TEXT NOT NULL,
				cursor INTEGER -- null until it is first set
			) STRICT`,
			// thread_id is the event itself if it isn't in a thread, because a
			// reply to it starts one. outcome is null until Finish.
			`CREATE TABLE conch_agents_claims (
				channel_id INTEGER NOT NULL,
				audience   TEXT    NOT NULL,
				event_id   INTEGER NOT NULL,
				thread_id  INTEGER NOT NULL,
				outcome    TEXT,
				reply_id   INTEGER NOT NULL DEFAULT 0,
				PRIMARY KEY (channel_id, audience, event_id)
			) STRICT, WITHOUT ROWID`,
			`CREATE INDEX conch_agents_replied ON conch_agents_claims
				(channel_id, audience, thread_id) WHERE outcome = 'replied'`)
	},
}}

func execAll(tx *sql.Tx, statements ...string) error {
	for _, s := range statements {
		if _, err := tx.Exec(s); err != nil {
			return err
		}
	}
	return nil
}

// components returns the library's components followed by the application's.
func (c Config) components() ([]Component, error) {
	all := []Component{library, budget}
	seen := map[string]bool{}
	for _, a := range c.Components {
		if a.Name == "" || strings.HasPrefix(a.Name, reserved) || seen[a.Name] || len(a.Steps) == 0 {
			return nil, errors.New("sqlite: a component needs its own name and at least one step")
		}
		seen[a.Name] = true
		all = append(all, a)
	}
	return all, nil
}

// setUp checks that the file belongs to this server, agent and channels, and
// brings the tables up to date. A refused file is left as it was.
func (s *Store) setUp(cfg Config, components []Component) error {
	have, empty, err := s.versions()
	if err != nil {
		return err
	}
	pending := false
	known := map[string]bool{}
	for _, c := range components {
		known[c.Name] = true
		if have[c.Name] > len(c.Steps) {
			return core.StateNewerSchema
		}
		pending = pending || have[c.Name] < len(c.Steps)
	}
	for name := range have {
		if !known[name] { // from newer code, which may rely on being run
			return core.StateNewerSchema
		}
	}
	created := have[library.Name] == 0
	if !created {
		if err := s.identify(cfg); err != nil {
			return s.reduce(err)
		}
	}
	if err := s.adopt(); err != nil {
		return err
	}
	if pending && !empty {
		if err := s.backUp(have); err != nil {
			return err
		}
	}
	return s.write(func(tx *sql.Tx) error {
		for _, c := range components {
			if err := upgrade(tx, c, have[c.Name]); err != nil {
				return err
			}
		}
		if created {
			if _, err := tx.Exec(`INSERT INTO conch_agents_file VALUES (1, ?, ?, ?)`,
				cfg.Instance, cfg.Community, cfg.AgentID); err != nil {
				return err
			}
		}
		for name, id := range cfg.Channels {
			if _, err := tx.Exec(`INSERT INTO conch_agents_channels (id, name) VALUES (?, ?)
				ON CONFLICT (id) DO UPDATE SET name = excluded.name`, id, name); err != nil {
				return err
			}
		}
		// A trigger could quietly undo a claim.
		var triggers int
		if err := tx.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE type = 'trigger'
			AND tbl_name LIKE 'conch\_agents\_%' ESCAPE '\'`).Scan(&triggers); err != nil {
			return err
		}
		if triggers > 0 {
			return core.StateCorrupt
		}
		return nil
	})
}

// versions reads the version of every component in the file. empty means that
// the file holds nothing at all.
func (s *Store) versions() (have map[string]int, empty bool, err error) {
	var objects, table int
	err = s.db.QueryRow(`SELECT count(*), count(CASE WHEN name = 'conch_agents_components' THEN 1 END)
		FROM sqlite_schema`).Scan(&objects, &table)
	if err != nil {
		return nil, false, s.reduce(err)
	}
	if table == 0 {
		if objects > 0 && s.path != "" {
			return nil, false, core.StateMismatch // some other program's file
		}
		return nil, objects == 0, nil
	}
	rows, err := s.db.Query(`SELECT name, version FROM conch_agents_components`)
	if err != nil {
		return nil, false, s.reduce(err)
	}
	defer func() { _ = rows.Close() }()
	have = map[string]int{}
	for rows.Next() {
		var name string
		var version int
		if err := rows.Scan(&name, &version); err != nil {
			return nil, false, s.reduce(err)
		}
		if version < 1 {
			return nil, false, core.StateCorrupt
		}
		have[name] = version
	}
	if err := rows.Err(); err != nil {
		return nil, false, s.reduce(err)
	}
	if have[library.Name] == 0 { // both are created in one transaction
		return nil, false, core.StateCorrupt
	}
	return have, false, nil
}

func upgrade(tx *sql.Tx, c Component, from int) error {
	if from == len(c.Steps) {
		return nil
	}
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS conch_agents_components (
		name    TEXT PRIMARY KEY,
		version INTEGER NOT NULL
	) STRICT, WITHOUT ROWID`); err != nil {
		return err
	}
	for _, step := range c.Steps[from:] {
		// If the step hid an error that ended the transaction, the savepoint
		// is gone too, and the release fails.
		if _, err := tx.Exec(`SAVEPOINT conch_agents_step`); err != nil {
			return err
		}
		if err := step(tx); err != nil {
			return core.StateUnavailable
		}
		if _, err := tx.Exec(`RELEASE conch_agents_step`); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`INSERT INTO conch_agents_components VALUES (?, ?)
		ON CONFLICT (name) DO UPDATE SET version = excluded.version`, c.Name, len(c.Steps))
	return err
}

// identify refuses a file that belongs to something else. It runs before any
// upgrade, so later versions must keep the columns that it reads.
func (s *Store) identify(cfg Config) error {
	var instance, community string
	var agentID int64
	err := s.db.QueryRow(`SELECT instance, community, agent_id FROM conch_agents_file`).
		Scan(&instance, &community, &agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return core.StateCorrupt
	} else if err != nil {
		return err
	}
	if instance != cfg.Instance || community != cfg.Community || agentID != cfg.AgentID {
		return core.StateMismatch
	}

	current := map[int64]bool{}
	for _, id := range cfg.Channels {
		current[id] = true
	}
	for name, id := range cfg.Channels {
		// The name used to mean another channel. That is fine only if the
		// other one is here too, under a new name: then it was renamed.
		var old int64
		err := s.db.QueryRow(`SELECT id FROM conch_agents_channels WHERE name = ? AND id <> ?`, name, id).Scan(&old)
		if err == nil && !current[old] {
			return core.StateMismatch
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	return nil
}

// filePath is the database's file. One without a file can't keep a claim.
func (s *Store) filePath() (string, error) {
	var path string
	err := s.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path)
	if err == nil && path == "" {
		err = core.StateUnavailable
	}
	return path, s.reduce(err)
}

// backUp copies the database to a file beside it. The name depends only on the
// old versions, so a program that keeps failing to upgrade doesn't fill the
// disk. A whole copy is only ever replaced by another whole one.
func (s *Store) backUp(have map[string]int) error {
	path, err := s.filePath()
	if err != nil {
		return err
	}
	partial := path + ".backup.partial"
	if err := os.Remove(partial); err != nil && !errors.Is(err, os.ErrNotExist) {
		return core.StateUnavailable
	}
	// SQLite would create it readable by others. It accepts an empty file.
	f, err := os.OpenFile(partial, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return core.StateUnavailable
	}
	defer func() { _ = f.Close() }()
	if _, err := s.db.Exec(`VACUUM INTO ?`, partial); err != nil {
		_ = os.Remove(partial)
		return s.reduce(err)
	}
	atStep("backup written")
	if f.Sync() != nil || f.Close() != nil ||
		os.Rename(partial, path+backupSuffix(have)) != nil || syncDir(filepath.Dir(path)) != nil {
		return core.StateUnavailable
	}
	atStep("backup kept")
	return nil
}

// backupSuffix is short and safe in a file name, whatever the components are
// called. It starts with the library's version, for people.
func backupSuffix(have map[string]int) string {
	h := fnv.New64a()
	for _, name := range slices.Sorted(maps.Keys(have)) {
		_, _ = fmt.Fprintf(h, "%q %d\n", name, have[name])
	}
	return fmt.Sprintf(".backup-v%d-%016x", have[library.Name], h.Sum64())
}

// syncDir makes a rename durable. Windows can't do this, and doesn't need it.
func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
