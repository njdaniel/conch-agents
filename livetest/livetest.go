// Package livetest runs a real Conch server for tests, and throws it away.
//
// The server is built from a checkout of Conch, listens only on 127.0.0.1, and
// keeps everything in a new temporary directory. It never sees the settings or
// the data of a Conch that is installed on the same computer.
//
// Tests arrange the server as its operator and as the people on it, so this
// package uses admin routes and people's credentials. That is only for a server
// it has started itself. The library and its agents never do so.
//
// It needs a POSIX shell.
package livetest

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/secret"
	"github.com/njdaniel/conch-agents/transport/conch"
)

// patience is how long the server may take to start or stop.
const patience = 20 * time.Second

// Build compiles conchd and conch from the checkout named by CONCH_SRC and
// returns the directory that holds them. It is deleted when the test ends.
//
// The test is skipped unless CONCH_LIVE is set, because it takes a while.
func Build(t testing.TB) string {
	t.Helper()
	if os.Getenv("CONCH_LIVE") == "" {
		t.Skip("CONCH_LIVE is not set; run `make test-live` to test against a real Conch")
	}
	src := os.Getenv("CONCH_SRC")
	if src == "" {
		t.Fatal("CONCH_LIVE is set, but CONCH_SRC doesn't name a checkout of Conch")
	}
	dir := newKeeper(t).dir
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", dir, "./cmd/conchd", "./cmd/conch")
	cmd.Dir = src
	cmd.Env = append(os.Environ(), "GOFLAGS=", "GOWORK=off", "TMPDIR="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build Conch: %v\n%s", err, out)
	}
	return dir
}

// keeper is a shell that owns a directory and the server running in it. When
// its input ends, it kills the server and deletes the directory. The input ends
// even if the test process is killed, when no cleanup of its own would run.
//
// The shell must outlive every signal that the test process gets, and a broken
// pipe when that process is gone before an answer.
type keeper struct {
	dir     string
	out     io.Closer
	in      io.WriteCloser
	answers chan string
}

const keeperScript = `
trap '' INT TERM HUP QUIT PIPE
dir=$1 pid=
while read -r order address; do
	case $order in
	start)
		env -i HOME="$dir" PATH=/usr/bin:/bin "$2" serve --data "$dir/data" --listen "$address" --no-web >"$dir/log" 2>&1 &
		pid=$!
		echo started ;;
	stop)
		kill -9 "$pid"
		wait "$pid"
		pid=
		echo stopped ;;
	esac
done
if [ -n "$pid" ]; then
	kill -9 "$pid"
	wait "$pid"
fi
for i in 1 2 3 4 5 6 7 8 9 10; do # a killed go build may still be writing
	rm -rf -- "$dir"
	[ -e "$dir" ] || break
	sleep 1
done
`

func newKeeper(t testing.TB, args ...string) *keeper {
	t.Helper()
	dir, err := os.MkdirTemp("", "conch-agents-live-") // only its owner can read it
	if err != nil {
		t.Fatal(err)
	}
	if dir, err = filepath.Abs(dir); err != nil { // TMPDIR may be relative
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", append([]string{"-c", keeperScript, "keeper", dir}, args...)...)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		os.RemoveAll(dir)
		t.Fatalf("start the keeper: %v", err)
	}
	k := &keeper{dir: dir, in: in, out: out, answers: make(chan string, 1)}
	go func() {
		defer close(k.answers)
		for s := bufio.NewScanner(out); s.Scan(); {
			k.answers <- s.Text()
		}
	}()
	t.Cleanup(func() {
		in.Close()
		select {
		case <-drained(k.answers):
		case <-time.After(patience):
			t.Errorf("the keeper of %s didn't finish", dir)
			return
		}
		cmd.Wait() // its status is that of the last command, which the next line checks
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s was not deleted", dir)
		}
	})
	return k
}

func drained(c <-chan string) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		for range c {
		}
		close(done)
	}()
	return done
}

func (k *keeper) order(t testing.TB, order, answer string) {
	t.Helper()
	if _, err := io.WriteString(k.in, order+"\n"); err != nil {
		t.Fatalf("the keeper is gone: %v", err)
	}
	select {
	case got := <-k.answers:
		if got != answer {
			t.Fatalf("the keeper answered %q to %q", got, order)
		}
	case <-time.After(patience):
		t.Fatalf("no answer to %q in %v", order, patience)
	}
}

// Server is a running Conch. Its methods stop the test if they fail, and are
// not safe for concurrent use.
type Server struct {
	t        testing.TB
	keeper   *keeper
	bin      string
	address  string
	operator string           // the operator's token
	tokens   map[int64]string // see token
	channels map[int64]string // current names
	nets     map[int64]netRef
	messages map[int64]message
	manifest map[int64]*manifest
	client   *http.Client
}

type netRef struct {
	channel int64
	name    string
}

type message struct{ channel, author int64 }

// Start runs a new, empty server until the test ends. bin comes from Build.
func Start(t testing.TB, bin string) *Server {
	t.Helper()
	conchd := filepath.Join(bin, "conchd")
	s := &Server{
		t: t, bin: bin, keeper: newKeeper(t, conchd),
		tokens: map[int64]string{}, channels: map[int64]string{}, nets: map[int64]netRef{},
		messages: map[int64]message{}, manifest: map[int64]*manifest{},
		client: &http.Client{
			Timeout:       patience,
			Transport:     &http.Transport{}, // no proxy
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	t.Cleanup(s.client.CloseIdleConnections)
	out, err := s.run(conchd, nil, "bootstrap-operator", "--data", filepath.Join(s.keeper.dir, "data"), "--name", "operator", "--members", "restricted")
	if err != nil {
		t.Fatalf("create the operator: %v", err)
	}
	s.operator = strings.TrimSpace(out)
	s.start("127.0.0.1:0") // a free port, which Conch picks
	return s
}

var listening = regexp.MustCompile(`(?m)^conchd .* listening on (127\.0\.0\.1:[0-9]+) `)

func (s *Server) start(address string) {
	s.t.Helper()
	// The address comes from this server's own output, never from a guess, so
	// the operator's token can't go to another program. An earlier run's output
	// must not be taken for it.
	log := filepath.Join(s.keeper.dir, "log")
	if err := os.Remove(log); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.t.Fatal(err)
	}
	s.keeper.order(s.t, "start "+address, "started")
	for end := time.Now().Add(patience); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		out, err := os.ReadFile(log)
		if err != nil {
			continue // not created yet
		}
		if m := listening.FindSubmatch(out); m != nil {
			s.address = string(m[1])
			s.do(s.operator, "GET", "/v1/whoami", nil, nil)
			return
		}
	}
	out, _ := os.ReadFile(log)
	s.t.Fatalf("conchd didn't start on %s:\n%s", address, out)
}

// Stop kills the server, as a crash would, and keeps its data for Restart.
//
// Until Restart, its address is free. If another program takes it, an agent that
// keeps trying sends its token there. That token is worth nothing elsewhere.
func (s *Server) Stop() {
	s.t.Helper()
	s.keeper.order(s.t, "stop", "stopped")
	if c, err := net.DialTimeout("tcp", s.address, time.Second); err == nil {
		c.Close()
		s.t.Fatal("something still listens after conchd was stopped")
	}
}

// Restart starts a stopped server again, at the same address.
func (s *Server) Restart() {
	s.t.Helper()
	s.start(s.address)
}

// URL is the server's address.
func (s *Server) URL() string { return "http://" + s.address }

// CLI runs the conch command as a person and returns what it prints.
func (s *Server) CLI(personID int64, args ...string) string {
	s.t.Helper()
	out, err := s.run(filepath.Join(s.bin, "conch"), []string{"CONCH_SERVER=" + s.URL(), "CONCH_TOKEN=" + s.token(personID)}, args...)
	if err != nil {
		s.t.Fatalf("conch %s: %v", args[0], err)
	}
	return out
}

// Adopt lets the other methods use a channel that a Script created.
func (s *Server) Adopt(channelID int64, name string) { s.channels[channelID] = name }

// Script runs shell commands as the operator, with conch in the PATH, and returns
// what they print. It stops at the first command that fails. It is for checking
// the commands in a guide.
func (s *Server) Script(commands string) string {
	s.t.Helper()
	out, err := s.run("/bin/sh", []string{
		"CONCH_SERVER=" + s.URL(), "CONCH_TOKEN=" + s.operator, "PATH=" + s.bin + ":/usr/bin:/bin",
	}, "-euc", commands)
	if err != nil {
		s.t.Fatalf("script: %v", err)
	}
	return out
}

// run runs a program without any of this process's environment, which may hold
// the settings of another Conch.
func (s *Server) run(program string, env []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), patience)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir = s.keeper.dir
	cmd.Env = append([]string{"HOME=" + s.keeper.dir, "PATH=/usr/bin:/bin"}, env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, stderr.Bytes())
	}
	return string(out), nil
}

// do makes one request, and decodes the answer into out unless it is nil.
func (s *Server) do(token, method, path string, in, out any) {
	s.t.Helper()
	var body bytes.Buffer
	if in != nil {
		if err := json.NewEncoder(&body).Encode(in); err != nil {
			s.t.Fatal(err)
		}
	}
	req, err := http.NewRequest(method, s.URL()+path, &body)
	if err != nil {
		s.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.client.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(resp.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	if resp.StatusCode/100 != 2 {
		s.t.Fatalf("%s %s: %s: %s", method, path, resp.Status, answer)
	}
	if out != nil {
		if err := json.Unmarshal(answer, out); err != nil {
			s.t.Fatalf("%s %s: %v", method, path, err)
		}
	}
}

func (s *Server) admin(method, path string, in, out any) {
	s.t.Helper()
	s.do(s.operator, method, path, in, out)
}

type object map[string]any

// AddPrincipal adds a person or an agent. An agent starts with no grants, and
// may post 60 messages a minute.
func (s *Server) AddPrincipal(name string, kind core.Kind) int64 {
	s.t.Helper()
	var made struct {
		Principal struct{ ID int64 }
	}
	s.admin("POST", "/v0/principals", object{"kind": kind.String(), "name": name}, &made)
	id := made.Principal.ID
	if kind == core.KindAgent {
		s.manifest[id] = &manifest{
			DisplayName: name, Tier: "C", Capabilities: []string{"messages.read", "messages.post"}, Channels: []grant{},
			RateLimits: []rate{{"messages.post", 60, 60}},
		}
		s.putManifest(id)
	}
	return id
}

// AddChannel adds a private channel. The operator is a member of it too.
func (s *Server) AddChannel(name string) int64 {
	s.t.Helper()
	var made struct {
		Channel struct{ ID int64 }
	}
	s.admin("POST", "/v1/channels", object{"name": name, "visibility": "private"}, &made)
	s.channels[made.Channel.ID] = name
	return made.Channel.ID
}

func (s *Server) RenameChannel(channelID int64, name string) {
	s.t.Helper()
	s.admin("PUT", fmt.Sprintf("/v1/channels/%d/name", channelID), object{"name": name, "from": s.channels[channelID]}, nil)
	s.channels[channelID] = name
}

func (s *Server) Join(channelID, principalID int64) {
	s.t.Helper()
	s.admin("PUT", fmt.Sprintf("/v1/channels/%s/members/%d", s.channels[channelID], principalID), nil, nil)
}

func (s *Server) Leave(channelID, principalID int64) {
	s.t.Helper()
	s.admin("DELETE", fmt.Sprintf("/v1/channels/%s/members/%d", s.channels[channelID], principalID), nil, nil)
}

func (s *Server) AddNet(channelID int64) int64 {
	s.t.Helper()
	name := fmt.Sprintf("net-%d", len(s.nets)+1)
	var made struct{ Net struct{ ID int64 } }
	s.admin("POST", fmt.Sprintf("/v1/channels/%s/nets", s.channels[channelID]), object{"name": name}, &made)
	s.nets[made.Net.ID] = netRef{channelID, name}
	return made.Net.ID
}

func (s *Server) JoinNet(netID, principalID int64, monitor bool) {
	s.t.Helper()
	n, role := s.nets[netID], "member"
	if monitor {
		role = "monitor"
	}
	s.admin("PUT", fmt.Sprintf("/v1/channels/%s/nets/%s/members/%d", s.channels[n.channel], n.name, principalID), object{"role": role}, nil)
}

type manifest struct {
	DisplayName  string   `json:"display_name"`
	Tier         string   `json:"tier"`
	Capabilities []string `json:"capabilities"`
	Channels     []grant  `json:"channels"`
	RateLimits   []rate   `json:"rate_limits"`
}

type grant struct {
	ChannelID   int64    `json:"channel_id"`
	Permissions []string `json:"permissions"`
}

type rate struct {
	Capability    string `json:"capability"`
	Max           int    `json:"max"`
	WindowSeconds int    `json:"window_seconds"`
}

func (s *Server) putManifest(agentID int64) {
	s.t.Helper()
	s.admin("PUT", fmt.Sprintf("/v1/principals/%d/manifest", agentID), s.manifest[agentID], nil)
}

// Grant replaces an agent's permissions in a channel. An agent that only
// answers in its channel needs "read" and "post".
func (s *Server) Grant(agentID, channelID int64, permissions ...string) {
	s.t.Helper()
	m := s.manifest[agentID]
	kept := []grant{}
	for _, g := range m.Channels {
		if g.ChannelID != channelID {
			kept = append(kept, g)
		}
	}
	if len(permissions) > 0 {
		kept = append(kept, grant{channelID, permissions})
	}
	m.Channels = kept
	s.putManifest(agentID)
}

// Allow replaces an agent's capabilities. AddPrincipal gives it "messages.read"
// and "messages.post".
func (s *Server) Allow(agentID int64, capabilities ...string) {
	s.t.Helper()
	s.manifest[agentID].Capabilities = append([]string{}, capabilities...)
	s.putManifest(agentID)
}

// LimitRate replaces the limit on an agent's use of a capability.
func (s *Server) LimitRate(agentID int64, capability string, most int, window time.Duration) {
	s.t.Helper()
	m := s.manifest[agentID]
	kept := []rate{{capability, most, int(window.Seconds())}}
	for _, r := range m.RateLimits {
		if r.Capability != capability {
			kept = append(kept, r)
		}
	}
	m.RateLimits = kept
	s.putManifest(agentID)
}

func (s *Server) issue(principalID int64) string {
	s.t.Helper()
	var made struct{ Token string }
	s.admin("POST", fmt.Sprintf("/v1/principals/%d/credentials", principalID), object{"label": "livetest"}, &made)
	if made.Token == "" {
		s.t.Fatal("Conch issued no token")
	}
	return made.Token
}

// Credential issues a new credential to an agent.
func (s *Server) Credential(agentID int64) secret.Secret {
	s.t.Helper()
	file := filepath.Join(s.keeper.dir, "token")
	if err := os.WriteFile(file, []byte(s.issue(agentID)), 0o600); err != nil {
		s.t.Fatal(err)
	}
	defer os.Remove(file)
	token, err := secret.FromFile(file)
	if err != nil {
		s.t.Fatal(err)
	}
	return token
}

// Connect connects as an agent, with a new credential.
func (s *Server) Connect(agentID int64) core.Transport {
	s.t.Helper()
	c, err := conch.New(conch.Config{Server: s.URL(), Token: s.Credential(agentID), Timeout: 10 * time.Second})
	if err != nil {
		s.t.Fatal(err)
	}
	return c
}

// Revoke ends all credentials of a principal.
func (s *Server) Revoke(principalID int64) {
	s.t.Helper()
	s.admin("POST", fmt.Sprintf("/v1/principals/%d/credentials/revoke-all", principalID), object{}, nil)
	delete(s.tokens, principalID)
}

// token returns the token that this package uses for a person, or for an agent
// that posts without being asked. It is issued when first needed.
func (s *Server) token(id int64) string {
	s.t.Helper()
	if s.tokens[id] == "" {
		s.tokens[id] = s.issue(id)
	}
	return s.tokens[id]
}

func (s *Server) post(channelID, authorID int64, body object) int64 {
	s.t.Helper()
	var made struct{ Message struct{ ID int64 } }
	s.do(s.token(authorID), "POST", fmt.Sprintf("/v2/channels/%s/messages", s.channels[channelID]), body, &made)
	s.messages[made.Message.ID] = message{channelID, authorID}
	return made.Message.ID
}

// Post posts a message as a person, or as an agent that a test wants to speak.
func (s *Server) Post(channelID, authorID int64, a core.Audience, text string) int64 {
	s.t.Helper()
	body := object{"body": text}
	kind, list, _ := strings.Cut(string(a), ":")
	switch {
	case a == core.ChannelAudience:
	case kind == "net":
		body["audience"] = object{"kind": "net", "net_id": json.RawMessage(list)}
	case kind == "whisper":
		body["audience"] = object{"kind": "principals", "principal_ids": json.RawMessage("[" + list + "]")}
	default:
		s.t.Fatalf("unknown audience %q", a)
	}
	return s.post(channelID, authorID, body)
}

// PostReply posts a message to a thread as a person.
func (s *Server) PostReply(channelID, authorID, rootID int64, text string) int64 {
	s.t.Helper()
	return s.post(channelID, authorID, object{"body": text, "thread_root_id": rootID})
}

func (s *Server) own(messageID int64, method, action string, body any) {
	s.t.Helper()
	m, ok := s.messages[messageID]
	if !ok {
		s.t.Fatalf("message %d wasn't posted through this server's Post", messageID)
	}
	s.do(s.token(m.author), method, fmt.Sprintf("/v2/channels/%s/messages/%d/%s", s.channels[m.channel], messageID, action), body, nil)
}

// Edit changes a message as the person who posted it.
func (s *Server) Edit(messageID int64, text string) {
	s.t.Helper()
	s.own(messageID, "PUT", "body", object{"body": text})
}

// Remove removes a message as the person who posted it.
func (s *Server) Remove(messageID int64) {
	s.t.Helper()
	s.own(messageID, "DELETE", "own", nil)
}
