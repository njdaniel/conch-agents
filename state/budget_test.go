package state_test

import (
	"testing"

	"github.com/njdaniel/conch-agents/state"
	"github.com/njdaniel/conch-agents/state/statetest"
)

func TestMemoryBudget(t *testing.T) {
	statetest.RunBudget(t, func(*testing.T) state.Budget { return state.NewMemoryBudget() })
}
