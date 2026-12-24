package livetest

import (
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/transport/transporttest"
)

var _ transporttest.Conch = (*Server)(nil)

// TestLive holds every test that needs a server, so that Conch is built once.
func TestLive(t *testing.T) {
	bin := Build(t)
	t.Run("suite", func(t *testing.T) {
		transporttest.Run(t, func(t *testing.T) transporttest.Conch { return Start(t, bin) })
	})
	t.Run("two at once", func(t *testing.T) { twoAtOnce(t, bin) })
	t.Run("smallest manifest", func(t *testing.T) { smallestManifest(t, bin) })
	t.Run("restart", func(t *testing.T) { restart(t, bin) })
	t.Run("command line", func(t *testing.T) { commandLine(t, bin) })
	t.Run("own settings", func(t *testing.T) { ownSettings(t, bin) })
	t.Run("cleanup", func(t *testing.T) { cleanup(t, bin) })
}

// table is a server with one channel, a person and an agent.
type table struct {
	*Server
	channel, alice, agent int64
}

func newTable(t *testing.T, bin string) table {
	s := Start(t, bin)
	w := table{s, s.AddChannel("table"), s.AddPrincipal("alice", core.KindHuman), s.AddPrincipal("agent", core.KindAgent)}
	s.Join(w.channel, w.alice)
	s.Join(w.channel, w.agent)
	s.Grant(w.agent, w.channel, "read", "post")
	return w
}

// answer posts a question as alice, and answers it as the agent.
func (w table) answer(t *testing.T, tr core.Transport) error {
	t.Helper()
	scope, err := tr.Resolve(t.Context(), "table")
	if err != nil {
		return err
	}
	e, err := tr.Event(t.Context(), scope, w.Post(w.channel, w.alice, core.ChannelAudience, "question"))
	if err != nil {
		return err
	}
	_, err = tr.Reply(t.Context(), *e, core.Reply{Text: "answer"})
	return err
}

func twoAtOnce(t *testing.T, bin string) {
	a, b := newTable(t, bin), newTable(t, bin)
	if a.URL() == b.URL() || a.keeper.dir == b.keeper.dir {
		t.Fatal("two servers share an address or a directory")
	}
	ta, tb := a.Connect(a.agent), b.Connect(b.agent)
	if err := errors.Join(a.answer(t, ta), b.answer(t, tb)); err != nil {
		t.Fatal(err)
	}
	a.Stop()
	if err := b.answer(t, tb); err != nil {
		t.Errorf("stopping one server disturbed the other: %v", err)
	}
}

func smallestManifest(t *testing.T, bin string) {
	w := newTable(t, bin)
	tr := w.Connect(w.agent)
	w.LimitRate(w.agent, "messages.post", 2, time.Hour)
	for range 2 {
		if err := w.answer(t, tr); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.answer(t, tr); !errors.Is(err, core.TransportRateLimited) {
		t.Errorf("over the limit: error %v", err)
	}
	w.LimitRate(w.agent, "messages.post", 10, time.Hour)

	// Nothing in it can be left out.
	w.Grant(w.agent, w.channel, "read")
	if err := w.answer(t, tr); !errors.Is(err, core.TransportForbidden) {
		t.Errorf("without post: error %v", err)
	}
	w.Grant(w.agent, w.channel, "post")
	if err := w.answer(t, tr); !errors.Is(err, core.TransportForbidden) {
		t.Errorf("without read: error %v", err)
	}
	w.Grant(w.agent, w.channel, "read", "post")
	for i, capability := range []string{"messages.read", "messages.post"} {
		m := w.manifest[w.agent]
		all := m.Capabilities
		m.Capabilities = all[1-i : 2-i] // only the other one
		w.putManifest(w.agent)
		if err := w.answer(t, tr); !errors.Is(err, core.TransportForbidden) {
			t.Errorf("without %s: error %v", capability, err)
		}
		m.Capabilities = all
		w.putManifest(w.agent)
	}
	if err := w.answer(t, tr); err != nil {
		t.Errorf("with everything back: %v", err)
	}
}

func restart(t *testing.T, bin string) {
	w := newTable(t, bin)
	tr := w.Connect(w.agent)
	if err := w.answer(t, tr); err != nil {
		t.Fatal(err)
	}
	url := w.URL()
	w.Stop()
	if _, err := tr.Identity(t.Context()); !errors.Is(err, core.TransportUnavailable) {
		t.Errorf("while stopped: error %v", err)
	}
	w.Restart()
	if w.URL() != url {
		t.Errorf("the address changed from %s to %s", url, w.URL())
	}
	if err := w.answer(t, tr); err != nil {
		t.Errorf("after a restart: %v", err)
	}
	w.Revoke(w.agent)
	if _, err := tr.Identity(t.Context()); !errors.Is(err, core.TransportUnauthorized) {
		t.Errorf("after revoking: error %v", err)
	}
	if err := w.answer(t, w.Connect(w.agent)); err != nil {
		t.Errorf("with a new credential: %v", err)
	}
}

func commandLine(t *testing.T, bin string) {
	w := newTable(t, bin)
	w.CLI(w.alice, "send", "table", "from the command line")
	tr := w.Connect(w.agent)
	scope, err := tr.Resolve(t.Context(), "table")
	if err != nil {
		t.Fatal(err)
	}
	es, err := tr.Recent(t.Context(), scope, 1)
	if err != nil || len(es) != 1 || es[0].Text != "from the command line" || es[0].Author.ID != w.alice {
		t.Errorf("newest message = %v, %v", es, err)
	}
}

// ownSettings sets what an installed Conch could have set for this user. Most of
// it would make a command fail: an operator can't have the server's name.
func ownSettings(t *testing.T, bin string) {
	other := t.TempDir()
	for name, value := range map[string]string{
		"HOME": other, "XDG_CONFIG_HOME": other, "CONCHD_DATA": other, "CONCHD_LISTEN": "127.0.0.1:1", "CONCHD_AUTH": "off",
		"CONCHD_SERVER_NAME": "operator", "CONCHD_NTFY_SERVER": "not an address", "CONCHD_MAX_UPLOAD_BYTES": "not a number",
		"CONCH_SERVER": "http://127.0.0.1:1", "CONCH_TOKEN": "conch_other", "HTTP_PROXY": "http://127.0.0.1:1",
	} {
		t.Setenv(name, value)
	}
	commandLine(t, bin)
	if files, err := os.ReadDir(other); err != nil || len(files) > 0 {
		t.Errorf("%d files were left in the directory of the installed Conch, %v", len(files), err)
	}
}

const crashIn = "LIVETEST_CRASH_IN" // the directory of the programs
const crashBy = "LIVETEST_CRASH_BY"

// cleanup ends a test process in several ways and checks that nothing is left.
func cleanup(t *testing.T, bin string) {
	for _, by := range []string{"success", "failure", "panic", "exit", "kill", "kill during start", "kill during stop"} {
		t.Run(by, func(t *testing.T) {
			temp := t.TempDir()
			cmd := exec.Command(os.Args[0], "-test.run=^TestCrash$", "-test.v")
			cmd.Env = append(os.Environ(), crashIn+"="+bin, crashBy+"="+by, "TMPDIR="+temp)
			out, err := cmd.Output()
			if (err == nil) != (by == "success") {
				t.Errorf("the process ended with %v", err)
			}
			_, address, ok := strings.Cut(string(out), "serving on http://")
			if !ok {
				t.Fatalf("the server didn't start:\n%s", out)
			}
			address, _, _ = strings.Cut(address, "\n")
			for end := time.Now().Add(patience); ; time.Sleep(20 * time.Millisecond) {
				c, dialErr := net.Dial("tcp", address)
				if dialErr == nil {
					c.Close()
				}
				left, err := filepath.Glob(filepath.Join(temp, "conch-agents-live-*"))
				if err != nil {
					t.Fatal(err)
				}
				if dialErr != nil && len(left) == 0 {
					return
				}
				if time.Now().After(end) {
					t.Fatalf("still running: %v, directories left: %d", dialErr == nil, len(left))
				}
			}
		})
	}
}

// TestCrash is the process that cleanup starts.
func TestCrash(t *testing.T) {
	bin := os.Getenv(crashIn)
	if bin == "" {
		t.Skip("only for the cleanup test")
	}
	w := newTable(t, bin)
	if err := w.answer(t, w.Connect(w.agent)); err != nil {
		t.Fatal(err)
	}
	println := func(s string) { os.Stdout.WriteString(s + "\n") }
	println("\nserving on " + w.URL())
	switch os.Getenv(crashBy) {
	case "failure":
		t.Fatal("as asked")
	case "panic":
		panic("as asked")
	case "exit":
		os.Exit(3)
	case "kill":
		killSelf(t)
	case "kill during start":
		w.Stop()
		w.dieAfter(t, "start "+w.address)
	case "kill during stop":
		w.dieAfter(t, "stop")
	}
}

// dieAfter gives the keeper an order and dies before it can answer.
func (w table) dieAfter(t *testing.T, order string) {
	w.keeper.out.Close()
	if _, err := io.WriteString(w.keeper.in, order+"\n"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond) // the answer meets a closed pipe
	killSelf(t)
}

func killSelf(t *testing.T) {
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	self.Kill()
	select {}
}

// A test that can't run must say so in CI, not pass.
func TestNoCheckout(t *testing.T) {
	if os.Getenv(crashIn) == "none" {
		Build(t)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestNoCheckout$")
	cmd.Env = append(os.Environ(), crashIn+"=none", "CONCH_LIVE=1", "CONCH_SRC=")
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Errorf("passed without a checkout:\n%s", out)
	}
}
