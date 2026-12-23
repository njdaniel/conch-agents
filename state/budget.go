package state

import (
	"sync"

	"github.com/njdaniel/conch-agents/core"
)

// Budget counts the tokens used each day, as core.Day numbers them. It holds
// nothing but those counts. Its errors are core.StateError.
//
// A call reserves the most it can use before it is made, and is settled
// afterwards. If the process dies in between, the whole reservation stays
// charged, because nobody knows what the call used.
type Budget interface {
	// Reserve durably charges tokens to a day, or returns false and charges
	// nothing if the day's total would pass limit. After an error, don't make
	// the call: the charge may or may not have been stored.
	Reserve(day, tokens, limit int64) (ok bool, err error)
	// Settle replaces one reservation with what was really used, which may be
	// more. Call it at most once for each, with the same day. After an error,
	// leave it: at worst too much is charged.
	Settle(day, reserved, used int64) error
}

// MemoryBudget is a Budget for tests. It forgets everything when the process
// ends, so on a real server a restart would lift the limit.
type MemoryBudget struct {
	mu   sync.Mutex
	used map[int64]int64
}

var _ Budget = (*MemoryBudget)(nil)

func NewMemoryBudget() *MemoryBudget { return &MemoryBudget{used: map[int64]int64{}} }

func (b *MemoryBudget) Reserve(day, tokens, limit int64) (bool, error) {
	if tokens <= 0 || limit < 0 {
		return false, core.StateMismatch
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if tokens > limit || b.used[day] > limit-tokens {
		return false, nil
	}
	b.used[day] += tokens
	return true, nil
}

func (b *MemoryBudget) Settle(day, reserved, used int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if reserved <= 0 || used < 0 || b.used[day] < reserved {
		return core.StateMismatch
	}
	b.used[day] += used - reserved
	return nil
}
