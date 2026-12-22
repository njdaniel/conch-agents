package mock

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/njdaniel/conch-agents/core"
)

func ask(text string) core.ChatRequest {
	return core.ChatRequest{Messages: []core.ChatMessage{{Role: core.RoleUser, Text: text}}, MaxOutputTokens: 1}
}

func TestDefaultIsDeterministic(t *testing.T) {
	a, errA := New().Chat(context.Background(), ask("x"))
	b, errB := New().Chat(context.Background(), ask("y"))
	if errA != nil || errB != nil || !reflect.DeepEqual(a, b) || a.Text == "" || a.Stop != core.StopEnd || a.Usage == nil {
		t.Errorf("got %v, %v and %v, %v", a, errA, b, errB)
	}
}

func TestScript(t *testing.T) {
	long := strings.Repeat("x", 1<<20)
	steps := []Step{
		{Text: "one", Usage: &core.Usage{InputTokens: 2, OutputTokens: 3}},
		{Text: "no usage"},
		{Text: long, Stop: core.StopLength},
	}
	for k := core.ProviderTimeout; k <= core.ProviderUnavailable; k++ {
		steps = append(steps, Step{Err: &core.ProviderError{Kind: k, RetryAfter: time.Second}})
	}
	steps = append(steps, Step{Text: "last"})

	p := New(steps...)
	for i := range len(steps) + 2 { // the last step repeats
		want := steps[min(i, len(steps)-1)]
		got, err := p.Chat(context.Background(), ask("x"))
		if want.Err != nil {
			var pe *core.ProviderError
			if !errors.As(err, &pe) || *pe != *want.Err {
				t.Errorf("step %d: got %v, want %v", i, err, want.Err)
			}
			continue
		}
		if err != nil || got.Text != want.Text || got.Stop != want.Stop || !reflect.DeepEqual(got.Usage, want.Usage) {
			t.Errorf("step %d: got %v, %v", i, got, err)
		}
	}
}

func TestDelayEndsWithTheContext(t *testing.T) {
	p := New(Step{Delay: time.Hour})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err := p.Chat(ctx, ask("x")); !errors.Is(err, core.ProviderTimeout) {
		t.Errorf("deadline: got %v", err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	if _, err := p.Chat(ctx, ask("x")); !errors.Is(err, core.ProviderUnavailable) {
		t.Errorf("cancelled: got %v", err)
	}
	start := time.Now()
	if _, err := New(Step{Delay: 20 * time.Millisecond}).Chat(context.Background(), ask("x")); err != nil || time.Since(start) < 20*time.Millisecond {
		t.Errorf("got %v after %v", err, time.Since(start))
	}
}

func TestRequestsAreRecorded(t *testing.T) {
	p := New(Step{Err: &core.ProviderError{Kind: core.ProviderAuth}})
	first := ask("first")
	_, _ = p.Chat(context.Background(), first)
	first.Messages[0].Text = "changed"
	_, _ = p.Chat(context.Background(), ask("second"))
	got := p.Requests()
	if len(got) != 2 || got[0].Messages[0].Text != "first" || got[1].Messages[0].Text != "second" {
		t.Errorf("got %v", got)
	}
	got[0].Messages[0].Text = "changed"
	if p.Requests()[0].Messages[0].Text != "first" {
		t.Error("a caller could change the record")
	}
}
