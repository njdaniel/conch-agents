package sqlite

import (
	"path/filepath"
	"testing"

	"github.com/njdaniel/conch-agents/state"
	"github.com/njdaniel/conch-agents/state/statetest"
)

func TestBudget(t *testing.T) {
	statetest.RunBudget(t, func(t *testing.T) state.Budget {
		return mustOpen(t, filepath.Join(t.TempDir(), "state.db"), testConfig())
	})
}

// A reservation that nobody settled, because the process died, stays charged.
func TestBudgetSurvivesARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	s := mustOpen(t, path, testConfig())
	for range 2 {
		if ok, err := s.Reserve(5, 40, 100); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	if err := s.Settle(5, 40, 10); err != nil {
		t.Fatal(err)
	}
	mustClose(t, s)
	s = mustOpen(t, path, testConfig())
	if ok, err := s.Reserve(5, 51, 100); ok || err != nil {
		t.Errorf("51 more than 50 = %v, %v", ok, err)
	}
	if ok, err := s.Reserve(5, 50, 100); !ok || err != nil {
		t.Errorf("exactly the rest = %v, %v", ok, err)
	}
}
