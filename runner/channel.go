package runner

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/njdaniel/conch-agents/core"
)

// historyLimit is how many of the newest messages to read when answering. It is
// the most that Conch returns at once, so they come without a gap.
const historyLimit = 100

// channel is one Conch channel. A reader looks for messages and never waits for
// an answer, so that it sees a stop command at once. A worker answers them, one
// at a time and in order.
type channel struct {
	r     *Runner
	scope core.Scope
	log   *slog.Logger

	// Only the reader uses these.
	after      int64     // where the next page starts
	newest     int64     // the last message read
	suspect    bool      // look whether the channel's history went back
	checked    time.Time // when that was last done
	checkFails int       // how often that failed in a row
	checkAt    time.Time // when to try again after that
	empty      bool      // the channel has messages, but Conch shows none
	backTo     int64     // the newest message left when the history went back, or zero
	ahead      int64     // how far stop commands were looked for while nothing could be taken in

	noPostUntil time.Time // Conch refused a post. Only the worker uses it

	mu    sync.Mutex
	items []*item       // oldest first, from the first that isn't done
	saved int64         // the stored cursor
	wake  chan struct{} // tells the worker about a new item
}

// item is a message that has been read. The cursor passes it only once it and
// everything before it is done, in whatever order that happens.
type item struct {
	event   core.Event // only the id, once done
	ctx     context.Context
	cancel  context.CancelFunc
	started bool // the worker has it
	posting bool // too late to stop
	stopped bool // somebody asked for that
	done    bool
}

// run works until ctx ends or the channel can't be used any more.
func (c *channel) run(ctx context.Context) error {
	failures := 0
	for {
		found, err := c.findPlace(ctx)
		if err == nil {
			c.after, c.newest, c.saved = found, found, found
			c.checkFails, c.checkAt = 0, time.Time{}
			c.ahead, c.suspect, c.empty, c.items, c.wake = 0, true, false, nil, make(chan struct{}, 1)
			failures = 0
			err = c.both(ctx, c.read, c.work)
		}
		if ctx.Err() != nil {
			return nil
		}
		if severityOf(err) != passes {
			c.log.Error("channel stopped", "code", code(err))
			return err
		}
		c.log.Warn("channel restarted", "code", code(err))
		if err != historyWentBack {
			failures++
			sleep(ctx, core.Backoff(failures, retryAfter(err)))
		}
	}
}

// both runs two functions until one ends, then ends the other and waits for it.
func (c *channel) both(ctx context.Context, a, b func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ended := make(chan error, 2)
	for _, f := range []func(context.Context) error{a, b} {
		go func() {
			err := error(panicked) // if the application ends the goroutine
			defer func() { ended <- err }()
			err = f(ctx)
		}()
	}
	first := <-ended
	cancel()
	<-ended
	return first
}

// findPlace returns the stored cursor. A new channel starts after its newest
// message, because without a State nobody knows what was already answered.
//
// If the message at the cursor is gone and only older ones are left, the
// channel's history went back: the server was restored from a backup, and will
// use those ids again. What was posted between the restore and its discovery
// isn't answered, because nobody can tell it from what was there before.
func (c *channel) findPlace(ctx context.Context) (int64, error) {
	if c.backTo > 0 {
		if err := c.forget(); err != nil {
			return 0, err
		}
	}
	cursor, ok, err := c.r.c.State.Cursor(c.scope)
	if err != nil {
		return 0, err
	}
	newest, err := c.newestMessage(ctx)
	if err != nil {
		return 0, err
	}
	switch {
	case !ok:
		return newest, c.r.c.State.SetCursor(c.scope, newest)
	case newest == 0 && cursor > 0:
		// Perhaps the agent can no longer see what it once could. Forgetting
		// the claims could repeat answers, so do nothing.
		c.log.Warn("channel looks empty", "cursor", cursor)
	case newest < cursor:
		if err := c.confirmGone(ctx, cursor); err != nil {
			return 0, err
		}
		c.log.Warn("channel history went back", "cursor", cursor, "newest", newest)
		return newest, c.r.c.State.ResetCursor(c.scope, newest)
	}
	return cursor, nil
}

// confirmGone returns nil only if Conch says that a message it once had doesn't
// exist. One old answer must not erase claims: they stop a second reply.
func (c *channel) confirmGone(ctx context.Context, id int64) error {
	e, err := c.message(ctx, id)
	if err == nil && e != nil {
		return staleAnswer
	}
	return err
}

// forget makes the State fit a history that went back while the agent ran. The
// stored cursor can be behind that point, with claims after it. Messages that
// were waiting are recorded as dropped, because the cursor has to pass them.
func (c *channel) forget() error {
	for _, it := range c.items { // the reader and the worker have ended
		if !it.done && it.event.ID <= c.backTo {
			if err := c.drop(it.event, historyWentBack.Error()); err != nil {
				return err
			}
			it.done = true
		}
	}
	if err := c.r.c.State.SetCursor(c.scope, c.backTo); err != nil {
		return err
	}
	if err := c.r.c.State.ResetCursor(c.scope, c.backTo); err != nil {
		return err
	}
	c.log.Warn("channel history went back", "newest", c.backTo)
	c.backTo = 0
	return nil
}

// newestMessage returns an id, or zero for an empty channel.
func (c *channel) newestMessage(ctx context.Context) (int64, error) {
	recent, err := c.recent(ctx, 1)
	var id int64
	for _, e := range recent {
		if readable(e) && !c.inChannel(e) {
			return 0, &core.TransportError{Kind: core.TransportScopeChanged}
		}
		id = max(id, e.ID)
	}
	return id, err
}

func (c *channel) recent(ctx context.Context, limit int) ([]core.Event, error) {
	return call(ctx, func(ctx context.Context) ([]core.Event, error) {
		return c.r.c.Connection.transport.Recent(ctx, c.scope, limit)
	})
}

// member returns someone from the current member list. If they aren't in it,
// only the id is set, and listed is false.
func (c *channel) member(ctx context.Context, id int64) (p core.Principal, listed bool, err error) {
	members, err := c.members(ctx)
	for _, m := range members {
		if err == nil && m.ID == id {
			return m, true, nil
		}
	}
	return core.Principal{ID: id}, false, err
}

func (c *channel) members(ctx context.Context) ([]core.Principal, error) {
	return call(ctx, func(ctx context.Context) ([]core.Principal, error) {
		return c.r.c.Connection.transport.Members(ctx, c.scope)
	})
}

// checkEvery is how often to look for a restore that no failure announced.
const checkEvery = time.Minute

// checkHistory looks whether the channel's history went back.
func (c *channel) checkHistory(ctx context.Context) error {
	newest, err := c.newestMessage(ctx)
	if err != nil {
		return err
	}
	c.checked = time.Now()
	if newest == 0 && c.newest > 0 {
		// Restored to nothing, or hidden from the agent. The next message
		// tells, so keep looking.
		if !c.empty {
			c.log.Warn("channel looks empty", "newest", c.newest)
		}
		c.suspect, c.empty = true, true
		return nil
	}
	if newest < c.newest {
		if err := c.confirmGone(ctx, c.newest); err != nil {
			return err
		}
		c.backTo = newest
		return historyWentBack
	}
	c.suspect, c.empty = false, false
	return nil
}

// read is the reader's loop.
func (c *channel) read(ctx context.Context) error {
	failures := 0
	for {
		more, err := c.poll(ctx)
		wait := c.r.c.PollEvery
		switch {
		case ctx.Err() != nil:
			return nil
		case err == nil:
			failures = 0
			if more {
				continue
			}
		case err == historyWentBack || severityOf(err) != passes:
			return err
		default:
			c.suspect = true
			failures++
			wait = max(wait, core.Backoff(failures, retryAfter(err)))
			c.log.Warn("read failed", "code", code(err), "failures", failures)
		}
		sleep(ctx, wait)
	}
}

// poll reads one page. After an error it can be repeated: what it had already
// taken in is not taken in again.
func (c *channel) poll(ctx context.Context) (more bool, err error) {
	self, err := c.r.me(ctx)
	if err != nil {
		return false, err
	}
	if c.suspect || time.Since(c.checked) >= checkEvery {
		if !time.Now().Before(c.checkAt) {
			err := c.checkHistory(ctx)
			switch {
			case err == nil:
				c.checkFails = 0
			case err == historyWentBack || severityOf(err) != passes || errors.Is(err, core.TransportRateLimited):
				return false, err
			default:
				c.suspect = true // until a check passes, however long that takes
				c.checkFails++
				c.checkAt = time.Now().Add(core.Backoff(c.checkFails, retryAfter(err)))
				c.log.Warn("history not checked", "code", code(err), "failures", c.checkFails)
			}
		}
		if c.checkFails > 0 {
			// Nothing may be taken in until then, but people can still stop work.
			_, c.ahead, err = c.lookAhead(ctx, self, max(c.after, c.ahead))
			return false, err
		}
	}
	c.ahead = 0
	start := c.after
	page, err := call(ctx, func(ctx context.Context) (core.Page, error) {
		return c.r.c.Connection.transport.Events(ctx, c.scope, start)
	})
	if err != nil {
		return false, err
	}
	events := slices.DeleteFunc(slices.Clone(page.Events), func(e core.Event) bool { return e.ID <= start })
	slices.SortStableFunc(events, func(a, b core.Event) int { return cmp.Compare(a.ID, b.ID) })

	// Stop commands first, before anything on this page can start.
	stops, err := c.stopCommands(ctx, self, events)
	c.stop(self, stops)
	if err != nil {
		return false, err
	}
	ahead, looked := c.after, time.Now()
	if n := len(events); n > 0 {
		ahead = events[n-1].ID
	}
	for _, e := range events {
		if e.ID <= c.after {
			continue // a repeat
		}
		// Taking a message can need a lookup, and a page has many messages.
		// Don't let a stop command wait for them all.
		if time.Since(looked) >= c.r.c.PollEvery {
			var more []core.Event
			// An error will show again when these are read in their turn.
			more, ahead, _ = c.lookAhead(ctx, self, ahead)
			stops, looked = append(stops, more...), time.Now()
		}
		if err := c.take(ctx, self, e, stops); err != nil {
			return false, err
		}
		c.after, c.newest = e.ID, e.ID
	}
	// NextAfter passes messages that the page left out. It is never stored.
	c.after = max(c.after, page.NextAfter)
	// A page without news is no reason to hurry, even if it promises more.
	return len(events) > 0 && page.NextAfter > start, c.saveCursor()
}

// lookAhead obeys stop commands that came after the page being taken. The
// messages will be read again in their turn. It returns the commands, and how
// far it looked.
func (c *channel) lookAhead(ctx context.Context, self core.Principal, after int64) ([]core.Event, int64, error) {
	page, err := call(ctx, func(ctx context.Context) (core.Page, error) {
		return c.r.c.Connection.transport.Events(ctx, c.scope, after)
	})
	if err != nil {
		return nil, after, err
	}
	stops, err := c.stopCommands(ctx, self, page.Events)
	c.stop(self, stops)
	if err != nil {
		return stops, after, err
	}
	for _, e := range page.Events {
		after = max(after, e.ID)
	}
	return stops, after, nil
}

// readable reports whether the transport understood a message.
func readable(e core.Event) bool {
	return e.ID > 0 && e.Scope.Validate() == nil && e.Author.ID > 0 &&
		e.ThreadRootID >= 0 && e.ThreadRootID < e.ID && !e.CreatedAt.IsZero()
}

// inChannel reports whether a readable message belongs to this channel. If one
// doesn't, the channel's name now means another channel.
func (c *channel) inChannel(e core.Event) bool {
	e.Scope.Audience = core.ChannelAudience
	return e.Scope == c.scope
}

// mayCount reports whether a stop command could end anything, if its author is
// a person. One that can't, or is too old, isn't worth waiting for the member
// list: that could hold up the reader for ever.
func (c *channel) mayCount(self core.Principal, e core.Event) bool {
	if e.Author.Kind == core.KindAgent {
		return false
	}
	e.Author.Kind = core.KindHuman // Conch may not have said
	switch c.r.c.Rules.Decide(self, core.TriggerInput{Event: e, Now: time.Now()}) {
	case core.IgnoredInvalid, core.IgnoredOwn, core.IgnoredRemoved, core.IgnoredWhisper, core.IgnoredNet,
		core.IgnoredTooOld, core.IgnoredFuture:
		return false
	}
	return true
}

// stopCommands returns the stop commands among events that aren't too old, with
// their authors from the member list. Authors who aren't in it can only stop
// their own requests, and so can everyone if the list can't be read. People's
// commands for their own requests are obeyed before it is.
func (c *channel) stopCommands(ctx context.Context, self core.Principal, events []core.Event) ([]core.Event, error) {
	var stops []core.Event
	for _, e := range events {
		if !readable(e) || !c.inChannel(e) || c.r.c.Rules.Command(self, e.Text) != core.CommandStop || !c.mayCount(self, e) {
			continue
		}
		e.Author.Guest = true
		stops = append(stops, e)
	}
	if len(stops) == 0 {
		return nil, nil
	}
	c.stop(self, stops)
	members, err := c.members(ctx) // once, however many commands there are
	if err != nil {
		return stops, err
	}
	for i := range stops {
		for _, m := range members {
			if m.ID == stops[i].Author.ID {
				stops[i].Author = m
			}
		}
	}
	return stops, nil
}

// stop ends the work that these commands cover, unless it is already posting.
func (c *channel) stop(self core.Principal, stops []core.Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, it := range c.items {
		if !it.done && !it.posting && !it.stopped && c.covered(self, stops, it.event) {
			it.stopped = true
			it.cancel()
			c.log.Info("stopped", "event", it.event.ID)
		}
	}
}

func (c *channel) covered(self core.Principal, stops []core.Event, e core.Event) bool {
	return slices.ContainsFunc(stops, func(s core.Event) bool {
		return c.r.c.Rules.MayStop(self, s, e, time.Now())
	})
}

// take puts a message in the queue if it may need an answer, and is otherwise
// done with it.
func (c *channel) take(ctx context.Context, self core.Principal, e core.Event, stops []core.Event) error {
	if !readable(e) {
		c.log.Warn("unreadable message skipped", "event", e.ID)
		c.add(ctx, core.Event{ID: e.ID}, true, false)
		return nil
	}
	if !c.inChannel(e) {
		return &core.TransportError{Kind: core.TransportScopeChanged}
	}
	if c.r.c.Rules.Command(self, e.Text) == core.CommandStop { // from anyone
		c.add(ctx, e, true, false)
		return nil
	}
	in := core.TriggerInput{Event: e, Now: time.Now()}
	d := c.r.c.Rules.Decide(self, in)
	// An answer that is still being written may make this thread one that the
	// agent has replied in. Agents' turns are counted only when answering. The
	// worker decides again, so nothing is answered on this decision alone.
	later := d == core.IgnoredAgentTurns ||
		d == core.IgnoredMissingRoot && c.r.c.Rules.AnyRepliedThread && c.threadWaits(e)
	if !later && !d.Invoked() {
		var err error
		if d, err = c.decide(ctx, self, in); err != nil {
			return err
		}
		if !d.Invoked() && d != core.IgnoredAgentTurns {
			c.add(ctx, e, true, false)
			return nil
		}
	}
	why := ""
	all, theirs := c.waiting(e.Author.ID)
	if all >= c.r.c.Limits.Queue {
		why = "queue_full"
	} else if theirs >= max(1, c.r.c.Limits.Queue/4) {
		why = "person_waiting" // leave room for others
	} else if !c.r.allowTrigger(e.Author.ID) {
		why = "person_limit"
	}
	if why != "" {
		if err := c.drop(e, why); err != nil {
			return err
		}
		c.add(ctx, e, true, false)
		return nil
	}
	c.add(ctx, e, false, c.covered(self, stops, e))
	return nil
}

// decide applies the trigger rules, and looks up a thread's first message or
// the State only if the answer depends on it.
func (c *channel) decide(ctx context.Context, self core.Principal, in core.TriggerInput) (core.Decision, error) {
	rules, e := c.r.c.Rules, in.Event
	d := rules.Decide(self, in)
	if d == core.IgnoredMissingRoot && rules.AnyRepliedThread {
		var err error
		if in.Replied, err = c.r.c.State.RepliedInThread(e.Scope, e.ThreadRootID); err != nil {
			return 0, err
		}
		d = rules.Decide(self, in)
	}
	if d == core.IgnoredMissingRoot {
		root, err := c.message(ctx, e.ThreadRootID)
		if err != nil {
			return 0, err
		}
		in.Root = root
		d = rules.Decide(self, in)
	}
	return d, nil
}

// message returns one message as it is now, or nil if Conch says there is none.
func (c *channel) message(ctx context.Context, id int64) (*core.Event, error) {
	e, err := call(ctx, func(ctx context.Context) (*core.Event, error) {
		return c.r.c.Connection.transport.Event(ctx, c.scope, id)
	})
	if errors.Is(err, core.TransportNotFound) {
		return nil, nil
	}
	return e, err
}

// add records a message that was read. Those that are already done need no
// place of their own if the one before is done too.
func (c *channel) add(ctx context.Context, e core.Event, done, stopped bool) {
	it := &item{event: e, done: done, stopped: stopped}
	if done {
		it.event = core.Event{ID: e.ID}
	} else {
		it.ctx, it.cancel = context.WithCancel(ctx)
		if stopped {
			it.cancel()
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if n := len(c.items); done && n > 0 && c.items[n-1].done {
		c.items[n-1] = it
		return
	}
	c.items = append(c.items, it)
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// waiting is how many messages are in the queue, and how many of them are from
// one author.
func (c *channel) waiting(author int64) (all, theirs int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, it := range c.items {
		if !it.done && !it.started {
			all++
			if it.event.Author.ID == author {
				theirs++
			}
		}
	}
	return all, theirs
}

// threadWaits reports whether an earlier message in e's thread isn't done yet.
func (c *channel) threadWaits(e core.Event) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return e.ThreadRootID != 0 && slices.ContainsFunc(c.items, func(it *item) bool {
		return !it.done && it.event.Scope == e.Scope && it.event.RootID() == e.ThreadRootID
	})
}

// next hands the oldest waiting message to the worker, or returns nil. It
// doesn't ask that everything before it be done.
func (c *channel) next() *item {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, it := range c.items {
		if !it.done && !it.started {
			it.started = true
			return it
		}
	}
	return nil
}

// putBack makes a message wait again, in its old place.
func (c *channel) putBack(it *item) {
	c.mu.Lock()
	defer c.mu.Unlock()
	it.started = false
}

// finished marks an item done, which may let the cursor move.
func (c *channel) finished(it *item) {
	c.mu.Lock()
	it.done, it.event = true, core.Event{ID: it.event.ID}
	it.cancel()
	c.mu.Unlock()
	if err := c.saveCursor(); err != nil {
		c.log.Error("cursor not stored", "code", code(err)) // the reader tries again
	}
}

// saveCursor stores the id of the last message before the first unfinished one.
func (c *channel) saveCursor() error {
	c.mu.Lock()
	id, n := c.saved, 0
	for n < len(c.items) && c.items[n].done {
		id = c.items[n].event.ID
		n++
	}
	saved := c.saved
	c.mu.Unlock()
	if id <= saved {
		return nil
	}
	if err := c.r.c.State.SetCursor(c.scope, id); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.saved = max(c.saved, id)
	for len(c.items) > 0 && c.items[0].done && c.items[0].event.ID <= c.saved {
		c.items = c.items[1:]
	}
	return nil
}

func (c *channel) isStopped(it *item) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return it.stopped
}

// startPosting reports whether a reply may be posted. After it, a stop command
// is too late; before it, a stop command always wins.
func (c *channel) startPosting(it *item) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	it.posting = !it.stopped
	return it.posting
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

func retryAfter(err error) time.Duration {
	var e *core.TransportError
	if errors.As(err, &e) {
		return e.RetryAfter
	}
	return 0
}
