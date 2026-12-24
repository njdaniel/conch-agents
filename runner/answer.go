package runner

import (
	"context"
	"errors"
	"time"

	"github.com/njdaniel/conch-agents/core"
)

// work is the worker's loop. A message whose turn failed before its claim is
// tried again, until it is too old to answer.
func (c *channel) work(ctx context.Context) error {
	failures := 0
	for ctx.Err() == nil {
		it := c.next()
		if it == nil {
			select {
			case <-c.wake:
			case <-ctx.Done():
			}
			continue
		}
		err := c.handle(ctx, it)
		if err == nil || ctx.Err() != nil {
			failures = 0
			continue
		}
		if severityOf(err) != passes {
			return err
		}
		c.putBack(it)
		failures++
		c.log.Warn("not claimed yet", "event", it.event.ID, "code", code(err), "failures", failures)
		sleep(ctx, core.Backoff(failures, retryAfter(err)))
	}
	return nil
}

// handle takes one message through to its end. An error means that nothing was
// claimed for sure, so it may be called again. The claim itself decides whether
// anything happens then.
func (c *channel) handle(ctx context.Context, it *item) error {
	select {
	case c.r.slots <- struct{}{}:
		defer func() { <-c.r.slots }()
	case <-it.ctx.Done():
	}
	p, err := c.prepare(it.ctx, it.event)
	if ctx.Err() != nil {
		return nil // shutting down before the claim: a restart will answer
	}
	if c.isStopped(it) {
		err := c.drop(it.event, "stopped")
		if err == nil {
			c.finished(it)
		}
		return err
	}
	if err != nil {
		return err
	}
	if !p.decision.Invoked() {
		c.log.Info("not answered", "event", it.event.ID, "code", p.decision.String())
		c.finished(it)
		return nil
	}

	fresh, err := c.r.c.State.Claim(p.event.Scope, p.event.ID, p.event.ThreadRootID)
	if err != nil {
		return err
	}
	if fresh {
		outcome, replyID, why := c.answer(ctx, it, p)
		c.finish(p.event, outcome, replyID, why)
	} else {
		c.log.Info("already claimed", "event", it.event.ID)
	}
	c.finished(it)
	return nil
}

// drop records that a message won't be answered.
func (c *channel) drop(e core.Event, why string) error {
	fresh, err := c.r.c.State.Claim(e.Scope, e.ID, e.ThreadRootID)
	if fresh && err == nil {
		c.finish(e, core.OutcomeDropped, 0, why)
	}
	return err
}

// finish stores how a claimed message ended. If that fails, the claim still
// stands, so it won't be answered again.
func (c *channel) finish(e core.Event, o core.Outcome, replyID int64, why string) {
	c.log.Info("finished", "event", e.ID, "author", e.Author.ID, "outcome", o.String(), "reply", replyID, "code", why)
	if err := c.r.c.State.Finish(e.Scope, e.ID, o, replyID); err != nil {
		c.log.Error("outcome not stored", "event", e.ID, "code", code(err))
	}
}

// prepared is what has to be read before a claim, so that a failure to read it
// loses nothing.
type prepared struct {
	event    core.Event // as it is now, with its author from the member list
	recent   []core.Event
	decision core.Decision
}

func (c *channel) prepare(ctx context.Context, e core.Event) (prepared, error) {
	self := c.r.lastSelf()
	// Before anything that can fail, so that a message isn't retried for ever.
	if d := c.r.c.Rules.Decide(self, core.TriggerInput{Event: e, Now: time.Now()}); d == core.IgnoredTooOld {
		return prepared{event: e, decision: d}, nil
	}
	author, listed, err := c.member(ctx, e.Author.ID)
	if err != nil {
		return prepared{}, err
	}
	recent, err := c.recent(ctx, historyLimit)
	if err != nil {
		return prepared{}, err
	}
	// It may have been edited or removed while it waited.
	var now *core.Event
	for i := range recent {
		if recent[i].ID == e.ID {
			now = &recent[i]
		}
	}
	if now == nil {
		if now, err = c.message(ctx, e.ID); err != nil {
			return prepared{}, err
		}
	}
	if now == nil || !readable(*now) || now.Scope != e.Scope || now.ThreadRootID != e.ThreadRootID ||
		now.Author.ID != e.Author.ID {
		return prepared{event: e, decision: core.IgnoredRemoved}, nil
	}
	e = *now
	if listed {
		e.Author = author
	}
	if c.r.c.Rules.Command(self, e.Text) == core.CommandStop {
		return prepared{event: e, decision: core.IgnoredNotAddressed}, nil // edited into one
	}
	d, err := c.decide(ctx, self, core.TriggerInput{Event: e, Now: time.Now(), Earlier: unbroken(recent, e.ID)})
	if err != nil {
		return prepared{}, err
	}
	e.Author = author // without a listed author, only the id: they can see nothing
	return prepared{e, recent, d}, nil
}

// unbroken returns the messages that lead up to one, without a gap. If there was
// one that couldn't be read, only those after it count: it may hide an agent's.
func unbroken(recent []core.Event, id int64) []core.Event {
	var gap int64
	reaches := false
	for _, e := range recent {
		switch {
		case e.ID <= 0:
			return nil // no telling where it belongs
		case e.ID < id && !readable(e):
			gap = max(gap, e.ID)
		case e.ID == id:
			reaches = true
		}
	}
	if !reaches {
		return nil
	}
	var out []core.Event
	for _, e := range recent {
		if e.ID > gap && e.ID < id {
			out = append(out, e)
		}
	}
	return out
}

// postPause is how long not to ask the model in a channel after Conch refused a
// post to it. Until that is allowed again, people's messages would go to the
// model for nothing. Conch allows whispers and nets separately, so they neither
// start a pause nor heed one.
const postPause = time.Minute

// answer does everything after the claim. Whatever goes wrong is final.
func (c *channel) answer(ctx context.Context, it *item, p prepared) (core.Outcome, int64, string) {
	limits := c.r.c.Limits
	if len(p.event.Text) > limits.RequestBytes {
		return core.OutcomeDropped, 0, "request_too_long"
	}
	if !c.r.allowReply() {
		return core.OutcomeDropped, 0, "reply_limit"
	}
	wide := p.event.Scope.Audience == core.ChannelAudience
	var text string
	if c.r.c.Rules.Command(c.r.lastSelf(), p.event.Text) == core.CommandModel {
		text = c.r.c.Model.Disclosure() // free, so it also tries whether posting works again
	} else if wide && time.Now().Before(c.noPostUntil) {
		return core.OutcomeDropped, 0, "may_not_post"
	} else {
		result, err := c.ask(it.ctx, core.Invocation{
			Trigger: p.event,
			Context: core.BoundContext(p.event, p.event.Author, p.recent, limits.Context),
		})
		switch {
		case ctx.Err() != nil:
			return core.OutcomeFailed, 0, "shutdown"
		case c.isStopped(it):
			return core.OutcomeDropped, 0, "stopped"
		case err != nil:
			return core.OutcomeFailed, 0, code(err)
		case result.Reply == nil:
			return core.OutcomeDropped, 0, "no_reply"
		}
		text = result.Reply.Text
	}
	if text = core.CutReply(text, limits.ReplyBytes); text == "" {
		return core.OutcomeDropped, 0, "empty_reply"
	}
	if !c.startPosting(it) {
		return core.OutcomeDropped, 0, "stopped"
	}
	// Only one attempt, ever: after an error it may still have been posted.
	id, err := call(ctx, func(ctx context.Context) (int64, error) {
		return c.r.c.Connection.transport.Reply(ctx, p.event, core.Reply{Text: text})
	})
	if wide && err == nil {
		c.noPostUntil = time.Time{}
	} else if wide && errors.Is(err, core.TransportForbidden) {
		c.noPostUntil = time.Now().Add(postPause)
		c.log.Error("not allowed to post", "event", p.event.ID, "pause", postPause)
	}
	if err != nil {
		return core.OutcomeFailed, 0, code(err)
	}
	if id <= 0 {
		return core.OutcomeFailed, 0, core.TransportBadResponse.Error()
	}
	return core.OutcomeReplied, id, "posted"
}

// ask calls the application within the time limit. An answer that comes after
// it is discarded. A panic ends only this message, and its text, which may hold
// anything, isn't logged.
func (c *channel) ask(ctx context.Context, in core.Invocation) (result core.Result, err error) {
	ctx, cancel := context.WithTimeout(ctx, c.r.c.Limits.HandleTimeout)
	defer cancel()
	defer func() {
		if recover() != nil {
			result, err = core.Result{}, panicked
		}
	}()
	result, err = c.r.c.Agent.Handle(ctx, in)
	if ctx.Err() != nil {
		return core.Result{}, ctx.Err()
	}
	return result, err
}
