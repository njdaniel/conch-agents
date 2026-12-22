package sqlite

import (
	"bufio"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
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

// run reports whether the child finished. Being killed is the other outcome.
func run(t *testing.T, mode, path string, killAt int) bool {
	t.Helper()
	out, err := command(t, mode, path, killAt).CombinedOutput()
	if err == nil {
		return true
	}
	if killAt == 0 || len(out) > 0 {
		t.Fatalf("%s, killed at %d: %v: %s", mode, killAt, err, out)
	}
	return false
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
	for _, start := range []string{"new file", "file to upgrade"} {
		t.Run(start, func(t *testing.T) {
			t.Parallel()
			for n := 1; ; n++ {
				path := filepath.Join(t.TempDir(), "state.db")
				if start == "file to upgrade" {
					mustClose(t, mustOpen(t, path, testConfig()))
				}
				finished := run(t, "agent", path, n)
				if !finished {
					run(t, "agent", path, 0) // it must also be able to lock the file again
				}
				acted := checkActs(t, path)
				if acted < 2 { // one crash loses at most one reply
					t.Fatalf("killed at %d: only %d of 3 events were acted on", n, acted)
				}
				s := mustOpen(t, path, crashConfig())
				for id := int64(1); id <= 3; id++ {
					claim(t, s, id, false)
				}
				mustClose(t, s)
				if finished {
					if n < 30 || acted != 3 {
						t.Fatalf("only %d steps, %d acts", n, acted)
					}
					return
				}
			}
		})
	}
}

func TestKilledDuringReset(t *testing.T) {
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
		finished := run(t, "reset", path, n)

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

// TestKilledAtAnyMoment also hits the moments inside SQLite's own commit.
func TestKilledAtAnyMoment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	for i := range 15 {
		cmd := command(t, "loop", path, 0)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(150*time.Millisecond + time.Duration(i)*7*time.Millisecond)
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		checkActs(t, path)
	}
	if n := checkActs(t, path); n < 15 {
		t.Errorf("only %d events: the test proved little", n)
	}
	mustOpen(t, path, crashConfig())
}

func TestSecondProcessIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	refused := func(path string) {
		t.Helper()
		err := command(t, "agent", path, 0).Run()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 3 {
			t.Fatalf("second process: %v, want exit code 3 (locked)", err)
		}
	}
	s := mustOpen(t, path, crashConfig())
	refused(path)
	claim(t, s, 1, true)
	refused(path) // still, after a write
	if link := path + ".link"; os.Symlink(path, link) == nil {
		refused(link)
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
