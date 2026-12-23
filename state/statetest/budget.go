package statetest

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/state"
)

// RunBudget tests the state.Budget that open returns, which must be empty. It
// can't check that a charge survives a restart.
func RunBudget(t *testing.T, open func(t *testing.T) state.Budget) {
	reserve := func(t *testing.T, b state.Budget, day, tokens, limit int64, want bool) {
		t.Helper()
		if got, err := b.Reserve(day, tokens, limit); err != nil || got != want {
			t.Fatalf("Reserve(%d, %d, %d) = %v, %v; want %v", day, tokens, limit, got, err, want)
		}
	}
	t.Run("up to the limit", func(t *testing.T) {
		b := open(t)
		reserve(t, b, 1, 60, 100, true)
		reserve(t, b, 1, 41, 100, false) // and it charges nothing
		reserve(t, b, 1, 40, 100, true)
		reserve(t, b, 1, 1, 100, false)
		reserve(t, b, 2, 100, 100, true) // another day
		reserve(t, b, 3, 101, 100, false)
		reserve(t, b, 1, 1, 50, false) // the operator lowered it
	})
	t.Run("settled", func(t *testing.T) {
		b := open(t)
		reserve(t, b, 1, 100, 100, true)
		ok(t, b.Settle(1, 100, 30))
		reserve(t, b, 1, 70, 100, true)
		ok(t, b.Settle(1, 70, 500)) // more than was reserved
		reserve(t, b, 1, 1, 100, false)
		reserve(t, b, 1, 1, 531, true)
	})
	t.Run("refused input", func(t *testing.T) {
		b := open(t)
		for _, tokens := range []int64{0, -1} {
			if got, err := b.Reserve(1, tokens, 100); got || !errors.Is(err, core.StateMismatch) {
				t.Errorf("Reserve(%d) = %v, %v", tokens, got, err)
			}
		}
		reserve(t, b, 1, 10, 100, true)
		for _, s := range [][3]int64{{1, 11, 0}, {1, 0, 0}, {1, 10, -1}, {2, 10, 0}} {
			if err := b.Settle(s[0], s[1], s[2]); err == nil {
				t.Errorf("Settle%v was accepted", s)
			}
		}
		reserve(t, b, 1, 91, 100, false) // still charged
	})
	t.Run("at the same time", func(t *testing.T) {
		b := open(t)
		var wg sync.WaitGroup
		var allowed atomic.Int32
		for range 20 {
			wg.Go(func() {
				got, err := b.Reserve(1, 10, 75)
				if err != nil {
					t.Error(err)
				}
				if got {
					allowed.Add(1)
				}
			})
		}
		wg.Wait()
		if n := allowed.Load(); n != 7 {
			t.Errorf("%d reservations of 10 within 75", n)
		}
	})
}
