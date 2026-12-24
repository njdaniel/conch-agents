package sqlite

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/njdaniel/conch-agents/core"
)

// The tests here run this test binary again as a child process and kill it.
// These variables tell the child what to do.
const (
	childMode   = "CONCH_AGENTS_TEST_CHILD"
	childPath   = "CONCH_AGENTS_TEST_PATH"
	childKillAt = "CONCH_AGENTS_TEST_KILL_AT"
)

func TestMain(m *testing.M) {
	mode := os.Getenv(childMode)
	if mode == "" {
		os.Exit(m.Run())
	}
	killAt, _ := strconv.Atoi(os.Getenv(childKillAt))
	steps := 0
	atStep = func(string) {
		if steps++; steps == killAt {
			p, _ := os.FindProcess(os.Getpid())
			_ = p.Kill() // SIGKILL: nothing is cleaned up
			select {}
		}
	}
	if err := child(mode, os.Getenv(childPath)); err != nil {
		fmt.Fprintln(os.Stderr, "child:", err)
		if errors.Is(err, core.StateLocked) {
			os.Exit(3)
		}
		os.Exit(1)
	}
	fmt.Println(steps)
	os.Exit(0)
}

func crashConfig() Config {
	cfg := testConfig()
	cfg.Components = []Component{{Name: "app", Steps: []func(*sql.Tx) error{func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TABLE app (x)`)
		atStep("in an upgrade")
		return err
	}}}}
	cfg.OnReset = func(*sql.Tx, core.Scope, int64) error { atStep("in the hook"); return nil }
	return cfg
}

func child(mode, path string) error {
	s, err := Open(path, crashConfig())
	if err != nil {
		return err
	}
	switch mode {
	case "hold": // keep the lock until killed
		fmt.Println("ready")
		select {}
	case "reset":
		return s.ResetCursor(general, 1)
	case "agent":
		return errors.Join(agent(s, path, 3), s.Close())
	case "loop":
		return agent(s, path, 1<<40)
	}
	return errors.New("unknown mode")
}

// agent does what the runner will: claim, act, finish, advance the cursor. An
// act is a line in a file.
func agent(s *Store, path string, last int64) error {
	acts, err := os.OpenFile(path+".acts", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	cursor, _, err := s.Cursor(general)
	if err != nil {
		return err
	}
	for id := cursor + 1; id <= last; id++ {
		fresh, err := s.Claim(general, id, 0)
		if err != nil {
			return err
		}
		if fresh {
			atStep("claimed")
			if _, err := fmt.Fprintln(acts, id); err != nil {
				return err
			}
			atStep("acted")
			if err := s.Finish(general, id, core.OutcomeReplied, id+1000); err != nil {
				return err
			}
		}
		if err := s.SetCursor(general, id); err != nil {
			return err
		}
	}
	return nil
}

func command(t *testing.T, mode, path string, killAt int) *exec.Cmd {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self)
	cmd.Env = append(os.Environ(), childMode+"="+mode, childPath+"="+path, childKillAt+"="+strconv.Itoa(killAt),
		"GORACE=atexit_sleep_ms=0") // the race detector otherwise waits a second at each exit
	return cmd
}

// run returns how many steps the child took, or zero if it was killed.
func run(t *testing.T, mode, path string, killAt int) int {
	t.Helper()
	out, err := command(t, mode, path, killAt).CombinedOutput()
	if err == nil {
		steps, err := strconv.Atoi(strings.TrimSpace(string(out)))
		if err != nil {
			t.Fatalf("%s said %q", mode, out)
		}
		return steps
	}
	if killAt == 0 || len(out) > 0 {
		t.Fatalf("%s, killed at %d: %v: %s", mode, killAt, err, out)
	}
	return 0
}

// refuseSecondProcess fails unless the file is locked for another process.
func refuseSecondProcess(t *testing.T, path string) {
	t.Helper()
	err := command(t, "agent", path, 0).Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Fatalf("second process: %v, want exit code 3 (locked)", err)
	}
}

// checkActs fails if any event was acted on twice, and returns how many were.
func checkActs(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path + ".acts")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, id := range strings.Fields(string(b)) {
		if seen[id] {
			t.Fatalf("event %s was acted on twice", id)
		}
		seen[id] = true
	}
	return len(seen)
}

func TestKilledAtEveryStep(t *testing.T) {
	t.Parallel()
	for _, start := range []string{"new file", "file to upgrade"} {
		prepare := func(t *testing.T) string {
			path := filepath.Join(t.TempDir(), "state.db")
			if start == "file to upgrade" {
				mustClose(t, mustOpen(t, path, testConfig()))
			}
			return path
		}
		t.Run(start, func(t *testing.T) {
			path := prepare(t)
			steps := run(t, "agent", path, 0)
			if n := checkActs(t, path); steps < 30 || n != 3 {
				t.Fatalf("%d steps, %d acts", steps, n)
			}
			for n := 1; n <= steps; n++ {
				t.Run(strconv.Itoa(n), func(t *testing.T) {
					t.Parallel()
					path := prepare(t)
					run(t, "agent", path, n)
					run(t, "agent", path, 0)                    // it must also be able to lock the file again
					if acted := checkActs(t, path); acted < 2 { // one crash loses at most one reply
						t.Fatalf("only %d of 3 events were acted on", acted)
					}
					s := mustOpen(t, path, crashConfig())
					for id := int64(1); id <= 3; id++ {
						claim(t, s, id, false)
					}
				})
			}
		})
	}
}

func TestKilledDuringReset(t *testing.T) {
	t.Parallel()
	undone, done := 0, 0
	for n := 1; ; n++ {
		path := filepath.Join(t.TempDir(), "state.db")
		s := mustOpen(t, path, crashConfig())
		for id := int64(1); id <= 3; id++ {
			claim(t, s, id, true)
		}
		if err := s.SetCursor(general, 3); err != nil {
			t.Fatal(err)
		}
		mustClose(t, s)
		finished := run(t, "reset", path, n) > 0

		s = mustOpen(t, path, crashConfig())
		cursor, _, err := s.Cursor(general)
		if err != nil || (cursor != 3 && cursor != 1) {
			t.Fatal(cursor, err)
		}
		claim(t, s, 1, false)
		claim(t, s, 2, cursor == 1) // forgotten only together with the cursor
		claim(t, s, 3, cursor == 1)
		mustClose(t, s)
		if cursor == 3 {
			undone++
		} else {
			done++
		}
		if finished {
			break
		}
	}
	if undone < 3 || done < 2 {
		t.Errorf("%d undone, %d done", undone, done)
	}
}

// TestKilledAtAnyMoment also hits the moments inside SQLite's own commit. It
// waits for progress and not for a fixed time, in which a busy machine may do
// nothing.
func TestKilledAtAnyMoment(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "state.db")
	for i := range 15 {
		cmd := command(t, "loop", path, 0)
		var said bytes.Buffer
		cmd.Stderr = &said
		want := checkActs(t, path) + 1 + i%3
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill() })
		ended := make(chan struct{})
		go func() { _ = cmd.Wait(); close(ended) }()
		problem := ""
		for limit := time.After(time.Minute); problem == "" && checkActs(t, path) < want; {
			select {
			case <-ended:
				problem = "it ended by itself: " + said.String()
			case <-limit:
				problem = "a minute wasn't enough"
			case <-time.After(time.Millisecond):
			}
		}
		// An event takes a few milliseconds, most of them in commits.
		time.Sleep(time.Duration(i) * 700 * time.Microsecond)
		_ = cmd.Process.Kill()
		<-ended
		if n := checkActs(t, path); problem != "" {
			t.Fatalf("process %d, with %d of %d events: %s", i, n, want, problem)
		}
	}
	mustOpen(t, path, crashConfig())
}

func TestSecondProcessIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	s := mustOpen(t, path, crashConfig())
	refuseSecondProcess(t, path)
	claim(t, s, 1, true)
	refuseSecondProcess(t, path) // still, after a write
	if link := path + ".link"; os.Symlink(path, link) == nil {
		refuseSecondProcess(t, link)
	}
	mustClose(t, s)

	// The other way round, and the lock dies with its process.
	cmd := command(t, "hold", path, 0)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	_, openErr := Open(path, crashConfig())
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if line != "ready\n" || openErr != core.StateLocked {
		t.Fatalf("child said %q, Open = %v", line, openErr)
	}
	s = mustOpen(t, path, crashConfig())
	claim(t, s, 1, false)
}

func TestCancelledQueryKeepsTheLock(t *testing.T) {
	const endless = `WITH RECURSIVE r(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM r) SELECT count(*) FROM r`
	path := filepath.Join(t.TempDir(), "state.db")
	s := mustOpen(t, path, crashConfig())
	id := int64(0)
	for name, cancelled := range map[string]func(context.Context) error{
		"query": func(ctx context.Context) error {
			var n int
			return s.DB().QueryRowContext(ctx, endless).Scan(&n)
		},
		"statement": func(ctx context.Context) error {
			_, err := s.DB().ExecContext(ctx, `CREATE TABLE big AS `+endless)
			return err
		},
		"transaction": func(ctx context.Context) error {
			tx, err := s.DB().BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			defer func() { _ = tx.Rollback() }()
			_, err = tx.ExecContext(ctx, `INSERT INTO app `+endless)
			return err
		},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		err := cancelled(ctx)
		cancel()
		if err == nil {
			t.Fatalf("%s wasn't cancelled", name)
		}
		refuseSecondProcess(t, path)
		id++
		claim(t, s, id, true)
		claim(t, s, id, false)
		if _, err := s.DB().Exec(`INSERT INTO app VALUES (1)`); err != nil {
			t.Errorf("after a cancelled %s: %v", name, err)
		}
	}
}

// A transaction that a plain statement leaves open must not swallow what others
// write later.
func TestAbandonedTransactionIsRolledBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	s := mustOpen(t, path, crashConfig())
	if _, err := s.DB().Exec(`BEGIN; INSERT INTO app VALUES (1); nonsense`); err == nil {
		t.Fatal("nonsense was accepted")
	}
	claim(t, s, 1, true)
	if _, err := s.DB().Exec(`BEGIN; INSERT INTO app VALUES (2)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().Exec(`INSERT INTO app VALUES (3)`); err != nil {
		t.Fatal(err)
	}
	refuseSecondProcess(t, path)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s = mustOpen(t, path, crashConfig())
	claim(t, s, 1, false)
	var kept string
	if err := s.DB().QueryRow(`SELECT group_concat(x) FROM app`).Scan(&kept); err != nil || kept != "3" {
		t.Errorf("kept %q, %v; want only 3", kept, err)
	}
}

// TestLostConnectionEndsTheStore closes the connection in the ways that
// database/sql offers. The lock goes with it, so nothing may work afterwards.
func TestLostConnectionEndsTheStore(t *testing.T) {
	for name, lose := range map[string]func(*sql.DB){
		"lifetime": func(db *sql.DB) { db.SetConnMaxLifetime(time.Nanosecond) },
		"no idle":  func(db *sql.DB) { db.SetMaxIdleConns(-1) },
		"raw": func(db *sql.DB) {
			c, err := db.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			_ = c.Raw(func(any) error { return driver.ErrBadConn })
			_ = c.Close()
		},
	} {
		path := filepath.Join(t.TempDir(), "state.db")
		s := mustOpen(t, path, crashConfig())
		claim(t, s, 1, true)
		lose(s.DB())
		time.Sleep(time.Millisecond)
		_, _ = s.DB().Exec(`SELECT 1`)
		second := mustOpen(t, path, crashConfig())
		mustClose(t, second) // even once it is free again
		for range 2 {
			if fresh, err := s.Claim(general, 2, 0); fresh || err != core.StateUnavailable {
				t.Errorf("%s: Claim = %v, %v", name, fresh, err)
			}
		}
	}
}

// TestOpenDuringCreation starts a second Open just before the first closes the
// file that it created. If the second could lock it by then, that close would
// drop the lock.
func TestOpenDuringCreation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	old := atStep
	defer func() { atStep = old }()
	second := make(chan *Store, 1)
	var once sync.Once
	atStep = func(step string) {
		if step != "file created" {
			return
		}
		once.Do(func() {
			done := make(chan struct{})
			go func() {
				defer close(done)
				s, _ := Open(path, crashConfig())
				second <- s
			}()
			select {
			case <-done:
			case <-time.After(200 * time.Millisecond): // it is waiting, as it should
			}
		})
	}
	first, _ := Open(path, crashConfig())
	open := 0
	for _, s := range []*Store{first, <-second} {
		if s != nil {
			open++
			refuseSecondProcess(t, path)
			mustClose(t, s)
		}
	}
	if open > 1 { // none is possible, if they stopped each other
		t.Fatalf("%d stores on one file", open)
	}
}

func TestConcurrentCreation(t *testing.T) {
	for range 20 {
		path := filepath.Join(t.TempDir(), "state.db")
		stores := make([]*Store, 8)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range stores {
			wg.Go(func() {
				<-start
				stores[i], _ = Open(path, crashConfig())
			})
		}
		close(start)
		wg.Wait()
		open := 0
		for _, s := range stores {
			if s != nil {
				open++
				refuseSecondProcess(t, path)
				mustClose(t, s)
			}
		}
		if open > 1 {
			t.Fatalf("%d stores on one file", open)
		}
	}
}
