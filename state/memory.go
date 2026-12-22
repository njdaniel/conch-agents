// Package state has a core.State that keeps everything in memory. The durable
// one is in state/sqlite.
package state

import (
	"sync"

	"github.com/njdaniel/conch-agents/core"
)

// Memory is a core.State for tests and offline examples. It forgets everything
// when the process ends, so an agent that uses it on a real server can answer
// the same message twice. Use state/sqlite there.
type Memory struct {
	mu       sync.Mutex
	channels map[string]*channel // by the key of the channel's Scope
}

type channel struct {
	cursor    int64
	hasCursor bool
	claims    map[claimID]claim
}

type claimID struct {
	scope string // the event's own Scope.Key
	id    int64
}

type claim struct {
	thread  int64
	outcome core.Outcome // zero until finished
	replyID int64
}

var _ core.State = (*Memory)(nil)

func NewMemory() *Memory { return &Memory{channels: map[string]*channel{}} }

// lookup returns the channel that s is in, and the key of s itself.
func (m *Memory) lookup(s core.Scope) (*channel, string, error) {
	key, err := s.Key()
	if err != nil {
		return nil, "", core.StateMismatch
	}
	s.Audience = core.ChannelAudience
	channelKey, err := s.Key()
	if err != nil {
		return nil, "", core.StateMismatch
	}
	c := m.channels[channelKey]
	if c == nil {
		c = &channel{claims: map[claimID]claim{}}
		m.channels[channelKey] = c
	}
	return c, key, nil
}

// whole is lookup for the cursor methods, which cover a whole channel.
func (m *Memory) whole(s core.Scope, id int64) (*channel, error) {
	if s.Audience != core.ChannelAudience || id < 0 {
		return nil, core.StateMismatch
	}
	c, _, err := m.lookup(s)
	return c, err
}

func (m *Memory) Cursor(s core.Scope) (int64, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.whole(s, 0)
	if err != nil {
		return 0, false, err
	}
	return c.cursor, c.hasCursor, nil
}

func (m *Memory) SetCursor(s core.Scope, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.whole(s, id)
	if err != nil {
		return err
	}
	c.cursor, c.hasCursor = max(c.cursor, id), true
	return nil
}

func (m *Memory) ResetCursor(s core.Scope, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.whole(s, id)
	if err != nil {
		return err
	}
	if c.hasCursor && id > c.cursor {
		return core.StateMismatch
	}
	c.cursor, c.hasCursor = id, true
	for k := range c.claims {
		if k.id > id {
			delete(c.claims, k)
		}
	}
	return nil
}

func (m *Memory) Claim(s core.Scope, id, threadRootID int64) (bool, error) {
	if id <= 0 || threadRootID < 0 || threadRootID >= id {
		return false, core.StateMismatch
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	c, key, err := m.lookup(s)
	if err != nil {
		return false, err
	}
	k := claimID{key, id}
	if _, taken := c.claims[k]; taken {
		return false, nil
	}
	if threadRootID == 0 {
		threadRootID = id // a reply to it starts a thread there
	}
	c.claims[k] = claim{thread: threadRootID}
	return true, nil
}

func (m *Memory) Finish(s core.Scope, id int64, o core.Outcome, replyID int64) error {
	if _, err := core.ParseOutcome(o.String()); err != nil ||
		replyID < 0 || (o == core.OutcomeReplied) != (replyID > 0) {
		return core.StateMismatch
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	c, key, err := m.lookup(s)
	if err != nil {
		return err
	}
	k := claimID{key, id}
	got, ok := c.claims[k]
	if !ok || got.outcome != 0 && (got.outcome != o || got.replyID != replyID) {
		return core.StateMismatch
	}
	got.outcome, got.replyID = o, replyID
	c.claims[k] = got
	return nil
}

func (m *Memory) RepliedInThread(s core.Scope, threadRootID int64) (bool, error) {
	if threadRootID <= 0 {
		return false, core.StateMismatch
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	c, key, err := m.lookup(s)
	if err != nil {
		return false, err
	}
	for k, v := range c.claims {
		if k.scope == key && v.thread == threadRootID && v.outcome == core.OutcomeReplied {
			return true, nil
		}
	}
	return false, nil
}
