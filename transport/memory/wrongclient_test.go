package memory_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/transport/memory"
	"github.com/njdaniel/conch-agents/transport/transporttest"
)

// wrongClients make mistakes that the shared suite must catch, each in the
// tests listed.
var wrongClients = map[string]struct {
	wrap  func(core.Transport) core.Transport
	fails []string
}{
	"none": {func(tr core.Transport) core.Transport { return tr }, nil},
	"retries replies": {func(tr core.Transport) core.Transport { return retries{tr} },
		[]string{"lost_reply_timeout", "lost_reply_unavailable", "lost_reply_bad_response"}},
	"bounds only guests": {func(tr core.Transport) core.Transport { return boundsOnlyGuests{tr} },
		[]string{"converted_guest"}},
	"caches authors": {func(tr core.Transport) core.Transport {
		return &cachesAuthors{Transport: tr, known: map[int64]core.Principal{}}
	}, []string{"author_who_left"}},
}

type retries struct{ core.Transport }

func (c retries) Reply(ctx context.Context, to core.Event, r core.Reply) (int64, error) {
	id, err := c.Transport.Reply(ctx, to, r)
	if err != nil {
		id, err = c.Transport.Reply(ctx, to, r)
	}
	return id, err
}

type boundsOnlyGuests struct{ core.Transport }

func (c boundsOnlyGuests) Members(ctx context.Context, s core.Scope) ([]core.Principal, error) {
	members, err := c.Transport.Members(ctx, s)
	for i := range members {
		if !members[i].Guest {
			members[i].HistoryAfter = nil
		}
	}
	return members, err
}

type cachesAuthors struct {
	core.Transport
	mu    sync.Mutex
	known map[int64]core.Principal
}

func (c *cachesAuthors) Event(ctx context.Context, s core.Scope, id int64) (*core.Event, error) {
	e, err := c.Transport.Event(ctx, s, id)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if known, ok := c.known[e.Author.ID]; ok {
		e.Author = known
	} else {
		c.known[e.Author.ID] = e.Author
	}
	return e, nil
}

type wrongServer struct {
	*memory.Server
	wrap func(core.Transport) core.Transport
}

func (s wrongServer) Connect(id int64) core.Transport { return s.wrap(s.Server.Connect(id)) }

const wrongClientEnv = "CONCH_AGENTS_WRONG_CLIENT"

// TestWrongClient does nothing by itself. TestSuiteCatchesWrongClients runs it
// in another process, where it is meant to fail.
func TestWrongClient(t *testing.T) {
	name := os.Getenv(wrongClientEnv)
	if name == "" {
		t.Skip("only run by TestSuiteCatchesWrongClients")
	}
	var n atomic.Int64
	transporttest.Run(t, func(*testing.T) transporttest.Conch {
		return wrongServer{memory.New(origin, fmt.Sprintf("community-%d", n.Add(1))), wrongClients[name].wrap}
	})
}

func TestSuiteCatchesWrongClients(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for name, client := range wrongClients {
		t.Run(name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestWrongClient$", "-test.v")
			cmd.Env = append(os.Environ(), wrongClientEnv+"="+name)
			out, err := cmd.CombinedOutput()
			if (err != nil) != (len(client.fails) > 0) {
				t.Errorf("the suite ended with %v", err)
			}
			failed := strings.Count(string(out), "    --- FAIL: ")
			for _, test := range client.fails {
				if !strings.Contains(string(out), "--- FAIL: TestWrongClient/"+test+" ") {
					t.Errorf("%q passed", test)
				}
			}
			if failed != len(client.fails) {
				t.Errorf("%d tests failed, want only %q", failed, client.fails)
			}
			if t.Failed() {
				t.Logf("%s", out)
			}
		})
	}
}
