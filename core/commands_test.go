package core

import (
	"testing"
	"time"
)

func TestCommand(t *testing.T) {
	self := Principal{ID: 7, Kind: KindAgent, Name: "bot"}
	r := TriggerRules{CommandPrefix: "!bot"}
	for text, want := range map[string]Command{
		"@bot stop": CommandStop, "@bot STOP!": CommandStop, "  @bot   stop.  ": CommandStop, "!bot stop": CommandStop,
		"@bot model": CommandModel, "!bot Model": CommandModel,
		"stop": 0, "@bot": 0, "@botstop": 0, "@bot stop it": 0, "please @bot stop": 0, "@bother stop": 0,
		"@bot, stop": 0, "@bot stop?": 0, "@bot don't stop": 0, "@eve stop": 0, "!botstop": 0, "": 0,
	} {
		if got := r.Command(self, text); got != want {
			t.Errorf("Command(%q) = %v, want %v", text, got, want)
		}
	}
	if (TriggerRules{}).Command(Principal{ID: 7, Kind: KindAgent}, "@ stop") != 0 {
		t.Error("an agent without a name takes a command")
	}
}

func TestMayStop(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	self := Principal{ID: 7, Kind: KindAgent, Name: "bot"}
	ana, bob := Principal{ID: 1, Kind: KindHuman}, Principal{ID: 2, Kind: KindHuman}
	guest := Principal{ID: 3, Kind: KindHuman, Guest: true}
	scope := Scope{Instance: "https://conch.example", Community: DefaultCommunity, ChannelID: 1, Audience: ChannelAudience}
	whisper := scope
	whisper.Audience, _ = WhisperAudience(1, 7)
	event := func(id int64, by Principal, s Scope) Event {
		return Event{ID: id, Scope: s, Author: by, CreatedAt: now, Text: "@bot stop"}
	}
	old := event(20, ana, scope)
	old.CreatedAt = now.Add(-time.Hour)
	removed := event(20, ana, scope)
	removed.Removed = true
	tests := []struct {
		name          string
		rules         TriggerRules
		stop, trigger Event
		want          bool
	}{
		{"own request", TriggerRules{}, event(20, ana, scope), event(10, ana, scope), true},
		{"a member stops another's", TriggerRules{}, event(20, bob, scope), event(10, ana, scope), true},
		{"a guest stops their own", TriggerRules{}, event(20, guest, scope), event(10, guest, scope), true},
		{"a guest can't stop another's", TriggerRules{}, event(20, guest, scope), event(10, ana, scope), false},
		{"another agent", TriggerRules{MaxAgentTurns: 9}, event(20, Principal{ID: 8, Kind: KindAgent}, scope), event(10, ana, scope), false},
		{"unknown kind", TriggerRules{}, event(20, Principal{ID: 1}, scope), event(10, ana, scope), false},
		{"itself", TriggerRules{}, event(20, self, scope), event(10, ana, scope), false},
		{"a later request", TriggerRules{}, event(20, ana, scope), event(21, ana, scope), false},
		{"channel to whisper", TriggerRules{Whispers: true}, event(20, ana, scope), event(10, ana, whisper), false},
		{"whisper to channel", TriggerRules{Whispers: true}, event(20, ana, whisper), event(10, ana, scope), false},
		{"whisper to itself", TriggerRules{Whispers: true}, event(20, ana, whisper), event(10, ana, whisper), true},
		{"whispers are off", TriggerRules{}, event(20, ana, whisper), event(10, ana, whisper), false},
		{"old", TriggerRules{}, old, event(10, ana, scope), false},
		{"removed", TriggerRules{}, removed, event(10, ana, scope), false},
	}
	for _, tt := range tests {
		if got := tt.rules.MayStop(self, tt.stop, tt.trigger, now); got != tt.want {
			t.Errorf("%s: %v", tt.name, got)
		}
	}
}
