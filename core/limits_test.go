package core

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestLimitsAreRequired(t *testing.T) {
	if err := DefaultLimits().Validate(); err != nil {
		t.Fatal(err)
	}
	tests := map[LimitError]func(*Limits){
		BadConcurrent:        func(l *Limits) { l.Concurrent = 0 },
		BadQueue:             func(l *Limits) { l.Queue = 0 },
		BadRepliesPerMinute:  func(l *Limits) { l.RepliesPerMinute = -1 },
		BadTriggersPerPerson: func(l *Limits) { l.TriggersPerPerson = 0 },
		BadRequestBytes:      func(l *Limits) { l.RequestBytes = 0 },
		BadContext:           func(l *Limits) { l.Context.Bytes = -1 },
		BadReplyBytes:        func(l *Limits) { l.ReplyBytes = maxReplyBytes + 1 },
		BadHandleTimeout:     func(l *Limits) { l.HandleTimeout = 0 },
	}
	for want, change := range tests {
		l := DefaultLimits()
		change(&l)
		if err := l.Validate(); err != want {
			t.Errorf("Validate = %v, want %v", err, want)
		}
	}
	if err := (Limits{}).Validate(); err == nil {
		t.Error("the zero Limits are accepted")
	}
}

func TestCutReplySaysSo(t *testing.T) {
	const most = 1000
	if got := CutReply("take two", most); got != "take two" {
		t.Errorf("short reply became %q", got)
	}
	if got := CutReply(" \u200b ", most); got != "" {
		t.Errorf("empty reply became %q", got)
	}
	for name, text := range map[string]string{
		"just over":           strings.Repeat("x", most+1),
		"mentions grow":       strings.Repeat("@", most/2),
		"over Conch's limit":  strings.Repeat("x", 2*MaxReplyBytes),
		"grows over it":       strings.Repeat("@", MaxReplyBytes/2),
		"cut inside a letter": strings.Repeat("\u00e9", most),
	} {
		got := CutReply(text, most)
		if len(got) > most || !strings.HasSuffix(got, cutNote) || strings.ToValidUTF8(got, "") != got {
			t.Errorf("%s: %d bytes, ending %q", name, len(got), got[max(0, len(got)-60):])
		}
	}
}

func TestRateWindow(t *testing.T) {
	start := time.Unix(1000, 0)
	at := func(s int) time.Time { return start.Add(time.Duration(s) * time.Second) }
	w := NewRateWindow(2, time.Minute)
	for _, step := range []struct {
		key  int64
		at   int
		want bool
	}{
		{1, 0, true}, {1, 30, true}, {1, 31, false}, {2, 31, true},
		{1, 59, false}, {1, 60, true}, {1, 61, false}, {1, 90, true},
	} {
		if got := w.Allow(step.key, at(step.at)); got != step.want {
			t.Errorf("Allow(%d) at %ds = %v", step.key, step.at, got)
		}
	}
	w.Allow(3, at(1000))
	if len(w.uses) != 1 {
		t.Errorf("%d keys kept after their window", len(w.uses))
	}
	if (&RateWindow{}).Allow(1, start) {
		t.Error("the zero value allows")
	}
}

func TestBackoff(t *testing.T) {
	last := time.Duration(0)
	for n := range 100 {
		d := Backoff(n, 0)
		if d < last || d < time.Second || d > maxBackoff {
			t.Fatalf("Backoff(%d) = %v after %v", n, d, last)
		}
		last = d
	}
	for retry, want := range map[time.Duration]time.Duration{
		-time.Hour: time.Second, 10 * time.Second: 10 * time.Second, math.MaxInt64: maxRetryAfter,
	} {
		if got := Backoff(1, retry); got != want {
			t.Errorf("Backoff(1, %v) = %v, want %v", retry, got, want)
		}
	}
}

func TestDay(t *testing.T) {
	midnight := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	d := Day(midnight)
	if Day(midnight.Add(-1)) != d-1 || Day(midnight.Add(24*time.Hour-1)) != d || Day(midnight.Add(24*time.Hour)) != d+1 {
		t.Error("days don't change at midnight UTC")
	}
	if Day(midnight.In(time.FixedZone("", -5*3600))) != d {
		t.Error("the day depends on the time zone")
	}
	if Day(time.Unix(-1, 0)) != -1 {
		t.Error("the day before 1970 isn't -1")
	}
}

func TestChargeTokens(t *testing.T) {
	r := ChatRequest{System: strings.Repeat("s", 300), Messages: []ChatMessage{{Text: strings.Repeat("m", 100)}}, MaxOutputTokens: 50}
	reserved := ReserveTokens(r)
	if reserved < 400+50 {
		t.Fatalf("reserved %d for 400 bytes and 50 tokens", reserved)
	}
	tests := []struct {
		name  string
		usage *Usage
		text  int
		want  int64
	}{
		{"reported", &Usage{InputTokens: 120, OutputTokens: 30}, 40, 150},
		{"not reported", nil, 40, reserved},
		{"not reported, over the limit", nil, 40000, 100 + 10000},
		{"reported nothing", &Usage{}, 40, 100 + 10},
		{"negative", &Usage{InputTokens: -5, OutputTokens: math.MinInt}, 40, 100 + 10},
		{"nonsense can't overflow", &Usage{InputTokens: math.MaxInt, OutputTokens: math.MaxInt}, 40, 2 * maxCount},
	}
	for _, tt := range tests {
		if got := ChargeTokens(r, ChatResponse{Text: strings.Repeat("a", tt.text), Usage: tt.usage}); got != tt.want {
			t.Errorf("%s: charged %d, want %d", tt.name, got, tt.want)
		}
	}
}
