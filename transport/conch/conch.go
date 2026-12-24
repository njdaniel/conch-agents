// Package conch connects an agent to a real Conch server, by polling its REST
// API as an ordinary agent. It calls only the routes in docs/COMPATIBILITY.md.
//
// Conch finds a channel by its name in the address, and a name can come to mean
// another channel. So every message is checked against the channel's id, and
// each call also asks Conch which channel the name means now. A renamed channel
// is not followed: resolve the new name.
//
// Host names are looked up with Go's own resolver, because lookups in the C
// library can't be cancelled. It doesn't use mDNS, so a name ending in .local
// may fail with core.TransportUnknownHost. Use an address or a DNS name then.
package conch

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/internal/boundedhttp"
	"github.com/njdaniel/conch-agents/secret"
)

// ConfigError is why the settings were refused. It never repeats them.
type ConfigError uint8

const (
	InvalidServer    ConfigError = iota + 1
	HTTPSRequired                // plain http to an address that isn't local
	ForbiddenAddress             // link-local, cloud metadata or unspecified
	MissingToken
	InvalidTimeout
)

var configErrors = [...]string{
	InvalidServer:    "invalid_server",
	HTTPSRequired:    "https_required",
	ForbiddenAddress: "forbidden_address",
	MissingToken:     "missing_token",
	InvalidTimeout:   "invalid_timeout",
}

func (e ConfigError) Error() string {
	if int(e) < len(configErrors) && configErrors[e] != "" {
		return "conch config: " + configErrors[e]
	}
	return "conch config: invalid"
}

type Config struct {
	// Server is Conch's address, such as "https://conch.example". It may have a
	// path. With plain http, the client connects only to loopback and private
	// addresses, because the token is sent unencrypted.
	Server  string
	Token   secret.Secret // the agent's own, never a person's
	Timeout time.Duration // for each request. One call can make several
}

const (
	pageSize = 100 // the most Conch returns at once

	// maxResponse has room for any one message. Conch accepts 1 MiB, and JSON
	// can write one byte as six.
	maxResponse = 8 << 20
	maxRequest  = 1 << 20 // Conch refuses more
)

// Client is a core.Transport. It is safe for concurrent use.
type Client struct {
	instance, community string
	base                string // the server's address, without a trailing slash
	token               secret.Secret
	http                *boundedhttp.Client

	growAfter time.Duration

	mu    sync.Mutex
	names map[int64]string // what each channel was resolved by
	sizes map[pages]size   // only of those that were too slow
}

var _ core.Transport = (*Client)(nil)

// pages are the calls that share a size. Those for the newest messages have their
// own, because polls for new ones are mostly empty and say nothing about them.
type pages struct {
	channelID int64
	newest    bool
}

// size is how many messages of a channel to ask for at once.
type size struct {
	most   int
	worked time.Time // when a page of this size first arrived, or zero
}

// pageSize returns how many messages to ask for. A while after a page of the
// current size worked, it tries more again, one step at a time. Time alone is no
// reason to: the caller may just have waited after a failure.
func (c *Client) pageSize(p pages) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, slow := c.sizes[p]
	if !slow {
		return pageSize
	}
	if !s.worked.IsZero() && time.Since(s.worked) >= c.growAfter {
		s = size{most: s.most * 10}
		c.sizes[p] = s
		if s.most >= pageSize {
			delete(c.sizes, p)
		}
	}
	return s.most
}

// learn takes note of how a call for n messages ended. It makes later pages
// smaller if this one took too long, by our own limit or the caller's.
func (c *Client) learn(ctx context.Context, p pages, n int, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, slow := c.sizes[p]
	switch {
	case err == nil && slow && n == s.most && s.worked.IsZero():
		s.worked = time.Now()
		c.sizes[p] = s
	case n > 1 && errors.Is(err, core.TransportTimeout) && ctx.Err() != context.Canceled:
		if smaller := max(n/10, 1); !slow || smaller < s.most { // another call may have got further
			c.sizes[p] = size{most: smaller}
		}
	}
}

// New makes no request.
func New(c Config) (*Client, error) {
	u, err := url.Parse(c.Server)
	if err != nil || u.Opaque != "" || u.User != nil || strings.ContainsAny(c.Server, "?#") {
		return nil, InvalidServer
	}
	origin, err := core.NormalizeOrigin(u.Scheme + "://" + u.Host)
	if err != nil {
		return nil, InvalidServer
	}
	path := strings.TrimSuffix(u.EscapedPath(), "/")
	if path != "" && !validPath(path) {
		return nil, InvalidServer
	}
	plain := u.Scheme == "http"
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil {
		if boundedhttp.IsForbidden(ip) {
			return nil, ForbiddenAddress
		}
		if plain && !boundedhttp.IsLocal(ip) {
			return nil, HTTPSRequired
		}
	}
	if c.Token.Reveal() == "" {
		return nil, MissingToken
	}
	h, err := boundedhttp.New(boundedhttp.Options{Timeout: c.Timeout, MaxResponse: maxResponse, LocalOnly: plain})
	if err != nil {
		return nil, InvalidTimeout
	}
	// Two communities on one server can use the same ids, and only the path
	// tells them apart.
	community := core.DefaultCommunity
	if path != "" {
		community = path
	}
	return &Client{instance: origin, community: community, base: origin + path, token: c.Token, http: h,
		growAfter: time.Minute, names: map[int64]string{}, sizes: map[pages]size{}}, nil
}

const pathChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~"

// validPath accepts only paths that every server reads in the same way.
func validPath(path string) bool {
	for segment := range strings.SplitSeq(path[1:], "/") {
		if segment == "" || segment == "." || segment == ".." || strings.Trim(segment, pathChars) != "" {
			return false
		}
	}
	return true
}

func (c *Client) Identity(ctx context.Context) (core.Principal, error) {
	var w wireWhoAmI
	res, err := c.get(ctx, "/v1/whoami", nil)
	if err != nil {
		return core.Principal{}, transportError(err)
	}
	if err := decode(res, &w); err != nil {
		return core.Principal{}, err
	}
	return w.principal()
}

func (c *Client) Resolve(ctx context.Context, channelName string) (core.Scope, error) {
	id, err := c.lookUp(ctx, channelName)
	if err != nil {
		return core.Scope{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.names[id] = channelName
	return core.Scope{Instance: c.instance, Community: c.community, ChannelID: id, Audience: core.ChannelAudience}, nil
}

// noChannel is Conch's own statement that the agent has no channel with this
// name. Compare it with ==, because other errors can have the same kind.
var noChannel error = &core.TransportError{Kind: core.TransportNotFound}

// lookUp returns the id of the channel that has a name now, or noChannel. The
// list holds only the agent's own channels.
func (c *Client) lookUp(ctx context.Context, name string) (int64, error) {
	body, err := c.get(ctx, "/v1/channels", nil)
	if err != nil {
		return 0, transportError(err)
	}
	return findChannel(body, name)
}

// Events reports a message that this library can't read, because of an audience
// it doesn't know, as an event with only an id.
func (c *Client) Events(ctx context.Context, s core.Scope, after int64) (core.Page, error) {
	if after < 0 {
		return core.Page{}, fail(core.TransportRejected)
	}
	var page core.Page
	polls := pages{channelID: s.ChannelID}
	n := c.pageSize(polls)
	err := c.inChannel(ctx, s, func(name string) error {
		w, err := c.messages(ctx, name, n, url.Values{"after": {format(after)}})
		if err != nil {
			return err
		}
		page.Events, err = c.events(ctx, s, name, w)
		if err != nil {
			return err
		}
		last := after
		for _, e := range page.Events {
			if e.ID <= last {
				return fail(core.TransportBadResponse)
			}
			last = e.ID
		}
		// A page that points anywhere but past its own last message could
		// skip messages, or repeat for ever.
		if w.next != 0 && (len(page.Events) == 0 || w.next != last) {
			return fail(core.TransportBadResponse)
		}
		page.NextAfter = w.next
		return nil
	})
	c.learn(ctx, polls, n, err)
	if err != nil {
		return core.Page{}, err
	}
	return page, nil
}

func (c *Client) Event(ctx context.Context, s core.Scope, id int64) (*core.Event, error) {
	var e core.Event
	err := c.inChannel(ctx, s, func(name string) (err error) {
		e, err = c.event(ctx, s, name, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// event reads one message. Conch has no route for that, so it asks for the
// first one after the id before it.
func (c *Client) event(ctx context.Context, s core.Scope, name string, id int64) (core.Event, error) {
	if id <= 0 {
		return core.Event{}, fail(core.TransportNotFound)
	}
	w, err := c.messages(ctx, name, 1, url.Values{"after": {format(id - 1)}})
	if err != nil {
		return core.Event{}, err
	}
	if len(w.list) == 0 && w.next != 0 { // it says that there are more
		return core.Event{}, fail(core.TransportBadResponse)
	}
	es, err := c.events(ctx, s, name, w)
	if err != nil {
		return core.Event{}, err
	}
	if len(es) == 0 || es[0].ID > id {
		return core.Event{}, fail(core.TransportNotFound)
	}
	if es[0].ID < id {
		return core.Event{}, fail(core.TransportBadResponse)
	}
	return es[0], nil
}

// Recent returns fewer messages than asked for if they are too large to get at
// once. There is never a gap between them.
func (c *Client) Recent(ctx context.Context, s core.Scope, limit int) ([]core.Event, error) {
	if limit < 1 || limit > pageSize {
		return nil, fail(core.TransportRejected)
	}
	var es []core.Event
	// A call for one message has no use for a size, and must not change it.
	newest, one := pages{s.ChannelID, true}, limit == 1
	if !one {
		limit = min(limit, c.pageSize(newest))
	}
	err := c.inChannel(ctx, s, func(name string) error {
		w, err := c.messages(ctx, name, limit, url.Values{"order": {"desc"}})
		if err != nil {
			return err
		}
		if es, err = c.events(ctx, s, name, w); err != nil {
			return err
		}
		slices.Reverse(es)
		for i := 1; i < len(es); i++ {
			if es[i].ID <= es[i-1].ID {
				return fail(core.TransportBadResponse)
			}
		}
		return nil
	})
	if !one {
		c.learn(ctx, newest, limit, err)
	}
	if err != nil {
		return nil, err
	}
	return es, nil
}

func (c *Client) Members(ctx context.Context, s core.Scope) ([]core.Principal, error) {
	var ps []core.Principal
	err := c.inChannel(ctx, s, func(name string) (err error) {
		ps, err = c.members(ctx, name)
		return err
	})
	if err != nil {
		return nil, err
	}
	return ps, nil
}

// Reply reads the message, its thread and, for a whisper, the members first.
// Conch gives a reply the audience of the thread's first message, limited to
// who is in the channel at that moment. If that isn't the audience of the
// message being answered, or that id is another message now, Reply refuses with
// core.TransportRejected.
//
// Two gaps remain. Membership can change between that check and the post; if
// Conch's answer shows that it did, Reply fails although it has posted. And
// for a net Conch doesn't say who can read a message, so an answer can reach
// someone who saw the thread's start, left the net and came back, but never saw
// the message being answered.
func (c *Client) Reply(ctx context.Context, to core.Event, r core.Reply) (int64, error) {
	if to.Scope.Validate() != nil || strings.TrimSpace(r.Text) == "" {
		return 0, fail(core.TransportRejected)
	}
	var name string
	var root int64
	err := c.inChannel(ctx, to.Scope, func(n string) (err error) {
		name = n
		root, err = c.replyRoot(ctx, to, n)
		return err
	})
	if err != nil {
		return 0, err
	}
	body, err := json.Marshal(wirePost{Body: r.Text, ThreadRootID: root})
	if err != nil || len(body) > maxRequest {
		return 0, fail(core.TransportRejected)
	}
	// If the name has come to mean another channel since the check, Conch
	// refuses, because the thread isn't in that channel.
	res, err := c.do(ctx, http.MethodPost, messagesPath(name), body)
	if err != nil {
		return 0, transportError(err)
	}
	var w wirePosted
	if decode(res.Body, &w) != nil || w.Message == nil {
		return 0, fail(core.TransportBadResponse)
	}
	e, err := w.Message.event(to.Scope)
	if err != nil || e.ThreadRootID != root || e.Scope != to.Scope {
		return 0, fail(core.TransportBadResponse) // perhaps posted all the same
	}
	return e.ID, nil
}

// replyRoot returns the thread that an answer to a message belongs in, if Conch
// would show the answer to exactly the message's own audience.
func (c *Client) replyRoot(ctx context.Context, to core.Event, name string) (int64, error) {
	trigger, err := c.event(ctx, to.Scope, name, to.ID)
	if err != nil {
		return 0, err
	}
	// Another audience, perhaps an unknown one, or another message: a server
	// that was restored from a backup uses ids again.
	if trigger.Scope != to.Scope || trigger.Author.ID != to.Author.ID ||
		trigger.ThreadRootID != to.ThreadRootID || !trigger.CreatedAt.Equal(to.CreatedAt) {
		return 0, fail(core.TransportRejected)
	}
	root := trigger
	if trigger.ThreadRootID != 0 {
		if root, err = c.event(ctx, to.Scope, name, trigger.ThreadRootID); err != nil {
			return 0, err
		}
	}
	if trigger.Removed || root.Removed {
		return 0, fail(core.TransportNotFound)
	}
	reaches := root.Scope.Audience
	if ids := whisperIDs(reaches); ids != nil {
		members, err := c.members(ctx, name)
		if err != nil {
			return 0, err
		}
		ids = slices.DeleteFunc(ids, func(id int64) bool {
			return !slices.ContainsFunc(members, func(p core.Principal) bool { return p.ID == id })
		})
		reaches, _ = core.WhisperAudience(ids...) // empty if nobody else is left
	}
	if reaches != to.Scope.Audience {
		return 0, fail(core.TransportRejected)
	}
	return root.ID, nil
}

// whisperIDs returns nil for any other audience.
func whisperIDs(a core.Audience) []int64 {
	list, ok := strings.CutPrefix(string(a), "whisper:")
	if !ok {
		return nil
	}
	var ids []int64
	for s := range strings.SplitSeq(list, ",") {
		id, _ := strconv.ParseInt(s, 10, 64) // canonical, because we made it
		ids = append(ids, id)
	}
	return ids
}

// inChannel calls f with the name that the scope's channel was resolved by, and
// then checks that the name still means that channel. Afterwards is better than
// before: it also covers answers that don't say which channel they are about.
func (c *Client) inChannel(ctx context.Context, s core.Scope, f func(name string) error) error {
	if s.Validate() != nil {
		return fail(core.TransportRejected)
	}
	c.mu.Lock()
	name, ok := c.names[s.ChannelID]
	c.mu.Unlock()
	if !ok || s.Instance != c.instance || s.Community != c.community {
		return fail(core.TransportNotFound)
	}
	err := f(name)
	// A refusal may come from the other channel, so it needs the check too.
	if err != nil && !errors.Is(err, core.TransportNotFound) && !errors.Is(err, core.TransportForbidden) &&
		!errors.Is(err, core.TransportRejected) {
		return err
	}
	id, lookUpErr := c.lookUp(ctx, name)
	gone := lookUpErr == noChannel
	switch {
	case lookUpErr != nil && !gone:
		return lookUpErr
	case gone && err == noChannel:
		return err
	case gone:
		// The channel was there a moment ago. "Not found" could be taken for
		// a message that is gone, so let the next call find out.
		return fail(core.TransportBadResponse)
	case id != s.ChannelID:
		return fail(core.TransportScopeChanged)
	case err == noChannel:
		return fail(core.TransportBadResponse)
	}
	return err
}

func messagesPath(name string) string { return "/v2/channels/" + url.PathEscape(name) + "/messages" }

// messages reads one page. If it is too large to accept, it asks for fewer. If
// it takes too long, later calls do: see learn. So huge messages can't block a
// channel, unless a single one takes longer than the timeout.
func (c *Client) messages(ctx context.Context, name string, limit int, query url.Values) (wireMessages, error) {
	for {
		query.Set("limit", strconv.Itoa(limit))
		body, err := c.get(ctx, messagesPath(name), query)
		if err == error(boundedhttp.TooLarge) && limit > 1 {
			limit = max(limit/10, 1)
			continue
		}
		if err != nil {
			return wireMessages{}, transportError(err)
		}
		return readMessages(body, limit)
	}
}

// events converts messages, and reads the member list for what Conch says about
// their authors.
func (c *Client) events(ctx context.Context, s core.Scope, name string, w wireMessages) ([]core.Event, error) {
	es := make([]core.Event, 0, len(w.list))
	for _, m := range w.list {
		e, err := m.event(s)
		if err != nil {
			return nil, err
		}
		es = append(es, e)
	}
	if len(es) == 0 {
		return es, nil
	}
	members, err := c.members(ctx, name)
	if err == noChannel { // it was there for the messages, and they were found
		err = fail(core.TransportBadResponse)
	}
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]core.Principal, len(members))
	for _, p := range members {
		byID[p.ID] = p
	}
	for i := range es {
		if p, ok := byID[es[i].Author.ID]; ok {
			es[i].Author = p
		}
	}
	return es, nil
}

func (c *Client) members(ctx context.Context, name string) ([]core.Principal, error) {
	body, err := c.get(ctx, "/v1/channels/"+url.PathEscape(name)+"/members", nil)
	if err != nil {
		return nil, transportError(err)
	}
	return readMembers(body)
}

// get returns the body. Its error can also be boundedhttp.TooLarge.
func (c *Client) get(ctx context.Context, path string, query url.Values) ([]byte, error) {
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	res, err := c.do(ctx, http.MethodGet, path, nil)
	return res.Body, err
}

// do makes one attempt, and never another.
func (c *Client) do(ctx context.Context, method, path string, body []byte) (boundedhttp.Response, error) {
	h := http.Header{
		"Authorization": {"Bearer " + c.token.Reveal()},
		"Accept":        {"application/json"},
	}
	if body != nil {
		h.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(withoutValues{ctx}, method, c.base+path, h, body)
	if err != nil {
		if err == error(boundedhttp.TooLarge) {
			return boundedhttp.Response{}, err
		}
		return boundedhttp.Response{}, transportError(err)
	}
	if res.Status >= 400 {
		return boundedhttp.Response{}, refusal(res)
	}
	return res, nil
}

// withoutValues keeps a context's cancellation and deadline but hides its
// values. An httptrace hook among them would be shown the token.
type withoutValues struct{ context.Context }

func (withoutValues) Value(any) any { return nil }

func fail(k core.TransportErrorKind) error { return &core.TransportError{Kind: k} }

func transportError(err error) error {
	if e, ok := errors.AsType[*core.TransportError](err); ok {
		return e
	}
	switch e, _ := errors.AsType[boundedhttp.Error](err); e {
	case boundedhttp.Timeout, boundedhttp.Canceled:
		return fail(core.TransportTimeout)
	case boundedhttp.InvalidRequest:
		return fail(core.TransportRejected)
	case boundedhttp.Redirected, boundedhttp.TooLarge, boundedhttp.BadResponse:
		return fail(core.TransportBadResponse)
	case boundedhttp.UnknownHost:
		return fail(core.TransportUnknownHost)
	case boundedhttp.Blocked:
		return fail(core.TransportBlocked)
	}
	return fail(core.TransportUnavailable)
}

// refusal reads why Conch refused. The code is compared and never kept.
func refusal(res boundedhttp.Response) error {
	var w wireError
	_ = decode(res.Body, &w)
	switch s := res.Status; {
	case s == http.StatusUnauthorized:
		return fail(core.TransportUnauthorized)
	case s == http.StatusTooManyRequests:
		return &core.TransportError{Kind: core.TransportRateLimited, RetryAfter: res.RetryAfter}
	case s >= 500: // a proxy may say how long too
		return &core.TransportError{Kind: core.TransportUnavailable, RetryAfter: res.RetryAfter}
	case strings.HasPrefix(w.Code, "bot_"):
		return fail(core.TransportBotProfile)
	case w.Code == "channel_not_found":
		return noChannel
	case w.Code == "thread_not_found" || w.Code == "net_not_found":
		return fail(core.TransportNotFound)
	case s == http.StatusNotFound, s == http.StatusForbidden && w.Code == "":
		// Not Conch's answer, but that of a proxy, or of a wrong address. One
		// kind would say that a message is gone, the other ends the channel.
		return fail(core.TransportBadResponse)
	case s == http.StatusForbidden:
		return fail(core.TransportForbidden)
	}
	return fail(core.TransportRejected)
}

func format(n int64) string { return strconv.FormatInt(n, 10) }
