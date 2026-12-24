// Package memory is a stand-in for Conch that lives in memory, for tests and
// offline examples. It models only what core.Transport can show, and refuses
// what Conch refuses. transporttest holds it and the real client to the same
// behaviour; faults.go adds what a healthy server never does.
//
// Methods of Server set the scene, as an operator or another person would.
// They panic if Conch would refuse, because that is a mistake in the test.
//
// Time comes from the time package, so testing/synctest controls it.
//
// A test that passes here can still fail against Conch, because this server
// is kinder or simpler in these ways:
//   - Reply checks the channel and the audience in the same step as it posts.
//     A real client must look first, so something can change in between. It
//     also needs a read grant for that, and spends its read limit.
//   - Each call spends one read of a limit on messages.read. With a real client,
//     Events, Event and Recent spend two if there are messages, and Reply up to
//     five. Give an agent a read limit that allows for that.
//   - It can't express an audience of an unknown kind. A real client needs its
//     own test that it never takes one for the whole channel.
//   - It has no archived or announcement-only channels, disabled principals,
//     bans, payloads, files or restored history, and no webhooks, which can
//     post as a person.
//   - The size limit counts only the text, not the whole request.
package memory

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/njdaniel/conch-agents/core"
)

const (
	pageSize = 100     // the most Conch returns at once
	maxPost  = 1 << 20 // Conch's limit on a whole request, so slightly generous here

	readCapability = "messages.read"
	postCapability = "messages.post"

	// removedNotice replaces the text of a removed message. The wording isn't
	// Conch's: rely on Event.Removed, not on this.
	removedNotice = "[removed]"
)

// Server is one community. Ids of each sort count up from 1, so two servers
// reuse the same ones. It is safe for concurrent use.
type Server struct {
	instance, community string

	mu         sync.Mutex
	principals []*principal // by id, from 1; likewise below
	channels   []*channel
	nets       []*net
	messages   []*message
	faults     map[Fault]bool
	lostReply  core.TransportErrorKind // see LoseReplies
}

type principal struct {
	id         int64
	kind       core.Kind
	name       string
	guest      bool
	credential int // which generation of credentials still works
	grants     map[grant]bool
	limits     map[string]*limit // by capability
}

type grant struct {
	channel    int64
	permission string
}

type limit struct {
	most   int
	window time.Duration
	uses   []time.Time
}

type channel struct {
	id      int64
	name    string
	members map[int64]*member
}

type member struct {
	// historyAfter is nil without a bound. Unlike in core.Principal, zero is
	// a real bound here: a guest admitted to an empty channel has it, and
	// sees everything, although the member list then leaves the bound out.
	historyAfter *int64
}

type net struct {
	id      int64
	channel *channel
	monitor map[int64]bool // everyone on the net, and whether they only listen
}

type message struct {
	id, root  int64
	channel   *channel
	author    int64
	text      string
	createdAt time.Time
	editedAt  time.Time
	removed   bool
	audience  core.Audience
	net       *net
	// readers is fixed when the message is posted. It is nil, and unused, for
	// ChannelAudience.
	readers []int64
}

// New returns an empty community on a server. instance must be as
// core.NormalizeOrigin returns it.
func New(instance, community string) *Server {
	s := &Server{instance: instance, community: community}
	if err := s.scope(1, core.ChannelAudience).Validate(); err != nil {
		panic("memory: " + err.Error())
	}
	return s
}

// AddPrincipal adds a person or an agent. An agent can do nothing until it has
// joined a channel and been given a Grant there.
func (s *Server) AddPrincipal(name string, kind core.Kind) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addPrincipal(name, kind).id
}

func (s *Server) addPrincipal(name string, kind core.Kind) *principal {
	must(kind == core.KindHuman || kind == core.KindAgent, "a principal is a human or an agent")
	must(name != "" && !slices.ContainsFunc(s.principals, func(p *principal) bool { return p.name == name }),
		"principal names are unique and not empty")
	p := &principal{id: int64(len(s.principals) + 1), kind: kind, name: name,
		grants: map[grant]bool{}, limits: map[string]*limit{}}
	s.principals = append(s.principals, p)
	return p
}

// AddGuest adds a person who is visiting one channel, and sees only what is
// posted from now on.
func (s *Server) AddGuest(channelID int64, name string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := s.channel(channelID)
	p := s.addPrincipal(name, core.KindHuman)
	p.guest = true
	s.join(ch, p)
	return p.id
}

// ConvertGuest turns a guest into an ordinary person. They keep the history
// bounds they had.
func (s *Server) ConvertGuest(guestID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.principal(guestID)
	must(p.guest, "not a guest")
	p.guest = false
}

// AddChannel adds an empty channel. To recreate one, rename it first.
func (s *Server) AddChannel(name string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	must(name != "" && s.named(name) == nil, "channel names are unique and not empty")
	ch := &channel{id: int64(len(s.channels) + 1), name: name, members: map[int64]*member{}}
	s.channels = append(s.channels, ch)
	return ch.id
}

// RenameChannel frees the old name for another channel.
func (s *Server) RenameChannel(channelID int64, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := s.channel(channelID)
	must(name != "" && s.named(name) == nil, "channel names are unique and not empty")
	ch.name = name
}

// Join adds a principal to a channel. It changes nothing for a member.
func (s *Server) Join(channelID, principalID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.join(s.channel(channelID), s.principal(principalID))
}

func (s *Server) join(ch *channel, p *principal) {
	if ch.members[p.id] != nil {
		return
	}
	m := &member{}
	if p.guest {
		var newest int64
		for _, msg := range s.messages {
			if msg.channel == ch {
				newest = msg.id
			}
		}
		m.historyAfter = &newest
	}
	ch.members[p.id] = m
}

// Leave removes a principal from a channel and from its nets.
func (s *Server) Leave(channelID, principalID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := s.channel(channelID)
	delete(ch.members, principalID)
	for _, n := range s.nets {
		if n.channel == ch {
			delete(n.monitor, principalID)
		}
	}
}

// SetHistory sets a member's history bound, or removes it if after is nil. A
// guest without one sees nothing. Conch has no such route; this is for testing
// states that it should never reach.
func (s *Server) SetHistory(channelID, principalID int64, after *int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.channel(channelID).members[principalID]
	must(m != nil, "not a member of the channel")
	m.historyAfter = clone(after)
}

// AddNet adds an empty net to a channel.
func (s *Server) AddNet(channelID int64) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := &net{id: int64(len(s.nets) + 1), channel: s.channel(channelID), monitor: map[int64]bool{}}
	s.nets = append(s.nets, n)
	return n.id
}

// JoinNet puts a channel member on a net. A monitor may listen but not post.
func (s *Server) JoinNet(netID, principalID int64, monitor bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := at(s.nets, netID)
	must(n != nil && n.channel.members[principalID] != nil, "no such net, or not a member of its channel")
	n.monitor[principalID] = monitor
}

// LeaveNet takes a principal off a net. They keep what they were sent.
func (s *Server) LeaveNet(netID, principalID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := at(s.nets, netID)
	must(n != nil, "no such net")
	delete(n.monitor, principalID)
}

// Grant replaces what an agent may do in a channel, in Conch's own words:
// read, post, post_net, whisper and whisper_agent. None implies another.
func (s *Server) Grant(agentID, channelID int64, permissions ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.principal(agentID)
	must(p.kind == core.KindAgent, "only agents have grants")
	s.channel(channelID)
	all := []string{"read", "post", "post_net", "whisper", "whisper_agent"}
	for _, perm := range all {
		delete(p.grants, grant{channelID, perm})
	}
	for _, perm := range permissions {
		must(slices.Contains(all, perm), "unknown permission")
		p.grants[grant{channelID, perm}] = true
	}
}

// LimitRate lets an agent use messages.read or messages.post at most so often
// in any window of whole seconds, across all channels. Setting it again keeps
// the uses already counted.
func (s *Server) LimitRate(agentID int64, capability string, most int, window time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.principal(agentID)
	must(p.kind == core.KindAgent, "only agents have rate limits")
	must(capability == readCapability || capability == postCapability, "unknown capability")
	must(most > 0 && window >= time.Second && window%time.Second == 0, "a limit is positive, over whole seconds")
	l := p.limits[capability]
	if l == nil {
		l = &limit{}
		p.limits[capability] = l
	}
	l.most, l.window = most, window
}

// Post posts a new message as anyone, under the same rules as they would have.
func (s *Server) Post(channelID, authorID int64, a core.Audience, text string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, err := s.post(s.principal(authorID), s.channel(channelID), a, text)
	if err != nil {
		panic("memory: post refused: " + err.Error())
	}
	return id
}

// PostReply replies to a thread's first message as anyone. The reply takes
// that message's audience.
func (s *Server) PostReply(channelID, authorID, rootID int64, text string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, err := s.reply(s.principal(authorID), s.channel(channelID), rootID, "", text)
	if err != nil {
		panic("memory: reply refused: " + err.Error())
	}
	return id
}

// Edit changes a message's text, as its author would.
func (s *Server) Edit(messageID int64, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := at(s.messages, messageID)
	must(m != nil && !m.removed && strings.TrimSpace(text) != "", "no such message, or no text")
	last := m.createdAt
	if m.editedAt.After(last) {
		last = m.editedAt
	}
	m.text, m.editedAt = text, now()
	if !m.editedAt.After(last) {
		m.editedAt = last.Add(time.Millisecond)
	}
}

// Remove replaces a message's text with a notice, as a moderator would.
func (s *Server) Remove(messageID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := at(s.messages, messageID)
	must(m != nil, "no such message")
	m.removed, m.text, m.editedAt = true, removedNotice, time.Time{}
}

// Connect returns a transport with a new credential for a principal. Conch
// gives one to people too, and it is up to the caller to refuse it.
func (s *Server) Connect(principalID int64) core.Transport {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.principal(principalID)
	return &transport{s: s, me: p, credential: p.credential, names: map[int64]string{}}
}

// Revoke ends every credential a principal has. Connect gives a new one.
func (s *Server) Revoke(principalID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.principal(principalID).credential++
}

// Everything below expects s.mu to be held.

func (s *Server) scope(channelID int64, a core.Audience) core.Scope {
	return core.Scope{Instance: s.instance, Community: s.community, ChannelID: channelID, Audience: a}
}

func (s *Server) principal(id int64) *principal {
	p := at(s.principals, id)
	must(p != nil, "no such principal")
	return p
}

func (s *Server) channel(id int64) *channel {
	ch := at(s.channels, id)
	must(ch != nil, "no such channel")
	return ch
}

func (s *Server) named(name string) *channel {
	for _, ch := range s.channels {
		if ch.name == name {
			return ch
		}
	}
	return nil
}

// allow applies an agent's grants, and then its rate limit, so that a refused
// call costs nothing. People have neither.
func (s *Server) allow(p *principal, ch *channel, capability string, permissions ...string) error {
	if p.kind == core.KindHuman {
		return nil
	}
	for _, perm := range permissions {
		if !p.grants[grant{ch.id, perm}] {
			return refuse(core.TransportForbidden)
		}
	}
	l := p.limits[capability]
	if l == nil {
		return nil
	}
	t := time.Now()
	l.uses = slices.DeleteFunc(l.uses, func(u time.Time) bool { return t.Sub(u) >= l.window })
	if len(l.uses) >= l.most {
		wait := l.window - t.Sub(l.uses[len(l.uses)-l.most])  // more than most if it was lowered
		wait = (wait + time.Second - 1).Truncate(time.Second) // Retry-After is in whole seconds
		return &core.TransportError{Kind: core.TransportRateLimited, RetryAfter: wait}
	}
	l.uses = append(l.uses, t)
	return nil
}

// visible is Conch's rule for who may read a message.
func visible(p *principal, m *message) bool {
	mem := m.channel.members[p.id]
	if mem == nil {
		return false
	}
	if m.audience != core.ChannelAudience && !slices.Contains(m.readers, p.id) {
		return false
	}
	if mem.historyAfter == nil {
		return !p.guest
	}
	root := m.root
	if root == 0 {
		root = m.id
	}
	return root > *mem.historyAfter
}

func (s *Server) post(p *principal, ch *channel, a core.Audience, text string) (int64, error) {
	if ch.members[p.id] == nil {
		return 0, refuse(core.TransportNotFound)
	}
	if a.Validate() != nil || len(text) >= maxPost {
		return 0, refuse(core.TransportRejected)
	}
	m := &message{channel: ch, author: p.id, text: text, audience: a}
	kind, ids := parts(a)
	if kind == "net" {
		m.net = at(s.nets, ids[0])
	}
	if kind == "whisper" {
		if p.guest {
			return 0, refuse(core.TransportForbidden)
		}
		m.readers = ids
	}
	if err := s.mayPost(p, m); err != nil {
		return 0, err
	}
	switch kind {
	case "net":
		for id := range m.net.monitor {
			m.readers = append(m.readers, id)
		}
	case "whisper":
		outsider := func(id int64) bool { return ch.members[id] == nil }
		if !slices.Contains(ids, p.id) || slices.ContainsFunc(ids, outsider) {
			return 0, refuse(core.TransportRejected)
		}
	}
	return s.store(m), nil
}

// reply posts to a thread. If want isn't empty and the reply would have any
// other audience, it is refused. Conch has no such check: it goes by the
// thread's first message alone.
func (s *Server) reply(p *principal, ch *channel, rootID int64, want core.Audience, text string) (int64, error) {
	if ch.members[p.id] == nil {
		return 0, refuse(core.TransportNotFound)
	}
	if len(text) >= maxPost {
		return 0, refuse(core.TransportRejected)
	}
	root := at(s.messages, rootID)
	if root == nil || root.channel != ch || root.root != 0 || root.removed || !visible(p, root) {
		return 0, refuse(core.TransportNotFound) // one answer, so it can't be used to probe
	}
	m := &message{root: rootID, channel: ch, author: p.id, text: text, audience: root.audience, net: root.net, readers: root.readers}
	if err := s.mayPost(p, m); err != nil {
		return 0, err
	}
	if m.audience != core.ChannelAudience {
		m.readers = nil
		for _, id := range root.readers {
			if m.net != nil {
				if _, on := m.net.monitor[id]; !on {
					continue
				}
			}
			if ch.members[id] != nil {
				m.readers = append(m.readers, id)
			}
		}
		if m.net == nil {
			var err error
			if m.audience, err = core.WhisperAudience(m.readers...); err != nil {
				return 0, refuse(core.TransportRejected) // nobody else is left
			}
		}
	}
	if want != "" && m.audience != want {
		return 0, refuse(core.TransportRejected)
	}
	return s.store(m), nil
}

// mayPost checks that p may speak to m's audience, and that m says something.
func (s *Server) mayPost(p *principal, m *message) error {
	permissions := []string{"post"}
	kind, _ := parts(m.audience)
	switch kind {
	case "net":
		permissions = []string{"post_net"}
	case "whisper":
		permissions = []string{"whisper"}
		for _, id := range m.readers {
			other := at(s.principals, id)
			if id != p.id && m.channel.members[id] != nil && other.kind == core.KindAgent {
				permissions = append(permissions, "whisper_agent")
				break
			}
		}
	}
	if err := s.allow(p, m.channel, postCapability, permissions...); err != nil {
		return err
	}
	if strings.TrimSpace(m.text) == "" {
		return refuse(core.TransportRejected)
	}
	if kind == "net" {
		if m.net == nil || m.net.channel != m.channel {
			return refuse(core.TransportNotFound)
		}
		monitor, on := m.net.monitor[p.id]
		if !on {
			return refuse(core.TransportNotFound)
		}
		if monitor {
			return refuse(core.TransportForbidden)
		}
	}
	return nil
}

func (s *Server) store(m *message) int64 {
	m.id, m.createdAt = int64(len(s.messages)+1), now()
	s.messages = append(s.messages, m)
	return m.id
}

// person describes a principal as the channel's member list does. Someone who
// has left is only an id.
func (s *Server) person(ch *channel, id int64) core.Principal {
	mem := ch.members[id]
	if mem == nil {
		return core.Principal{ID: id}
	}
	p := s.principal(id)
	out := core.Principal{ID: id, Kind: p.kind, Name: p.name, Guest: p.guest}
	if mem.historyAfter != nil && *mem.historyAfter != 0 { // Conch leaves out a zero
		out.HistoryAfter = clone(mem.historyAfter)
	}
	return out
}

func (s *Server) event(m *message) core.Event {
	return core.Event{
		ID: m.id, Scope: s.scope(m.channel.id, m.audience), Author: s.person(m.channel, m.author),
		CreatedAt: m.createdAt, Text: m.text, ThreadRootID: m.root, EditedAt: m.editedAt, Removed: m.removed,
	}
}

// transport is one principal's connection.
type transport struct {
	s          *Server
	me         *principal
	credential int
	// names holds the name each channel was resolved by. Conch finds channels
	// by name, so this is what shows that a name now means another channel.
	names map[int64]string
}

// begin locks the server and checks what comes before any request. Without an
// error, the caller must unlock.
func (t *transport) begin(ctx context.Context) error {
	if ctx.Err() != nil {
		return refuse(core.TransportTimeout)
	}
	t.s.mu.Lock()
	kind := core.TransportErrorKind(0)
	if t.s.faults[Outage] {
		kind = core.TransportUnavailable
	} else if t.credential != t.me.credential {
		kind = core.TransportUnauthorized
	}
	if kind != 0 {
		t.s.mu.Unlock()
		return refuse(kind)
	}
	return nil
}

// find returns the channel a scope names, if it still has the name it was
// resolved by and t's principal is a member.
func (t *transport) find(sc core.Scope) (*channel, error) {
	if sc.Validate() != nil {
		return nil, refuse(core.TransportRejected)
	}
	if sc.Instance != t.s.instance || sc.Community != t.s.community {
		return nil, refuse(core.TransportNotFound)
	}
	ch := t.s.named(t.names[sc.ChannelID])
	if ch == nil || ch.members[t.me.id] == nil {
		return nil, refuse(core.TransportNotFound)
	}
	if ch.id != sc.ChannelID {
		return nil, refuse(core.TransportScopeChanged)
	}
	return ch, nil
}

// read returns what t's principal can see in a channel, oldest first.
func (t *transport) read(sc core.Scope) ([]*message, error) {
	ch, err := t.find(sc)
	if err != nil {
		return nil, err
	}
	if err := t.s.allow(t.me, ch, readCapability, "read"); err != nil {
		return nil, err
	}
	var out []*message
	for _, m := range t.s.messages {
		if m.channel == ch && visible(t.me, m) {
			out = append(out, m)
		}
	}
	return out, nil
}

func (t *transport) events(ms []*message) []core.Event {
	out := make([]core.Event, len(ms))
	for i, m := range ms {
		out[i] = t.s.event(m)
	}
	return out
}

func (t *transport) Identity(ctx context.Context) (core.Principal, error) {
	if err := t.begin(ctx); err != nil {
		return core.Principal{}, err
	}
	defer t.s.mu.Unlock()
	return core.Principal{ID: t.me.id, Kind: t.me.kind, Name: t.me.name, Guest: t.me.guest}, nil
}

func (t *transport) Resolve(ctx context.Context, channelName string) (core.Scope, error) {
	if err := t.begin(ctx); err != nil {
		return core.Scope{}, err
	}
	defer t.s.mu.Unlock()
	ch := t.s.named(channelName)
	if ch == nil || ch.members[t.me.id] == nil {
		return core.Scope{}, refuse(core.TransportNotFound)
	}
	t.names[ch.id] = channelName
	return t.s.scope(ch.id, core.ChannelAudience), nil
}

func (t *transport) Events(ctx context.Context, s core.Scope, after int64) (core.Page, error) {
	if err := t.begin(ctx); err != nil {
		return core.Page{}, err
	}
	defer t.s.mu.Unlock()
	seen, err := t.read(s)
	if err != nil {
		return core.Page{}, err
	}
	if after < 0 {
		return core.Page{}, refuse(core.TransportRejected)
	}
	start := 0
	for start < len(seen) && seen[start].id <= after {
		start++
	}
	end := min(start+pageSize, len(seen))
	var next int64
	if end < len(seen) {
		next = seen[end-1].id
	}
	if t.s.faults[OverlappingPages] {
		start = max(start-overlap, 0)
	}
	if t.s.faults[StuckPages] {
		next = max(after, 1)
	}
	return core.Page{Events: t.events(seen[start:end]), NextAfter: next}, nil
}

func (t *transport) Event(ctx context.Context, s core.Scope, id int64) (*core.Event, error) {
	if err := t.begin(ctx); err != nil {
		return nil, err
	}
	defer t.s.mu.Unlock()
	seen, err := t.read(s)
	if err != nil {
		return nil, err
	}
	for _, m := range seen {
		if m.id == id {
			e := t.s.event(m)
			return &e, nil
		}
	}
	return nil, refuse(core.TransportNotFound)
}

func (t *transport) Recent(ctx context.Context, s core.Scope, limit int) ([]core.Event, error) {
	if err := t.begin(ctx); err != nil {
		return nil, err
	}
	defer t.s.mu.Unlock()
	seen, err := t.read(s)
	if err != nil {
		return nil, err
	}
	if limit < 1 || limit > pageSize {
		return nil, refuse(core.TransportRejected)
	}
	return t.events(seen[max(len(seen)-limit, 0):]), nil
}

func (t *transport) Members(ctx context.Context, s core.Scope) ([]core.Principal, error) {
	if err := t.begin(ctx); err != nil {
		return nil, err
	}
	defer t.s.mu.Unlock()
	ch, err := t.find(s)
	if err != nil {
		return nil, err
	}
	if err := t.s.allow(t.me, ch, readCapability, "read"); err != nil {
		return nil, err
	}
	var out []core.Principal
	for _, p := range t.s.principals {
		if ch.members[p.id] != nil {
			out = append(out, t.s.person(ch, p.id))
		}
	}
	return out, nil
}

func (t *transport) Reply(ctx context.Context, to core.Event, r core.Reply) (int64, error) {
	if err := t.begin(ctx); err != nil {
		return 0, err
	}
	defer t.s.mu.Unlock()
	ch, err := t.find(to.Scope)
	if err != nil {
		return 0, err
	}
	if m := at(t.s.messages, to.ID); m == nil || m.channel != ch || !visible(t.me, m) {
		return 0, refuse(core.TransportNotFound)
	} else if m.author != to.Author.ID || m.root != to.ThreadRootID || !m.createdAt.Equal(to.CreatedAt) {
		return 0, refuse(core.TransportRejected)
	}
	id, err := t.s.reply(t.me, ch, to.RootID(), to.Scope.Audience, r.Text)
	if err != nil {
		return 0, err
	}
	if t.s.lostReply != 0 {
		return 0, refuse(t.s.lostReply)
	}
	return id, nil
}

func refuse(k core.TransportErrorKind) error { return &core.TransportError{Kind: k} }

func must(ok bool, why string) {
	if !ok {
		panic("memory: " + why)
	}
}

// at returns the item with an id, or nil.
func at[T any](items []*T, id int64) *T {
	if id < 1 || id > int64(len(items)) {
		return nil
	}
	return items[id-1]
}

func clone(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// now has Conch's precision.
func now() time.Time { return time.Now().UTC().Truncate(time.Millisecond) }

// parts splits a valid audience into its kind and its ids.
func parts(a core.Audience) (kind string, ids []int64) {
	kind, list, _ := strings.Cut(string(a), ":")
	if list == "" {
		return kind, nil
	}
	for s := range strings.SplitSeq(list, ",") {
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			panic(fmt.Sprintf("memory: invalid audience of %d bytes", len(a)))
		}
		ids = append(ids, id)
	}
	return kind, ids
}
