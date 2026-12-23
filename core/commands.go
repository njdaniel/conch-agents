package core

import (
	"strings"
	"time"
	"unicode/utf8"
)

// Command is a fixed request that code answers, never the model. The zero value
// is none.
type Command uint8

const (
	CommandStop  Command = iota + 1 // "stop": give up on work in this Scope
	CommandModel                    // "model": say which model answers, and where
)

// Command returns the fixed command that a text is: the agent's mention or the
// command prefix, a space, and one word, with nothing else but a final "." or
// "!". Letter case doesn't matter in the word. It doesn't look at who wrote it.
func (r TriggerRules) Command(self Principal, text string) Command {
	text = strings.TrimSpace(text)
	rest, ok := "", false
	if after, at := strings.CutPrefix(text, "@"); at && self.Name != "" {
		rest, ok = cutName(after, self.Name)
	}
	if !ok && r.CommandPrefix != "" {
		rest, ok = strings.CutPrefix(text, r.CommandPrefix)
	}
	word := strings.TrimLeftFunc(rest, isBoundarySpace)
	if !ok || word == rest {
		return 0
	}
	switch word = strings.TrimRight(word, ".!"); {
	case strings.EqualFold(word, "stop"):
		return CommandStop
	case strings.EqualFold(word, "model"):
		return CommandModel
	}
	return 0
}

func isBoundarySpace(r rune) bool {
	return isBoundary(r) && (r >= utf8.RuneSelf || !strings.ContainsRune(`.,!?;:'"()[]{}<>`, r))
}

// MayStop reports whether stop, a message that is CommandStop, ends the work
// that trigger started. The rules are:
//   - Only a person can stop work, and only with a message that the agent could
//     answer: so not a whisper if whispers are off, nor an old message.
//   - It covers earlier requests in exactly its own Scope. Someone in the
//     channel doesn't learn of, or end, work in a whisper.
//   - A member can stop anyone's request there. A guest can stop only their own.
//
// stop.Author must come from the channel's current member list. If they aren't
// in it, set Guest, so that they can stop only their own.
func (r TriggerRules) MayStop(self Principal, stop, trigger Event, now time.Time) bool {
	return self.ID > 0 && self.Kind == KindAgent && wellFormed(stop) &&
		r.eligible(self, stop) == 0 && stop.Author.Kind == KindHuman &&
		!stop.CreatedAt.IsZero() && !now.IsZero() && r.checkAge(now, stop.CreatedAt) == 0 &&
		stop.Scope == trigger.Scope && trigger.ID < stop.ID &&
		(!stop.Author.Guest || stop.Author.ID == trigger.Author.ID)
}
