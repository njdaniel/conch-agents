package core

import (
	"math"
	"strings"
	"testing"
	"time"
)

var (
	now  = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	moss = Principal{ID: 5, Kind: KindAgent, Name: "Moss"}
	ann  = Principal{ID: 1, Kind: KindHuman, Name: "Ann"}
	bot  = Principal{ID: 9, Kind: KindAgent, Name: "Bot"}
)

func said(id, root int64, by Principal, text string) Event {
	return Event{ID: id, ThreadRootID: root, Author: by, Text: text, Scope: scope(), CreatedAt: now}
}

func TestTriggerVectors(t *testing.T) {
	var file struct {
		Version int
		About   string
		Agent   struct {
			ID         int64
			Kind, Name string
		}
		Cases []struct {
			Name  string
			Rules struct {
				CommandPrefix    string `json:"command_prefix"`
				MaxAgeSeconds    int    `json:"max_age_seconds"`
				AnyRepliedThread bool   `json:"any_replied_thread"`
				Whispers, Nets   bool
				MaxAgentTurns    int `json:"max_agent_turns"`
			}
			Replied  bool
			Want     string
			Messages []struct {
				ID, Author   int64
				Kind, Text   string
				ThreadRootID int64 `json:"thread_root_id"`
				AgeSeconds   int   `json:"age_seconds"`
				Audience     Audience
				Removed      bool
				Guest        bool
			}
		}
	}
	vectors(t, "triggers.json", &file)
	if file.Version != 1 || len(file.Cases) == 0 {
		t.Fatalf("version %d with %d cases", file.Version, len(file.Cases))
	}
	kind, err := ParseKind(file.Agent.Kind)
	if err != nil {
		t.Fatal(err)
	}
	self := Principal{ID: file.Agent.ID, Kind: kind, Name: file.Agent.Name}

	seen := map[string]bool{}
	for _, c := range file.Cases {
		t.Run(c.Name, func(t *testing.T) {
			var events []Event
			for _, m := range c.Messages {
				e := said(m.ID, m.ThreadRootID, Principal{ID: m.Author, Guest: m.Guest}, m.Text)
				e.Author.Kind, _ = ParseKind(m.Kind)
				e.CreatedAt = now.Add(-time.Duration(m.AgeSeconds) * time.Second)
				e.Removed = m.Removed
				if m.Audience != "" {
					e.Scope.Audience = m.Audience
				}
				events = append(events, e)
			}
			rules := TriggerRules{
				CommandPrefix:    c.Rules.CommandPrefix,
				MaxAge:           time.Duration(c.Rules.MaxAgeSeconds) * time.Second,
				AnyRepliedThread: c.Rules.AnyRepliedThread,
				Whispers:         c.Rules.Whispers,
				Nets:             c.Rules.Nets,
				MaxAgentTurns:    c.Rules.MaxAgentTurns,
			}
			got := rules.Decide(self, input(events, c.Replied))
			if got.String() != c.Want {
				t.Errorf("got %s, want %s", got, c.Want)
			}
			if got.Invoked() == strings.HasPrefix(c.Want, "ignored_") {
				t.Errorf("%s: Invoked() = %v", got, got.Invoked())
			}
		})
		seen[c.Want] = true
	}
	for d := InvokedByCommand; int(d) < len(decisions); d++ {
		if !seen[d.String()] {
			t.Errorf("no case expects %s", d)
		}
	}
}

// input asks about the last of a channel's messages.
func input(events []Event, replied bool) TriggerInput {
	last := len(events) - 1
	in := TriggerInput{Event: events[last], Now: now, Replied: replied, Earlier: events[:last]}
	for i, e := range events[:last] {
		if e.ID == in.Event.ThreadRootID {
			in.Root = &events[i]
		}
	}
	return in
}

func TestMalformedInputNeverInvokes(t *testing.T) {
	rules := TriggerRules{AnyRepliedThread: true, Whispers: true, Nets: true, MaxAgentTurns: 9, MaxAge: math.MaxInt64}
	good := func() (Principal, TriggerInput) {
		return moss, TriggerInput{Event: said(10, 0, ann, "@moss hi"), Now: now}
	}
	if self, in := good(); !rules.Decide(self, in).Invoked() {
		t.Fatal("the unchanged event must invoke")
	}
	for name, change := range map[string]func(*Principal, *TriggerInput){
		"no agent id":            func(p *Principal, _ *TriggerInput) { p.ID = 0 },
		"no agent kind":          func(p *Principal, _ *TriggerInput) { p.Kind = 0 },
		"a person's credential":  func(p *Principal, _ *TriggerInput) { p.Kind = KindHuman },
		"no agent name":          func(p *Principal, _ *TriggerInput) { p.Name = "" },
		"no event id":            func(_ *Principal, in *TriggerInput) { in.Event.ID = 0 },
		"no author id":           func(_ *Principal, in *TriggerInput) { in.Event.Author.ID = 0 },
		"no author kind":         func(_ *Principal, in *TriggerInput) { in.Event.Author.Kind = 0 },
		"unknown author kind":    func(_ *Principal, in *TriggerInput) { in.Event.Author.Kind = 3 },
		"no scope":               func(_ *Principal, in *TriggerInput) { in.Event.Scope = Scope{} },
		"no audience":            func(_ *Principal, in *TriggerInput) { in.Event.Scope.Audience = "" },
		"negative thread":        func(_ *Principal, in *TriggerInput) { in.Event.ThreadRootID = -1 },
		"thread after the event": func(_ *Principal, in *TriggerInput) { in.Event.ThreadRootID = 10 },
		"no time of writing":     func(_ *Principal, in *TriggerInput) { in.Event.CreatedAt = time.Time{} },
		"no current time":        func(_ *Principal, in *TriggerInput) { in.Now = time.Time{} },
	} {
		self, in := good()
		change(&self, &in)
		if d := rules.Decide(self, in); d.Invoked() {
			t.Errorf("%s: %s", name, d)
		} else if strings.Contains(name, "time") && d != IgnoredInvalid {
			t.Errorf("%s: %s, want %s", name, d, IgnoredInvalid)
		}
	}
	if Decision(0).Invoked() || Decision(255).Invoked() {
		t.Error("an invalid decision must not invoke")
	}
	for _, limit := range []time.Duration{-1, math.MinInt64} {
		for _, year := range []int{1, 2026, 9999} { // the extremes overflow a Duration
			_, in := good()
			in.Event.CreatedAt = time.Date(year, 12, 22, 12, 0, 0, 0, time.UTC)
			if d := (TriggerRules{MaxAge: limit}).Decide(moss, in); d != IgnoredTooOld {
				t.Errorf("a limit of %d in year %d gave %s", limit, year, d)
			}
		}
	}
}

func TestWrongRootIsNotTrusted(t *testing.T) {
	invoking := said(10, 0, ann, "@moss hi")
	e := said(20, 10, ann, "more")
	for name, c := range map[string]struct {
		change func(*Event)
		want   Decision
	}{
		"unchanged":       {func(*Event) {}, InvokedByThread},
		"another message": {func(r *Event) { r.ID = 11 }, IgnoredMissingRoot},
		"itself a reply":  {func(r *Event) { r.ThreadRootID = 3 }, IgnoredNotAddressed},
		"no author id":    {func(r *Event) { r.Author.ID = 0 }, IgnoredNotAddressed},
		"another channel": {func(r *Event) { r.Scope.ChannelID++ }, IgnoredNotAddressed},
		"another server":  {func(r *Event) { r.Scope.Instance = "https://other.example" }, IgnoredNotAddressed},
	} {
		root := invoking
		c.change(&root)
		if got := (TriggerRules{}).Decide(moss, TriggerInput{Event: e, Now: now, Root: &root}); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

// The order of the history, and messages after the event, must not matter.
func TestAgentTurnsIgnoreOrderAndLaterMessages(t *testing.T) {
	rules := TriggerRules{MaxAgentTurns: 3}
	history := []Event{
		said(14, 10, ann, "a person, but later"),
		said(12, 10, moss, "b"),
		said(10, 0, ann, "@moss @bot talk"),
		said(11, 10, bot, "a"),
	}
	in := TriggerInput{Event: said(13, 10, bot, "@moss c"), Now: now, Earlier: history}
	if d := rules.Decide(moss, in); d != IgnoredAgentTurns {
		t.Errorf("got %s", d)
	}
	other := said(12, 10, ann, "a person in another channel")
	other.Scope.ChannelID++
	in.Earlier = []Event{other}
	if d := rules.Decide(moss, in); d != IgnoredAgentTurns {
		t.Errorf("a person in another channel counted: %s", d)
	}
}

// History that starts too late must never allow what the full history refuses.
func TestAgentTurnsWithShorterHistory(t *testing.T) {
	rules := TriggerRules{MaxAgentTurns: 3}
	for _, root := range []int64{0, 10} {
		history := []Event{
			said(10, 0, ann, "@moss @bot talk"),
			said(11, root, bot, "a"),
			said(12, root, ann, "go on"),
			said(13, root, bot, "b"),
			said(14, root, moss, "c"),
		}
		for i := range len(history) + 1 {
			in := TriggerInput{Event: said(15, root, bot, "@moss d"), Now: now, Earlier: history[i:]}
			if d := rules.Decide(moss, in); d != IgnoredAgentTurns {
				t.Errorf("thread %d without the first %d messages: %s", root, i, d)
			}
		}
	}
}

// Only a sound, recent message by someone else shows that a person spoke.
func TestDoubtfulMessageIsNotAPerson(t *testing.T) {
	rules := TriggerRules{MaxAgentTurns: 3}
	for name, c := range map[string]struct {
		change func(*Event)
		want   Decision
	}{
		"unchanged":           {func(*Event) {}, InvokedByMention},
		"no author id":        {func(m *Event) { m.Author.ID = 0 }, IgnoredAgentTurns},
		"negative author id":  {func(m *Event) { m.Author.ID = -4 }, IgnoredAgentTurns},
		"the agent's own id":  {func(m *Event) { m.Author.ID = moss.ID }, IgnoredAgentTurns},
		"thread after itself": {func(m *Event) { m.ThreadRootID = 99 }, IgnoredAgentTurns},
		"no time":             {func(m *Event) { m.CreatedAt = time.Time{} }, IgnoredAgentTurns},
		"too old":             {func(m *Event) { m.CreatedAt = now.Add(-DefaultMaxAge - 1) }, IgnoredAgentTurns},
		"too far ahead":       {func(m *Event) { m.CreatedAt = now.Add(DefaultMaxAge + 1) }, IgnoredAgentTurns},
	} {
		m := said(14, 0, ann, "go on")
		c.change(&m)
		in := TriggerInput{Event: said(15, 0, bot, "@moss hi"), Now: now, Earlier: []Event{m}}
		if d := rules.Decide(moss, in); d != c.want {
			t.Errorf("%s: %s, want %s", name, d, c.want)
		}

		// With a person before it, a doubtful message still counts as a turn.
		in.Earlier = []Event{said(12, 0, ann, "go"), said(13, 0, bot, "a"), m}
		if d := rules.Decide(moss, in); d != c.want {
			t.Errorf("%s, after a person: %s, want %s", name, d, c.want)
		}
	}
	// The same must hold when no age limit hides a missing time.
	rules.MaxAge = math.MaxInt64
	m := said(14, 0, ann, "go on")
	m.CreatedAt = time.Time{}
	in := TriggerInput{Event: said(15, 0, bot, "@moss hi"), Now: now, Earlier: []Event{m}}
	if d := rules.Decide(moss, in); d != IgnoredAgentTurns {
		t.Errorf("no time and no limit: %s", d)
	}
}

// Two agents that answer everything they may, and always name each other, stop
// after exactly the cap, whether they reply in the thread or start new ones.
func TestTwoAgentsStop(t *testing.T) {
	for _, limit := range []int{0, 1, 2, 3, 8} {
		for _, newThreads := range []bool{false, true} {
			rules := TriggerRules{MaxAgentTurns: limit, AnyRepliedThread: true}
			log := []Event{said(1, 0, ann, "@moss and @bot, discuss")}
			for i := 0; i < len(log); i++ { // each message reaches both agents
				if len(log) > 100 {
					t.Fatalf("cap %d, new threads %v: they don't stop", limit, newThreads)
				}
				for _, self := range []Principal{moss, bot} {
					if i == 0 && self.ID == bot.ID {
						continue // one of them starts
					}
					if !rules.Decide(self, input(log[:i+1], true)).Invoked() {
						continue
					}
					root := log[i].RootID()
					if newThreads {
						root = 0
					}
					log = append(log, said(int64(len(log)+1), root, self, "@moss @bot what next?"))
				}
			}
			want := max(limit, 1) // the first answer is to a person
			if got := len(log) - 1; got != want {
				t.Errorf("cap %d, new threads %v: %d agent messages, want %d", limit, newThreads, got, want)
			}
		}
	}
}
