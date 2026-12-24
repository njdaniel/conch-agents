package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/njdaniel/conch-agents/core"
)

// cost measures what the library itself takes, with a model that answers at
// once. It asserts nothing, because the numbers depend on the computer.
// docs/benchmarks/reference-agent.md has the command.
func cost(t *testing.T, p programs) {
	if os.Getenv("CONCH_MEASURE") == "" {
		t.Skip("CONCH_MEASURE is not set")
	}
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		t.Skip("needs /proc")
	}
	p.agent = build(t) // without the race detector
	l := newLab(t, p)
	const idleFor = 10 * time.Second
	const fast = 10 * time.Millisecond
	a := l.start(t, "-poll", fast.String())
	time.Sleep(2 * time.Second) // let the start settle
	pid := a.cmd.Process.Pid
	before := cpu(t, pid)
	time.Sleep(idleFor)
	idle := cpu(t, pid) - before
	idleRSS := status(t, pid, "VmRSS")

	// Within the agent's limits: 20 answers a minute, and 6 for each person.
	people := []int64{l.alice}
	for _, name := range []string{"bob", "carol", "dan"} {
		id := l.AddPrincipal(name, core.KindHuman)
		l.Join(l.channel, id)
		people = append(people, id)
	}
	w := l.watch(t, "lab")
	before = cpu(t, pid)
	var took []time.Duration
	for i := range 20 {
		q := l.ask(l.channel, people[i%len(people)], core.ChannelAudience)
		asked := time.Now()
		for after := q; ; {
			page, err := w.Events(t.Context(), w.scope, after)
			if err != nil {
				t.Fatal(err)
			}
			if len(page.Events) > 0 {
				break
			}
			if time.Since(asked) > patience {
				t.Fatal("no answer")
			}
		}
		took = append(took, time.Since(asked))
	}
	busy := cpu(t, pid) - before
	slices.Sort(took)
	t.Logf("COST idle: %v of CPU in %v while polling every %v", idle, idleFor, fast)
	t.Logf("COST answer, from post to reply, model excluded: median %v, slowest %v", took[len(took)/2], took[len(took)-1])
	t.Logf("COST CPU for each answer, polls included: %v", busy/time.Duration(len(took)))
	t.Logf("COST memory: %s idle, %s at the end, %s at most", idleRSS, status(t, pid, "VmRSS"), status(t, pid, "VmHWM"))
	info, err := os.Stat(p.agent)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("COST program: %.1f MB", float64(info.Size())/1e6)
}

// cpu is the processor time that a process has used, in steps of 10 ms.
func cpu(t *testing.T, pid int) time.Duration {
	t.Helper()
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(b), ") ") // the name can hold spaces
	f := strings.Fields(rest)
	var user, system int64
	if _, err := fmt.Sscan(f[11]+" "+f[12], &user, &system); err != nil {
		t.Fatal(err)
	}
	return time.Duration(user+system) * 10 * time.Millisecond
}

func status(t *testing.T, pid int, field string) string {
	t.Helper()
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(b), field+":")
	line, _, _ := strings.Cut(rest, "\n")
	return strings.TrimSpace(line)
}
