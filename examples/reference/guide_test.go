package main

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/livetest"
)

// guideStep returns the commands after a "tested" mark in the setup guide.
func guideStep(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../../docs/REFERENCE_AGENT.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(b), "<!-- tested: "+name+" -->\n```sh\n")
	commands, _, end := strings.Cut(rest, "\n```\n")
	if !ok || !end {
		t.Fatalf("the guide has no step %q", name)
	}
	return commands + "\n"
}

// guide follows the setup guide word for word, as the operator.
func guide(t *testing.T, p programs) {
	s := livetest.Start(t, p.conch)
	dir := t.TempDir()
	in := "cd '" + dir + "'\n"
	out := strings.Fields(s.Script(in + guideStep(t, "setup") + "echo ids $channel $agent\n"))
	number := func(i int) int64 {
		n, err := strconv.ParseInt(out[len(out)-i], 10, 64)
		if err != nil {
			t.Fatalf("the guide's commands found no id: %v", err)
		}
		return n
	}
	channel, agent := number(2), number(1)
	in += "agent=" + strconv.FormatInt(agent, 10) + "\n"

	alice := s.AddPrincipal("alice", core.KindHuman)
	s.Script("conch admin member add lab " + strconv.FormatInt(alice, 10))
	s.Adopt(channel, "lab")
	l := &lab{Server: s, programs: p, channel: channel, alice: alice, helper: agent,
		token: filepath.Join(dir, "token"), state: filepath.Join(dir, "state.db")}
	if topic := s.Script("conch channels topic lab"); !strings.Contains(topic, "AI agent") {
		t.Errorf("topic %q", topic)
	}
	if all := s.Script("conch channels list"); !strings.Contains(all, " private ") {
		t.Errorf("the channel isn't private: %s", all)
	}
	if m := s.Script("conch admin manifest get " + strconv.FormatInt(agent, 10)); !strings.Contains(m, "messages.post") {
		t.Errorf("manifest %q", m)
	}

	a := l.start(t)
	w := l.watch(t, "lab")
	first := l.ask(channel, alice, core.ChannelAudience)
	w.expect(t, agent, first)

	// Replace the credential. The guide's reader picks the id from the list,
	// which also has the watcher's.
	list, old := s.Script("conch admin credential list "+strconv.FormatInt(agent, 10)), ""
	for line := range strings.Lines(list) {
		if strings.Contains(line, "reference agent") {
			old, _, _ = strings.Cut(line, " ")
		}
	}
	if _, err := strconv.Atoi(old); err != nil {
		t.Fatalf("no id for the agent's credential in:\n%s", list)
	}
	s.Script(in + "old=" + old + "\n" + guideStep(t, "replace"))
	a.exits(t, exitRefuse, core.TransportUnauthorized)
	a = l.start(t)
	second := l.ask(channel, alice, core.ChannelAudience)
	w.expect(t, agent, first, second)

	s.Script(in + guideStep(t, "disable"))
	a.exits(t, exitRefuse, core.TransportUnauthorized)
	l.launch(t).exits(t, exitRefuse, core.TransportUnauthorized)
	if _, err := w.Identity(t.Context()); !errors.Is(err, core.TransportUnauthorized) {
		t.Errorf("another credential of a disabled agent: %v", err)
	}
	s.Script(in + "conch admin principal enable $agent")
	l.launch(t).exits(t, exitRefuse, core.TransportUnauthorized)
}
