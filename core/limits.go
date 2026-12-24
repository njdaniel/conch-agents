package core

import (
	"math"
	"time"
)

// Limits bounds what one agent process does. Every field but Context is
// required: a missing limit isn't permission.
type Limits struct {
	Concurrent        int // events being answered at once, in all channels together
	Queue             int // events waiting in one channel; more are dropped. One person may have a quarter of it
	RepliesPerMinute  int // in all channels together
	TriggersPerPerson int // for one author in all channels, in each minute of reading, not of writing
	RequestBytes      int // the longest message that is answered
	Context           ContextLimits
	// ReplyBytes is where a reply is cut, with a note that it was. Set it well
	// above what the model's output limit allows.
	ReplyBytes int
	// HandleTimeout is for one whole Agent.Handle. It must cover loading the
	// model, which can take longer than the answer. Make it some seconds longer
	// than the provider's own limit, which then passes first.
	HandleTimeout time.Duration
}

// DefaultLimits suits a small community and one local model.
func DefaultLimits() Limits {
	return Limits{
		Concurrent:        4,
		Queue:             16,
		RepliesPerMinute:  20,
		TriggersPerPerson: 6,
		RequestBytes:      8 << 10,
		Context:           ContextLimits{Messages: 50, Bytes: 16 << 10},
		ReplyBytes:        16 << 10,
		HandleTimeout:     2 * time.Minute,
	}
}

// LimitError says that a limit is missing or impossible.
type LimitError uint8

const (
	BadConcurrent LimitError = iota + 1
	BadQueue
	BadRepliesPerMinute
	BadTriggersPerPerson
	BadRequestBytes
	BadContext
	BadReplyBytes
	BadHandleTimeout
)

var limitErrors = [...]string{
	BadConcurrent:        "bad_concurrent",
	BadQueue:             "bad_queue",
	BadRepliesPerMinute:  "bad_replies_per_minute",
	BadTriggersPerPerson: "bad_triggers_per_person",
	BadRequestBytes:      "bad_request_bytes",
	BadContext:           "bad_context",
	BadReplyBytes:        "bad_reply_bytes",
	BadHandleTimeout:     "bad_handle_timeout",
}

func (e LimitError) Error() string { return "limits: " + name(limitErrors[:], uint8(e)) }

// Bounds that keep a reply's note about a cut honest: see CutReply.
const (
	minReplyBytes = 256
	maxReplyBytes = MaxReplyBytes / 4
)

// Validate reports the first bad limit.
func (l Limits) Validate() error {
	switch {
	case l.Concurrent <= 0:
		return BadConcurrent
	case l.Queue <= 0:
		return BadQueue
	case l.RepliesPerMinute <= 0:
		return BadRepliesPerMinute
	case l.TriggersPerPerson <= 0:
		return BadTriggersPerPerson
	case l.RequestBytes <= 0:
		return BadRequestBytes
	case l.Context.Messages < 0 || l.Context.Bytes < 0:
		return BadContext
	case l.ReplyBytes < minReplyBytes || l.ReplyBytes > maxReplyBytes:
		return BadReplyBytes
	case l.HandleTimeout <= 0:
		return BadHandleTimeout
	}
	return nil
}

const cutNote = "\n\n[This answer was too long and has been cut here.]"

// CutReply is CleanReply, but says so if it had to cut: a sentence that stops
// early can mean the opposite of the whole one. maxBytes includes the note.
func CutReply(text string, maxBytes int) string {
	clean := CleanReply(text, MaxReplyBytes)
	// Cleaning can make a text up to three times as long, so CleanReply may
	// have cut anything over a third of its own limit.
	if len(clean) <= maxBytes && len(text) <= MaxReplyBytes/3 {
		return clean
	}
	if clean = CleanReply(clean, maxBytes-len(cutNote)); clean == "" {
		return ""
	}
	return clean + cutNote
}

// RateWindow allows a number of uses in any stretch of time, for each key. The
// zero value allows none. It isn't safe for concurrent use.
type RateWindow struct {
	most   int
	window time.Duration
	uses   map[int64][]time.Time // oldest first
}

func NewRateWindow(most int, window time.Duration) *RateWindow {
	return &RateWindow{most, window, map[int64][]time.Time{}}
}

// Allow counts one use, unless there have been too many. A refused one doesn't
// count.
func (w *RateWindow) Allow(key int64, now time.Time) bool {
	for k, uses := range w.uses { // all keys, so that old ones don't pile up
		old := 0
		for old < len(uses) && now.Sub(uses[old]) >= w.window {
			old++
		}
		if old == len(uses) {
			delete(w.uses, k)
		} else {
			w.uses[k] = uses[old:]
		}
	}
	if len(w.uses[key]) >= w.most {
		return false
	}
	w.uses[key] = append(w.uses[key], now)
	return true
}

const (
	firstBackoff  = time.Second
	maxBackoff    = time.Minute
	maxRetryAfter = 5 * time.Minute
)

// Backoff is how long to wait after a number of failures in a row. It is never
// less than retryAfter, except that a server can't ask for over five minutes.
func Backoff(failures int, retryAfter time.Duration) time.Duration {
	wait := maxBackoff
	if failures < 7 {
		wait = min(firstBackoff<<max(failures-1, 0), maxBackoff)
	}
	return max(wait, min(retryAfter, maxRetryAfter))
}

// Day numbers the days for a daily limit. A day starts at midnight UTC.
func Day(t time.Time) int64 {
	return int64(math.Floor(float64(t.Unix()) / 86400))
}

// What a model server adds around the text, such as role markers. Too low a
// guess can't break a budget, because the real count is charged afterwards.
const (
	requestOverhead = 256
	messageOverhead = 16
	// maxCount keeps a nonsense count from overflowing a sum.
	maxCount = 1 << 40
)

// InputBytes is the size of a request's text.
func (r ChatRequest) InputBytes() int {
	n := len(r.System)
	for _, m := range r.Messages {
		n += len(m.Text)
	}
	return n
}

// ReserveTokens is the most that a call should use. A token is at least one
// byte, so the size of the text is an upper limit for any tokenizer.
func ReserveTokens(r ChatRequest) int64 {
	return int64(r.InputBytes()) + requestOverhead + messageOverhead*int64(len(r.Messages)) +
		int64(max(r.MaxOutputTokens, 0))
}

// ChargeTokens is what to charge for a call that was answered. A server that
// reports less than the text can have needed is charged an estimate, and one
// that reports nothing is charged the whole reservation.
func ChargeTokens(r ChatRequest, a ChatResponse) int64 {
	in, out := estimateTokens(r.InputBytes()), estimateTokens(len(a.Text))
	if a.Usage == nil {
		return max(ReserveTokens(r), in+out)
	}
	return max(in, min(int64(a.Usage.InputTokens), maxCount)) +
		max(out, min(int64(a.Usage.OutputTokens), maxCount))
}

// estimateTokens assumes four bytes for each token, which is usual for English.
func estimateTokens(bytes int) int64 { return (int64(bytes) + 3) / 4 }
