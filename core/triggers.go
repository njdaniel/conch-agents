package core

import (
	"strings"
	"time"
)

// DefaultMaxAge is how old a message may be and still be answered, if
// TriggerRules doesn't say. Conch uses the same limit for its own bots.
const DefaultMaxAge = 10 * time.Minute

// TriggerRules says which messages an agent answers. The zero value is the
// default: a person's recent message to the whole channel that mentions the
// agent, or that replies in a thread whose first message did.
type TriggerRules struct {
	// CommandPrefix also invokes the agent, when a message is exactly this or
	// starts with it and a space. Case matters. Empty means no prefix.
	CommandPrefix string
	// MaxAge is DefaultMaxAge if zero. A negative one refuses everything.
	MaxAge time.Duration
	// AnyRepliedThread also counts every reply in a thread that the agent has
	// answered in. One mention partway through a thread then sends all of its
	// later messages to the agent.
	AnyRepliedThread bool
	Whispers         bool
	Nets             bool
	// MaxAgentTurns lets other agents invoke this one, and is the most agent
	// messages there may be in a row, this agent's answer included. Below two,
	// other agents are ignored. A row ends when a person speaks.
	MaxAgentTurns int
}

// TriggerInput is what a decision depends on. The caller looks it all up.
type TriggerInput struct {
	Event Event
	Now   time.Time
	// Root is the first message of the event's thread, as it reads now. It may
	// be nil until Decide returns IgnoredMissingRoot.
	Root *Event
	// Replied is State.RepliedInThread for the event's thread. Only
	// TriggerRules.AnyRepliedThread uses it.
	Replied bool
	// Earlier is used only if the event's author is another agent. It is an
	// unbroken run of the channel's messages up to the event, in any order,
	// with this agent's own. If it is too short to show a person speaking, the
	// event is ignored.
	Earlier []Event
}

// Decision is whether an event invokes the agent, and why. It is safe to log.
// The zero value is invalid and doesn't invoke.
type Decision uint8

const (
	InvokedByCommand Decision = iota + 1
	InvokedByMention
	InvokedByThread

	IgnoredInvalid       // the event, the time or the agent's own identity is malformed
	IgnoredOwn           // the agent wrote it
	IgnoredRemoved       // Conch has replaced the text
	IgnoredWhisper       // whispers are off
	IgnoredNet           // nets are off
	IgnoredUnknownAuthor // Conch didn't say whether a person or an agent wrote it
	IgnoredAgent         // answering agents is off
	IgnoredTooOld
	IgnoredFuture       // its time is too far ahead: one of the clocks is wrong
	IgnoredNotAddressed // nothing in it, or in its thread, invokes the agent
	IgnoredAgentTurns   // too many agent messages since a person spoke

	// IgnoredMissingRoot means that the answer depends on Root, which is nil or
	// another message. Fetch it and decide again. If Conch can't be reached,
	// don't move the cursor past the event. If Conch says there is no such
	// message, this is final.
	IgnoredMissingRoot
)

var decisions = [...]string{
	InvokedByCommand:     "command",
	InvokedByMention:     "mention",
	InvokedByThread:      "thread",
	IgnoredInvalid:       "ignored_invalid",
	IgnoredOwn:           "ignored_own",
	IgnoredRemoved:       "ignored_removed",
	IgnoredWhisper:       "ignored_whisper",
	IgnoredNet:           "ignored_net",
	IgnoredUnknownAuthor: "ignored_unknown_author",
	IgnoredAgent:         "ignored_agent",
	IgnoredTooOld:        "ignored_too_old",
	IgnoredFuture:        "ignored_future",
	IgnoredNotAddressed:  "ignored_not_addressed",
	IgnoredAgentTurns:    "ignored_agent_turns",
	IgnoredMissingRoot:   "ignored_missing_root",
}

func (d Decision) String() string { return name(decisions[:], uint8(d)) }

// Invoked reports whether the agent should answer.
func (d Decision) Invoked() bool {
	return d == InvokedByCommand || d == InvokedByMention || d == InvokedByThread
}

// Decide applies the rules to one event. self is the agent, from
// Transport.Identity, with its current name.
//
// It doesn't know what was already answered: claim an event before acting on it.
func (r TriggerRules) Decide(self Principal, in TriggerInput) Decision {
	e := in.Event
	if self.ID <= 0 || self.Kind != KindAgent || !wellFormed(e) || e.CreatedAt.IsZero() || in.Now.IsZero() {
		return IgnoredInvalid
	}
	if d := r.eligible(self, e); d != 0 {
		return d
	}
	if d := r.checkAge(in.Now, e.CreatedAt); d != 0 {
		return d
	}
	d := r.addressed(self, in)
	if d.Invoked() && e.Author.Kind == KindAgent && !r.withinAgentTurns(e, in.Earlier) {
		return IgnoredAgentTurns
	}
	return d
}

// wellFormed also refuses an id of zero: a thread's root comes before its replies.
func wellFormed(e Event) bool {
	return e.Author.ID > 0 && e.ThreadRootID >= 0 && e.ThreadRootID < e.ID &&
		e.Scope.Validate() == nil
}

// eligible returns why the agent must ignore a message whatever it says, or
// zero. A thread's root has to pass too, or it could invoke the agent through
// its replies when it couldn't by itself.
func (r TriggerRules) eligible(self Principal, e Event) Decision {
	switch {
	case e.Author.ID == self.ID:
		return IgnoredOwn
	case e.Removed:
		return IgnoredRemoved
	case strings.HasPrefix(string(e.Scope.Audience), whisperPrefix) && !r.Whispers:
		return IgnoredWhisper
	case strings.HasPrefix(string(e.Scope.Audience), netPrefix) && !r.Nets:
		return IgnoredNet
	}
	switch e.Author.Kind {
	case KindHuman:
		return 0
	case KindAgent:
		if r.MaxAgentTurns < 2 {
			return IgnoredAgent
		}
		return 0
	}
	return IgnoredUnknownAuthor
}

// checkAge allows a message to be ahead by as much as it may be behind, because
// two clocks never agree exactly.
func (r TriggerRules) checkAge(now, created time.Time) Decision {
	limit := r.MaxAge
	if limit == 0 {
		limit = DefaultMaxAge
	}
	age := now.Sub(created)
	switch {
	case limit < 0 || age > limit:
		return IgnoredTooOld
	case age < -limit:
		return IgnoredFuture
	}
	return 0
}

func (r TriggerRules) addressed(self Principal, in TriggerInput) Decision {
	e := in.Event
	if d := r.invokes(self, e.Text); d != 0 {
		return d
	}
	if e.ThreadRootID == 0 {
		return IgnoredNotAddressed
	}
	if r.AnyRepliedThread && in.Replied {
		return InvokedByThread
	}
	root := in.Root
	if root == nil || root.ID != e.ThreadRootID {
		return IgnoredMissingRoot
	}
	if !wellFormed(*root) || root.ThreadRootID != 0 || root.Scope != e.Scope ||
		r.eligible(self, *root) != 0 || r.invokes(self, root.Text) == 0 {
		return IgnoredNotAddressed
	}
	return InvokedByThread
}

// invokes returns how the text itself invokes the agent, or zero.
func (r TriggerRules) invokes(self Principal, text string) Decision {
	if r.CommandPrefix != "" {
		rest, ok := strings.CutPrefix(strings.TrimSpace(text), r.CommandPrefix)
		if ok && (rest == "" || rest[0] == ' ') {
			return InvokedByCommand
		}
	}
	if Mentions(text, self.Name) {
		return InvokedByMention
	}
	return 0
}

// withinAgentTurns reports whether an answer to e would keep the row of agent
// messages within the cap. It has to find a person who spoke before the row, so
// missing history can only make it refuse.
//
// In a thread, only that thread counts, so talk elsewhere doesn't extend it.
// Outside one the whole channel counts, or an agent that starts a new thread
// each time would never reach the cap.
func (r TriggerRules) withinAgentTurns(e Event, earlier []Event) bool {
	counts := func(m Event) bool {
		return m.ID < e.ID && m.Scope == e.Scope &&
			(e.ThreadRootID == 0 || m.RootID() == e.ThreadRootID)
	}
	var person int64
	for _, m := range earlier {
		if counts(m) && m.Author.Kind == KindHuman {
			person = max(person, m.ID)
		}
	}
	if person <= 0 {
		return false
	}
	turns := 2 // e, and the answer
	for _, m := range earlier {
		if counts(m) && m.ID > person {
			turns++
		}
	}
	return turns <= r.MaxAgentTurns
}
