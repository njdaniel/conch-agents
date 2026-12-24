package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/internal/livetest"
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
	token := filepath.Join(dir, "token")
	try := func(commands string) (string, error) { return s.Script("cd '" + dir + "'\n" + commands) }
	do := func(commands string) string {
		t.Helper()
		out, err := try(commands)
		if err != nil {
			t.Fatalf("%v\n%s", err, commands)
		}
		return out
	}

	out := do(guideStep(t, "setup"))
	m := regexp.MustCompile(`channel's id is ([0-9]+) and the agent's is ([0-9]+)`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no ids in %q", out)
	}
	channel, agent := number(t, m[1]), number(t, m[2])
	set := "agent=" + m[2] + "\n"

	alice := s.AddPrincipal("alice", core.KindHuman)
	do("conch admin member add lab " + strconv.FormatInt(alice, 10))
	s.Adopt(channel, "lab")
	l := &lab{Server: s, programs: p, channel: channel, alice: alice, helper: agent, token: token, state: filepath.Join(dir, "state.db")}
	if topic := do("conch channels topic lab"); !strings.Contains(topic, "AI agent") {
		t.Errorf("topic %q", topic)
	}
	if all := do("conch channels list"); !strings.Contains(all, " private ") {
		t.Errorf("the channel isn't private: %s", all)
	}
	exactly(t, do(set+`conch admin manifest get --json "$agent"`), channel)

	// A second time it must stop at once, and leave everything as it was.
	do(`conch channels topic lab "somebody's own"`)
	before, err := os.ReadFile(token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := try(guideStep(t, "setup")); err == nil {
		t.Error("the setup went on although the channel exists")
	}
	if topic := do("conch channels topic lab"); !strings.Contains(topic, "somebody's own") {
		t.Errorf("a second setup changed the topic to %q", topic)
	}

	// The same without an id to revoke: no new credential, which would hide that
	// the old one still works.
	for _, old := range []string{"", "old=\n", "old=999\n"} {
		if _, err := try(set + old + guideStep(t, "replace")); err == nil {
			t.Errorf("with %q, a credential was replaced without revoking one", old)
		}
	}
	if _, err := try("old=2\n" + guideStep(t, "replace")); err == nil || strings.Contains(do(set+`conch admin credential list "$agent"`), "revoked") {
		t.Errorf("without the agent's id, a credential was revoked, %v", err)
	}
	if after, err := os.ReadFile(token); err != nil || !bytes.Equal(before, after) {
		t.Errorf("a step that failed changed the token, %v", err)
	}

	a := l.start(t)
	w := l.watch(t, "lab")
	first := l.ask(channel, alice, core.ChannelAudience)
	w.expect(t, agent, first)

	// The guide's reader picks the id from the list, which also has the watcher's.
	list, old := do(set+`conch admin credential list "$agent"`), ""
	for line := range strings.Lines(list) {
		if strings.Contains(line, "reference agent") {
			old, _, _ = strings.Cut(line, " ")
		}
	}
	number(t, old)
	revoked := false
	list = do(set + "old=" + old + "\n" + guideStep(t, "replace"))
	for line := range strings.Lines(list) {
		revoked = revoked || strings.HasPrefix(line, old+" ") && strings.Contains(line, "revoked")
	}
	if !revoked {
		t.Errorf("the list doesn't say that credential %s is revoked:\n%s", old, list)
	}
	a.exits(t, exitRefuse, core.TransportUnauthorized)
	a = l.start(t)
	second := l.ask(channel, alice, core.ChannelAudience)
	w.expect(t, agent, first, second)

	if all := do("conch admin principal list --kind agent"); !strings.Contains(all, "helper") {
		t.Errorf("the agent isn't in %q", all)
	}
	do(set + guideStep(t, "disable"))
	a.exits(t, exitRefuse, core.TransportUnauthorized)
	l.launch(t).exits(t, exitRefuse, core.TransportUnauthorized)
	if _, err := w.Identity(t.Context()); !errors.Is(err, core.TransportUnauthorized) {
		t.Errorf("another credential of a disabled agent: %v", err)
	}
	do(set + `conch admin principal enable "$agent"`)
	l.launch(t).exits(t, exitRefuse, core.TransportUnauthorized)
	do(set + `conch admin member remove --yes lab "$agent"`)
}

func number(t *testing.T, s string) int64 {
	t.Helper()
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		t.Fatalf("%q isn't an id", s)
	}
	return n
}

// exactly checks that Conch stored the smallest manifest and nothing more.
func exactly(t *testing.T, stored string, channel int64) {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(stored), &m); err != nil {
		t.Fatalf("%v in %s", err, stored)
	}
	if inner, ok := m["manifest"].(map[string]any); ok {
		m = inner
	}
	for field, want := range map[string]string{
		"capabilities": `["messages.read","messages.post"]`,
		"channels":     fmt.Sprintf(`[{"channel_id":%d,"permissions":["read","post"]}]`, channel),
		"rate_limits":  `[{"capability":"messages.post","max":20,"window_seconds":60}]`,
	} {
		if got, err := json.Marshal(m[field]); err != nil || string(got) != want {
			t.Errorf("%s: %s, want %s", field, got, want)
		}
		delete(m, field)
	}
	if _, ok := m["admin"]; ok {
		t.Error("it may administer the server")
	}
}
