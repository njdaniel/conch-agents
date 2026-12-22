package state_test

import (
	"testing"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/state"
	"github.com/njdaniel/conch-agents/state/statetest"
)

func TestMemory(t *testing.T) {
	statetest.Run(t, func(*testing.T, []core.Scope) core.State { return state.NewMemory() })
}
