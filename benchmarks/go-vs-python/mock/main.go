// Command mock is the deterministic stand-in for Conch and a model provider.
// It runs outside the measured cgroup and takes every latency timestamp.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type trigger struct {
	agent                          int
	t0, modelStart, modelEnd, post time.Time
	cancelAt, closedAt             time.Time
	posts, modelCalls              int
	promptBytes                    int
	marked, burst                  bool
}

type message struct {
	id  int64
	raw []byte
}

type channel struct {
	mu      sync.Mutex
	idx     int
	msgs    []message
	cancels []int64
	notify  chan struct{}
	polled  bool
	revoked bool
	human   bool // whoami claims to be a human
	comm    string
	rng     *rand.Rand
	lastTrg int64
}

type setup struct {
	Agents  int     `json:"agents"`
	Seed    int64   `json:"seed"`
	TTFTms  float64 `json:"ttft_ms"`
	Chunks  int     `json:"chunks"`
	GapMs   float64 `json:"gap_ms"`
	DupPct  int     `json:"dup_pct"`
	DropPct int     `json:"drop_pct"`
}

type world struct {
	cfg      setup
	chans    []*channel
	nextID   atomic.Int64
	mu       sync.Mutex
	trg      map[int64]*trigger
	prompts  map[int64][2]string
	posts    []postRec
	keepBody bool
	top      map[string]int
	bad      []string
	marking  bool
	onReply  func(agent int)
	passive  atomic.Int64
	polls    atomic.Int64
	dups     atomic.Int64
	drops    atomic.Int64
}

type postRec struct {
	Agent int    `json:"agent"`
	Root  int64  `json:"root"`
	Body  string `json:"body"`
}

var (
	wmu sync.RWMutex
	w   *world
)

func cur() *world { wmu.RLock(); defer wmu.RUnlock(); return w }

const selfBase = 1000000

func newWorld(c setup) *world {
	n := &world{cfg: c, trg: map[int64]*trigger{}, prompts: map[int64][2]string{}, top: map[string]int{}, keepBody: c.Agents <= 4}
	n.nextID.Store(100)
	for i := 0; i < c.Agents; i++ {
		n.chans = append(n.chans, &channel{idx: i, notify: make(chan struct{}), comm: "default", rng: rand.New(rand.NewSource(c.Seed + int64(i)))})
	}
	return n
}

func writeJSON(rw http.ResponseWriter, code int, v any) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(code)
	_ = json.NewEncoder(rw).Encode(v)
}

type pub struct {
	Agent     int             `json:"agent"`
	Author    int64           `json:"author"`
	Body      string          `json:"body"`
	Root      int64           `json:"root"`
	Audience  json.RawMessage `json:"audience"`
	Removed   bool            `json:"removed"`
	AgeMs     int64           `json:"age_ms"`
	ChannelID int64           `json:"channel_id"`
	Raw       json.RawMessage `json:"raw"`
	Track     bool            `json:"track"`
}

func (n *world) publish(p pub, t0 time.Time) int64 {
	c := n.chans[p.Agent]
	c.mu.Lock()
	id := n.nextID.Add(1)
	m := map[string]any{"schema": "bench.message.v1", "id": id, "channel_id": int64(p.Agent + 1), "author_id": p.Author,
		"created_at": t0.Add(-time.Duration(p.AgeMs) * time.Millisecond).UTC().Format("2006-01-02T15:04:05.000Z"), "body": p.Body, "future_field": "ignored"}
	if p.ChannelID != 0 {
		m["channel_id"] = p.ChannelID
	}
	if p.Root != 0 {
		m["thread_root_id"] = p.Root
	}
	if len(p.Audience) > 0 {
		m["audience"] = p.Audience
	}
	if p.Removed {
		m["removed"] = true
	}
	raw, _ := json.Marshal(m)
	if len(p.Raw) > 0 {
		raw = []byte(strings.ReplaceAll(string(p.Raw), `"$ID"`, strconv.FormatInt(id, 10)))
	}
	if p.Track {
		n.mu.Lock()
		n.trg[id] = &trigger{agent: p.Agent, t0: t0, marked: n.marking}
		n.mu.Unlock()
		c.lastTrg = id
	}
	c.msgs = append(c.msgs, message{id, raw})
	close(c.notify)
	c.notify = make(chan struct{})
	c.mu.Unlock()
	return id
}

func (n *world) auth(r *http.Request) *channel {
	i, err := strconv.Atoi(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer tok-"))
	if err != nil || i < 0 || i >= len(n.chans) {
		return nil
	}
	c := n.chans[i]
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.revoked {
		return nil
	}
	return c
}

func (n *world) violation(s string) { n.mu.Lock(); n.bad = append(n.bad, s); n.mu.Unlock() }

func conch(rw http.ResponseWriter, r *http.Request) {
	n := cur()
	c := n.auth(r)
	if c == nil {
		writeJSON(rw, 401, map[string]string{"code": "unauthorized"})
		return
	}
	if r.URL.Path == "/v1/whoami" {
		kind := "agent"
		if c.human {
			kind = "human"
		}
		writeJSON(rw, 200, map[string]any{"id": selfBase + c.idx, "kind": kind, "name": fmt.Sprintf("agent-%d", c.idx)})
		return
	}
	parts := strings.Split(r.URL.Path, "/")
	if len(parts) != 5 || parts[3] != fmt.Sprintf("ch-%d", c.idx) {
		n.violation(fmt.Sprintf("agent %d requested %s", c.idx, r.URL.Path))
		writeJSON(rw, 404, map[string]string{"code": "channel_not_found"})
		return
	}
	switch {
	case parts[4] == "members":
		writeJSON(rw, 200, map[string]any{"members": []map[string]any{
			{"principal_id": 1, "kind": "human", "name": "ann"}, {"principal_id": 2, "kind": "human", "name": "ben"},
			{"principal_id": 3, "kind": "human", "name": "cat"},
			{"principal_id": 4, "kind": "human", "name": "gus", "history_after": 105, "guest": map[string]string{"handle": "g4"}},
			{"principal_id": 5, "kind": "human", "name": "gia", "guest": map[string]string{"handle": "g5"}},
			{"principal_id": 6, "kind": "agent", "name": "otherbot"},
			{"principal_id": 7, "kind": "human", "name": "exguest", "history_after": 105},
			{"principal_id": selfBase + c.idx, "kind": "agent", "name": fmt.Sprintf("agent-%d", c.idx)}}})
	case r.Method == "GET":
		n.poll(rw, r, c)
	case r.Method == "POST":
		n.post(rw, r, c)
	}
}

func (n *world) poll(rw http.ResponseWriter, r *http.Request, c *channel) {
	n.polls.Add(1)
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	wait, _ := strconv.Atoi(r.URL.Query().Get("wait_ms"))
	deadline := time.NewTimer(time.Duration(wait) * time.Millisecond)
	defer deadline.Stop()
	for {
		c.mu.Lock()
		c.polled = true
		i := sort.Search(len(c.msgs), func(i int) bool { return c.msgs[i].id > after })
		avail := len(c.msgs) - i
		if avail > 0 || len(c.cancels) > 0 {
			if n.cfg.DropPct > 0 && c.rng.Intn(100) < n.cfg.DropPct {
				c.mu.Unlock()
				n.drops.Add(1)
				panic(http.ErrAbortHandler)
			}
			if n.cfg.DupPct > 0 && c.rng.Intn(100) < n.cfg.DupPct && i > 0 {
				i = max(0, i-3)
				n.dups.Add(1)
			}
			var b strings.Builder
			b.WriteString(`{"community":"` + c.comm + `","messages":[`)
			for k, m := range c.msgs[i:min(len(c.msgs), i+100)] {
				if k > 0 {
					b.WriteByte(',')
				}
				b.Write(m.raw)
			}
			cj, _ := json.Marshal(append([]int64{}, c.cancels...))
			c.cancels = nil
			c.mu.Unlock()
			b.WriteString(`],"cancels":` + string(cj) + `}`)
			rw.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(rw, b.String())
			return
		}
		ch := c.notify
		revoked := c.revoked
		c.mu.Unlock()
		if revoked {
			writeJSON(rw, 401, map[string]string{"code": "unauthorized"})
			return
		}
		select {
		case <-ch:
		case <-deadline.C:
			writeJSON(rw, 200, map[string]any{"community": c.comm, "messages": []int{}, "cancels": []int{}})
			return
		case <-r.Context().Done():
			return
		}
	}
}

func (n *world) post(rw http.ResponseWriter, r *http.Request, c *channel) {
	var in struct {
		Body string `json:"body"`
		Root int64  `json:"thread_root_id"`
	}
	raw, _ := io.ReadAll(r.Body)
	now := time.Now()
	if json.Unmarshal(raw, &in) != nil {
		n.violation("bad post JSON")
		writeJSON(rw, 400, map[string]string{"code": "invalid_request"})
		return
	}
	tid := int64(0)
	fmt.Sscanf(in.Body, "re:%d", &tid)
	n.mu.Lock()
	if n.keepBody {
		n.posts = append(n.posts, postRec{c.idx, in.Root, in.Body})
	}
	fail := false
	if in.Root == 0 {
		n.top[in.Body]++
	} else {
		if tid == 0 {
			tid = in.Root
		}
		if t := n.trg[tid]; t != nil {
			t.posts++
			t.post = now
			if t.agent != c.idx {
				n.bad = append(n.bad, "cross-agent reply")
			}
			if !t.cancelAt.IsZero() && t.posts == 1 && now.Sub(t.cancelAt) > 250*time.Millisecond && t.closedAt.IsZero() && t.modelEnd.IsZero() {
				n.bad = append(n.bad, "posted after cancel")
			}
		}
		u := n.prompts[tid][1]
		fail = strings.Contains(u[max(0, strings.LastIndex(u, "<request-")):], "[[fault:post500]]")
	}
	cb := n.onReply
	n.mu.Unlock()
	if fail {
		writeJSON(rw, 500, map[string]string{"code": "internal_error"})
		return
	}
	id := n.publish(pub{Agent: c.idx, Author: int64(selfBase + c.idx), Body: in.Body, Root: in.Root}, now)
	writeJSON(rw, 201, map[string]any{"message": map[string]any{"id": id}})
	if cb != nil && in.Root != 0 {
		cb(c.idx)
	}
}

const filler = "The keeper of the lighthouse notes the tide, "

func model(rw http.ResponseWriter, r *http.Request) {
	n := cur()
	var in struct {
		ID     int64  `json:"request_id"`
		System string `json:"system"`
		User   string `json:"user"`
	}
	raw, _ := io.ReadAll(r.Body)
	start := time.Now()
	if r.Header.Get("Authorization") != "" {
		n.violation("Conch token sent to model")
	}
	if json.Unmarshal(raw, &in) != nil {
		n.violation("bad model JSON")
	}
	n.mu.Lock()
	if n.keepBody {
		n.prompts[in.ID] = [2]string{in.System, in.User}
	}
	t := n.trg[in.ID]
	calls := 1
	if t != nil {
		t.modelCalls++
		calls = t.modelCalls
		t.modelStart = start
		t.promptBytes = len(in.System) + len(in.User)
	}
	n.mu.Unlock()
	fault := ""
	if n.keepBody {
		req := in.User[max(0, strings.LastIndex(in.User, "<request-")):]
		if i := strings.LastIndex(req, "[[fault:"); i >= 0 {
			fault = req[i+8 : i+strings.Index(req[i:], "]]")]
		}
	}
	fl := rw.(http.Flusher)
	switch {
	case fault == "429once" && calls == 1, fault == "429":
		rw.Header().Set("Retry-After-Ms", "20")
		writeJSON(rw, 429, map[string]string{"code": "rate_limited"})
		return
	case fault == "503":
		rw.Header().Set("Retry-After-Ms", "20")
		writeJSON(rw, 503, map[string]string{})
		return
	case fault == "500":
		writeJSON(rw, 500, map[string]string{})
		return
	case fault == "malformed":
		_, _ = io.WriteString(rw, "{\"delta\":\"x\"}\nnot json\n")
		return
	case fault == "early":
		_, _ = io.WriteString(rw, "{\"delta\":\"x\"}\n")
		return
	case fault == "big":
		for i := 0; i < 80; i++ {
			fmt.Fprintf(rw, "{\"delta\":\"%s\"}\n", strings.Repeat("a", 32*1024))
		}
		_, _ = io.WriteString(rw, "{\"done\":true}\n")
		return
	case fault == "hang":
		_, _ = io.WriteString(rw, "{\"delta\":\"x\"}\n")
		fl.Flush()
		<-r.Context().Done()
		n.closed(in.ID)
		return
	case fault == "long":
		fmt.Fprintf(rw, "{\"delta\":\"re:%d %s\"}\n{\"done\":true}\n", in.ID, strings.Repeat("é", 9000))
		return
	}
	sleep := func(ms float64) bool {
		if ms <= 0 {
			return true
		}
		select {
		case <-time.After(time.Duration(ms * float64(time.Millisecond))):
			return true
		case <-r.Context().Done():
			n.closed(in.ID)
			return false
		}
	}
	if !sleep(n.cfg.TTFTms) {
		return
	}
	for i := 0; i < n.cfg.Chunks; i++ {
		if i == 0 {
			fmt.Fprintf(rw, "{\"delta\":\"re:%d \\u0007@ann \"}\n", in.ID)
		} else {
			_, _ = io.WriteString(rw, `{"delta":"`+filler+`"}`+"\n")
		}
		if n.cfg.GapMs > 0 {
			fl.Flush()
			if !sleep(n.cfg.GapMs) {
				return
			}
		}
	}
	n.mu.Lock()
	if t != nil {
		t.modelEnd = time.Now()
	}
	n.mu.Unlock()
	_, _ = io.WriteString(rw, "{\"done\":true}\n")
}

func (n *world) closed(id int64) {
	n.mu.Lock()
	if t := n.trg[id]; t != nil && t.closedAt.IsZero() {
		t.closedAt = time.Now()
	}
	n.mu.Unlock()
}

func (n *world) cancel(agent int, id int64) {
	n.mu.Lock()
	if t := n.trg[id]; t != nil {
		t.cancelAt = time.Now()
	}
	n.mu.Unlock()
	c := n.chans[agent]
	c.mu.Lock()
	c.cancels = append(c.cancels, id)
	close(c.notify)
	c.notify = make(chan struct{})
	c.mu.Unlock()
}

type load struct {
	Kind        string  `json:"kind"` // open, closed, burst
	Rate        float64 `json:"rate"` // triggers per second, all agents
	Passive     int     `json:"passive"`
	DurationMs  int     `json:"duration_ms"`
	Outstanding int     `json:"outstanding"`
	PerAgent    int     `json:"per_agent"`
	CancelPct   int     `json:"cancel_pct"`
	Mark        bool    `json:"mark"`
	Seed        int64   `json:"seed"`
}

var words = strings.Fields("tide harbor lantern bridge market winter forest signal copper garden river window engine paper stone ladder music shadow orange valley")

func sentence(r *rand.Rand, k int) string {
	s := make([]string, k)
	for i := range s {
		s[i] = words[r.Intn(len(words))]
	}
	return strings.Join(s, " ")
}

func (n *world) run(l load) int {
	n.mu.Lock()
	n.marking = l.Mark
	n.mu.Unlock()
	rng := rand.New(rand.NewSource(l.Seed))
	var rm sync.Mutex
	sent := 0
	fire := func(a int, t0 time.Time) int64 {
		rm.Lock()
		var ps []string
		for i := 0; i < l.Passive; i++ {
			ps = append(ps, sentence(rng, 16))
		}
		q := sentence(rng, 12)
		sent++
		rm.Unlock()
		for _, p := range ps {
			n.passive.Add(1)
			n.publish(pub{Agent: a, Author: 2, Body: p}, t0)
		}
		return n.publish(pub{Agent: a, Author: 1, Body: fmt.Sprintf("@agent-%d %s", a, q), Track: true}, t0)
	}
	start := time.Now()
	end := start.Add(time.Duration(l.DurationMs) * time.Millisecond)
	switch l.Kind {
	case "open":
		gap := time.Duration(float64(time.Second) / l.Rate)
		perm := rng.Perm(len(n.chans))
		for k := 0; ; k++ {
			at := start.Add(time.Duration(k) * gap)
			if at.After(end) {
				break
			}
			time.Sleep(time.Until(at))
			a := perm[k%len(perm)]
			id := fire(a, at)
			if l.CancelPct > 0 && k%100 < l.CancelPct {
				time.AfterFunc(30*time.Millisecond, func() { n.cancel(a, id) })
			}
		}
	case "closed":
		var stop atomic.Bool
		n.mu.Lock()
		n.onReply = func(a int) {
			if !stop.Load() {
				go fire(a, time.Now())
			}
		}
		n.mu.Unlock()
		for a := 0; a < min(l.Outstanding, len(n.chans)); a++ {
			fire(a, time.Now())
		}
		time.Sleep(time.Until(end))
		stop.Store(true)
		n.mu.Lock()
		n.onReply = nil
		n.mu.Unlock()
	case "burst":
		for i := 0; i < l.PerAgent; i++ {
			for a := range n.chans {
				fire(a, time.Now())
			}
		}
	}
	return sent
}

func pct(v []float64, p float64) float64 {
	if len(v) == 0 {
		return -1
	}
	return v[min(len(v)-1, int(p*float64(len(v))))]
}

func summary(v []float64) map[string]float64 {
	sort.Float64s(v)
	return map[string]float64{"n": float64(len(v)), "p50": pct(v, .5), "p95": pct(v, .95), "p99": pct(v, .99), "max": pct(v, 1)}
}

func (n *world) results() map[string]any {
	n.mu.Lock()
	defer n.mu.Unlock()
	var total, over, canc []float64
	sent, replied, dup, cancelled, inWindow, prompt := 0, 0, 0, 0, 0, 0
	var first, last time.Time
	for _, t := range n.trg {
		if !t.marked {
			continue
		}
		sent++
		if first.IsZero() || t.t0.Before(first) {
			first = t.t0
		}
		if !t.closedAt.IsZero() && !t.cancelAt.IsZero() {
			canc = append(canc, ms(t.closedAt.Sub(t.cancelAt)))
		}
		if !t.cancelAt.IsZero() {
			cancelled++
		}
		if t.posts > 1 {
			dup++
		}
		if t.posts > 0 {
			replied++
			prompt += t.promptBytes
			if t.post.After(last) {
				last = t.post
			}
			total = append(total, ms(t.post.Sub(t.t0)))
			if !t.modelEnd.IsZero() {
				over = append(over, ms(t.modelStart.Sub(t.t0)+t.post.Sub(t.modelEnd)))
			}
		}
	}
	_ = inWindow
	return map[string]any{"sent": sent, "replied": replied, "duplicates": dup, "cancel_requested": cancelled, "prompt_bytes": prompt,
		"span_s": last.Sub(first).Seconds(), "latency_ms": summary(total), "overhead_ms": summary(over), "cancel_ms": summary(canc),
		"violations": append([]string{}, n.bad...), "top_posts": len(n.top), "top_dups": topDups(n.top), "passive": n.passive.Load(),
		"polls": n.polls.Load(), "dup_pages": n.dups.Load(), "dropped_conns": n.drops.Load()}
}

func topDups(m map[string]int) int {
	d := 0
	for _, v := range m {
		if v > 1 {
			d++
		}
	}
	return d
}

func ms(d time.Duration) float64 { return float64(d) / 1e6 }

func admin(rw http.ResponseWriter, r *http.Request) {
	dec := func(v any) bool {
		if err := json.NewDecoder(r.Body).Decode(v); err != nil && err != io.EOF {
			writeJSON(rw, 400, err.Error())
			return false
		}
		return true
	}
	n := cur()
	switch strings.TrimPrefix(r.URL.Path, "/admin/") {
	case "setup":
		var c setup
		if dec(&c) {
			wmu.Lock()
			w = newWorld(c)
			wmu.Unlock()
			writeJSON(rw, 200, "ok")
		}
	case "publish":
		p := pub{Track: true}
		if dec(&p) {
			writeJSON(rw, 200, map[string]int64{"id": n.publish(p, time.Now())})
		}
	case "chan": // {agent, revoked, human, community, repoll}
		var p struct {
			Agent     int
			Revoked   *bool
			Human     *bool
			Community *string
			Repoll    bool
		}
		if dec(&p) {
			c := n.chans[p.Agent]
			c.mu.Lock()
			if p.Revoked != nil {
				c.revoked = *p.Revoked
			}
			if p.Human != nil {
				c.human = *p.Human
			}
			if p.Community != nil {
				c.comm = *p.Community
			}
			if p.Repoll {
				c.polled = false
			}
			close(c.notify)
			c.notify = make(chan struct{})
			c.mu.Unlock()
			writeJSON(rw, 200, "ok")
		}
	case "cancel":
		var p struct {
			Agent int
			ID    int64
		}
		if dec(&p) {
			n.cancel(p.Agent, p.ID)
			writeJSON(rw, 200, "ok")
		}
	case "ready":
		ready := 0
		for _, c := range n.chans {
			c.mu.Lock()
			if c.polled {
				ready++
			}
			c.mu.Unlock()
		}
		writeJSON(rw, 200, map[string]int{"ready": ready})
	case "load":
		var l load
		if dec(&l) {
			writeJSON(rw, 200, map[string]int{"sent": n.run(l)})
		}
	case "results":
		writeJSON(rw, 200, n.results())
	case "detail":
		n.mu.Lock()
		calls := map[int64]int{}
		closed := map[int64]bool{}
		for id, t := range n.trg {
			calls[id] = t.modelCalls
			closed[id] = !t.closedAt.IsZero()
		}
		out := map[string]any{"posts": append([]postRec{}, n.posts...), "prompts": n.prompts, "model_calls": calls, "closed": closed, "violations": n.bad}
		b, _ := json.Marshal(out)
		n.mu.Unlock()
		_, _ = rw.Write(b)
	default:
		rw.WriteHeader(404)
	}
}

func main() {
	addr := flag.String("listen", "127.0.0.1:19080", "")
	flag.Parse()
	w = newWorld(setup{Agents: 1})
	mux := http.NewServeMux()
	mux.HandleFunc("/admin/", admin)
	mux.HandleFunc("/model/chat", model)
	mux.HandleFunc("/", conch)
	log.Fatal((&http.Server{Addr: *addr, Handler: mux}).ListenAndServe())
}
