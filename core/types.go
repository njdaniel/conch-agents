// Package core holds the types that every other package shares, and the rules
// that decide what an agent may see and answer. It does no I/O and imports only
// the standard library.
//
// Types that hold names, messages or prompts print only ids and sizes, and leave
// the text out of JSON, so that a stray log line can't expose it. This is a
// safety net, not permission to log them. It doesn't cover:
//   - a text field read directly, or another encoding such as xml or gob
//   - a value inside an unexported field, or converted to a type of your own
//   - Scope and ProviderIdentity, which print in full. Validate a Scope first,
//     so that its address can't hold a password.
package core

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// DefaultCommunity is the community of a server that serves only one.
const DefaultCommunity = "default"

// Scope is where something was said and who could see it. Everything an agent
// reads, remembers or answers belongs to exactly one Scope. Scopes are equal
// only if all four parts are, so == is safe.
//
// The same Scope doesn't always mean the same readers: see NetAudience.
type Scope struct {
	Instance  string // the server, as NormalizeOrigin returns it
	Community string // DefaultCommunity until Conch serves more than one
	ChannelID int64  // never the channel's name, which can change
	Audience  Audience
}

// Validate reports the first malformed part. The zero Scope is invalid.
func (s Scope) Validate() error {
	if o, err := NormalizeOrigin(s.Instance); err != nil || o != s.Instance {
		return InvalidOrigin
	}
	if s.Community == "" {
		return InvalidCommunity
	}
	if s.ChannelID <= 0 {
		return InvalidChannelID
	}
	return s.Audience.Validate()
}

// Key is the canonical text form of a Scope, for use in storage. Different
// scopes always have different keys, whatever characters the names contain. An
// invalid Scope has no key.
func (s Scope) Key() (string, error) {
	if err := s.Validate(); err != nil {
		return "", err
	}
	return url.PathEscape(s.Instance) + "/" + url.PathEscape(s.Community) + "/" +
		strconv.FormatInt(s.ChannelID, 10) + "/" + string(s.Audience), nil
}

// NormalizeOrigin returns the one accepted spelling of a server's address:
// lowercase scheme and host, no default port, and nothing after it. It refuses
// an address with a user, path, query or fragment instead of dropping them.
func NormalizeOrigin(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" ||
		(u.Path != "" && u.Path != "/") || strings.ContainsAny(raw, "?#") {
		return "", InvalidOrigin
	}
	defaultPort := ""
	switch u.Scheme { // url.Parse lowercases it
	case "https":
		defaultPort = "443"
	case "http":
		defaultPort = "80"
	default:
		return "", InvalidOrigin
	}

	host := u.Hostname()
	for _, c := range []byte(host) {
		if c >= 0x80 { // before ToLower, which turns some of these into ASCII
			return "", InvalidOrigin
		}
	}
	host = strings.ToLower(host)
	if strings.HasPrefix(u.Host, "[") {
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is6() || ip.Is4In6() || ip.Zone() != "" {
			return "", InvalidOrigin
		}
		host = "[" + ip.String() + "]"
	} else if !validHostname(host) {
		return "", InvalidOrigin
	}

	port := u.Port()
	if port == "" {
		if strings.HasSuffix(u.Host, ":") {
			return "", InvalidOrigin
		}
		return u.Scheme + "://" + host, nil
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return "", InvalidOrigin
	}
	if port = strconv.FormatUint(n, 10); port == defaultPort {
		return u.Scheme + "://" + host, nil
	}
	return u.Scheme + "://" + host + ":" + port, nil
}

// validHostname accepts lowercase ASCII names and IPv4 addresses. It refuses
// second spellings of the same host: a trailing dot, and IPv4 written in any
// form but four plain decimal numbers, such as 127.1 or 0x7f.0.0.1.
func validHostname(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	last := h[strings.LastIndexByte(h, '.')+1:]
	if strings.HasPrefix(last, "0x") || strings.Trim(last, "0123456789") == "" {
		ip, err := netip.ParseAddr(h)
		return err == nil && ip.Is4()
	}
	for label := range strings.SplitSeq(h, ".") {
		if label == "" {
			return false
		}
		for _, c := range []byte(label) {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
				return false
			}
		}
	}
	return true
}

// Audience is the part of a channel that can see a message, in canonical form.
// Make one with ChannelAudience, NetAudience or WhisperAudience.
type Audience string

// ChannelAudience is everyone in the channel.
const ChannelAudience Audience = "channel"

const (
	netPrefix     = "net:"
	whisperPrefix = "whisper:"
)

// NetAudience is one net: its members and its monitors. It is keyed by the
// net's id and not by who is in it, because that changes. Conch fixes who may
// read a net message when it is posted and doesn't tell us who that was, so
// someone who joined later can't see older messages with this same audience.
func NetAudience(netID int64) (Audience, error) {
	if netID <= 0 {
		return "", InvalidAudience
	}
	return Audience(netPrefix + strconv.FormatInt(netID, 10)), nil
}

// maxWhisper is Conch's own limit.
const maxWhisper = 64

// WhisperAudience is a fixed set of 2 to 64 principals, including the author.
// Order and repeats don't matter.
func WhisperAudience(principalIDs ...int64) (Audience, error) {
	ids := slices.Clone(principalIDs)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) < 2 || len(ids) > maxWhisper || ids[0] <= 0 {
		return "", InvalidAudience
	}
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	return Audience(whisperPrefix + strings.Join(parts, ",")), nil
}

// Validate accepts only the canonical form, so that one audience can't have
// two keys.
func (a Audience) Validate() error {
	if a == ChannelAudience {
		return nil
	}
	var want Audience
	if id, ok := strings.CutPrefix(string(a), netPrefix); ok {
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			return InvalidAudience
		}
		want, _ = NetAudience(n)
	} else if list, ok := strings.CutPrefix(string(a), whisperPrefix); ok {
		var ids []int64
		for s := range strings.SplitSeq(list, ",") {
			n, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				return InvalidAudience
			}
			ids = append(ids, n)
		}
		want, _ = WhisperAudience(ids...)
	}
	if want == "" || want != a {
		return InvalidAudience
	}
	return nil
}

// Kind says whether a principal is a person or an agent. The zero value is
// neither, so a missing kind can't pass as a person.
type Kind uint8

const (
	KindHuman Kind = iota + 1
	KindAgent
)

// ParseKind reads Conch's name for a kind.
func ParseKind(s string) (Kind, error) {
	switch s {
	case "human":
		return KindHuman, nil
	case "agent":
		return KindAgent, nil
	}
	return 0, InvalidPrincipalKind
}

func (k Kind) String() string { return name([]string{"", "human", "agent"}, uint8(k)) }

// Principal is a person or an agent, as Conch describes it.
//
// Guest and HistoryAfter are facts about one channel, and must come from that
// channel's current member list. If that can't be read, or doesn't list the
// principal, leave Kind zero, so that CanSee refuses. A principal with only an
// id and a kind looks like a member without limits.
type Principal struct {
	ID    int64
	Kind  Kind   // zero if Conch doesn't say, for example because they left
	Name  string `json:"-"` // for display only, and untrusted: never decide anything by it
	Guest bool

	// HistoryAfter hides every message up to and including this id. Nil or
	// zero means no limit for a member, but on a guest it means they see
	// NOTHING: Conch leaves the field out when it is zero, and guests must
	// always have one. Use CanSee instead of reading this directly.
	HistoryAfter *int64
}

// CanSee applies Conch's history rule to a message in p's own channel. A
// message counts by its thread's root, so a new reply doesn't reveal an old
// thread. Anything incomplete or impossible is refused.
//
// It doesn't check membership or audience, and p must come from the channel's
// member list, not from Transport.Identity.
func (p Principal) CanSee(e Event) bool {
	if p.ID <= 0 || e.ID <= 0 || e.ThreadRootID < 0 || e.ThreadRootID >= e.ID {
		return false
	}
	if p.Kind != KindHuman && p.Kind != KindAgent {
		return false
	}
	if p.HistoryAfter == nil || *p.HistoryAfter == 0 {
		return !p.Guest
	}
	return *p.HistoryAfter > 0 && e.RootID() > *p.HistoryAfter
}

// Event is one message.
type Event struct {
	ID           int64
	Scope        Scope
	Author       Principal // from Conch's ids and member list, never from message text
	CreatedAt    time.Time
	Text         string    `json:"-"` // untrusted
	ThreadRootID int64     // zero outside a thread
	EditedAt     time.Time // zero if never edited
	Removed      bool      // Conch has replaced the text with a notice
}

// RootID is the id of the thread's first message, or the event's own id if it
// isn't in a thread.
func (e Event) RootID() int64 {
	if e.ThreadRootID != 0 {
		return e.ThreadRootID
	}
	return e.ID
}

// Page is part of a channel's messages, oldest first.
type Page struct {
	Events []Event

	// NextAfter is where the next page starts, or zero if there is none yet. A
	// caller must check that it advances. Never store it as a cursor: a zero
	// would replay the channel. Use the last event's id.
	NextAfter int64
}

// Transport is a connection to Conch as one agent. Its errors are
// *TransportError. If the context ends, check ctx.Err for the reason.
//
// An implementation must never guess an audience. A message whose audience it
// doesn't recognize is skipped or an error, never ChannelAudience.
type Transport interface {
	// Identity is who Conch says the credential belongs to. It says nothing
	// about any channel, so don't use the result with CanSee.
	Identity(ctx context.Context) (Principal, error)
	// Resolve finds a channel by name. The Scope has ChannelAudience.
	Resolve(ctx context.Context, channelName string) (Scope, error)
	// Events returns messages in s.ChannelID with an id above after. It
	// includes whispers and nets that the agent can see: each Event has its
	// own Scope, and callers must check it.
	Events(ctx context.Context, s Scope, after int64) (Page, error)
	// Event returns one message, such as a thread's root.
	Event(ctx context.Context, s Scope, id int64) (*Event, error)
	// Recent returns the newest messages, oldest first, with the same warning
	// about audiences as Events.
	Recent(ctx context.Context, s Scope, limit int) ([]Event, error)
	Members(ctx context.Context, s Scope) ([]Principal, error)
	// Reply answers an event in its own thread and audience, and returns the
	// new message's id. Pass the event as it was read: if its id, author, time,
	// thread and audience don't belong together any more, Reply refuses. There
	// is no way to post without a trigger. After any error the reply may still
	// have been posted, so NEVER retry it.
	Reply(ctx context.Context, to Event, r Reply) (int64, error)
}

// Hosting says where a model runs. The zero value is unknown, which must be
// treated as hosted.
type Hosting uint8

const (
	HostingLocal  Hosting = iota + 1 // on this machine or a private network
	HostingHosted                    // text leaves the operator's control
)

func (h Hosting) String() string { return name([]string{"", "local", "hosted"}, uint8(h)) }

// ProviderIdentity says which model answers and where. It is shown to people,
// so it must hold no credential.
type ProviderIdentity struct {
	Adapter  string
	Endpoint string
	Model    string
	Hosting  Hosting
}

// Provider is one model. It gets text and returns text; it has no tools. Its
// errors are *ProviderError. If the context ends, check ctx.Err for the reason.
// An implementation makes one attempt and never retries.
type Provider interface {
	Identity() ProviderIdentity
	Chat(ctx context.Context, r ChatRequest) (ChatResponse, error)
}

// Role is who a line of a prompt is attributed to. The zero value is invalid.
type Role uint8

const (
	RoleUser Role = iota + 1
	RoleAssistant
)

func (r Role) String() string { return name([]string{"", "user", "assistant"}, uint8(r)) }

type ChatMessage struct {
	Role Role
	Text string `json:"-"`
}

type ChatRequest struct {
	System          string        `json:"-"`
	Messages        []ChatMessage `json:"-"`
	MaxOutputTokens int
	Temperature     float64
}

// StopReason is why the model stopped. The zero value is unknown.
type StopReason uint8

const (
	StopEnd    StopReason = iota + 1 // it finished
	StopLength                       // it reached MaxOutputTokens
)

func (r StopReason) String() string { return name([]string{"", "end", "length"}, uint8(r)) }

type ChatResponse struct {
	Text  string `json:"-"` // untrusted
	Stop  StopReason
	Usage *Usage // nil if the provider didn't say: charge the maximum
}

// Usage is what the provider says one call consumed. An implementation returns
// no Usage at all if either number is negative, so that it can't refund a budget.
type Usage struct {
	InputTokens  int
	OutputTokens int
}

// Outcome is how a claimed event ended. The zero value is invalid.
type Outcome uint8

const (
	OutcomeReplied Outcome = iota + 1
	OutcomeDropped         // deliberately not answered
	OutcomeFailed          // something went wrong, and it won't be tried again
)

var outcomes = [...]string{OutcomeReplied: "replied", OutcomeDropped: "dropped", OutcomeFailed: "failed"}

func (o Outcome) String() string { return name(outcomes[:], uint8(o)) }

// ParseOutcome reads what String wrote.
func ParseOutcome(s string) (Outcome, error) {
	if i := slices.Index(outcomes[:], s); i > 0 {
		return Outcome(i), nil
	}
	return 0, InvalidOutcome
}

// State remembers what has been read and answered. It holds ids and outcomes,
// never text. Its errors are StateError. Whoever implements it must stop a
// second process from using the same storage.
//
// Reading covers every audience in a channel, so cursor methods take the
// channel's Scope with ChannelAudience. Claim, Finish and RepliedInThread take
// the event's own Scope.
type State interface {
	Cursor(s Scope) (id int64, ok bool, err error)
	// SetCursor moves the cursor forward. A lower id changes nothing.
	SetCursor(s Scope, id int64) error
	// ResetCursor moves the cursor back, and forgets claims past the new
	// position in every audience of the channel, because Conch may use those
	// message ids again. Use it only when the channel's own history has gone
	// backwards. Otherwise old events would be answered twice.
	ResetCursor(s Scope, id int64) error
	// Claim durably records that an event is about to be handled. fresh is
	// true for exactly one caller, until ResetCursor forgets the claim. After
	// an error, don't act: the claim may or may not have been stored.
	// threadRootID is zero outside a thread.
	Claim(s Scope, id, threadRootID int64) (fresh bool, err error)
	// Finish records how a claimed event ended. replyID is zero without a reply.
	Finish(s Scope, id int64, o Outcome, replyID int64) error
	RepliedInThread(s Scope, threadRootID int64) (bool, error)
}

// Invocation is one event an agent should answer, with what was said before it.
type Invocation struct {
	Trigger Event
	// Context is oldest first, has the trigger's Scope, and holds only what
	// the trigger's author could see. It doesn't repeat the trigger. For a net
	// it is empty, because nobody can tell what the author could see.
	Context []Event
}

// Reply is an agent's answer.
type Reply struct {
	Text string `json:"-"`
}

// Result is what an agent decided. The zero value means no answer.
type Result struct {
	Reply *Reply
}

// Agent is the application's own logic.
type Agent interface {
	// Handle answers an event. An error's text may hold anything, so the
	// library must never log or post it.
	Handle(ctx context.Context, in Invocation) (Result, error)
}

// The methods below keep text out of fmt and slog output, for every verb.

func (p Principal) Format(f fmt.State, _ rune) { printTo(f, "principal %d (%s)", p.ID, p.Kind) }
func (p Principal) LogValue() slog.Value       { return logValue(p) }

func (e Event) Format(f fmt.State, _ rune) {
	printTo(f, "event %d (channel %d, author %d, %d bytes)", e.ID, e.Scope.ChannelID, e.Author.ID, len(e.Text))
}
func (e Event) LogValue() slog.Value { return logValue(e) }

func (p Page) Format(f fmt.State, _ rune) {
	printTo(f, "page of %d events (next after %d)", len(p.Events), p.NextAfter)
}
func (p Page) LogValue() slog.Value { return logValue(p) }

func (i Invocation) Format(f fmt.State, _ rune) {
	printTo(f, "invocation by %v with %d events of context", i.Trigger, len(i.Context))
}
func (i Invocation) LogValue() slog.Value { return logValue(i) }

func (m ChatMessage) Format(f fmt.State, _ rune) {
	printTo(f, "%s message (%d bytes)", m.Role, len(m.Text))
}
func (m ChatMessage) LogValue() slog.Value { return logValue(m) }

func (r ChatRequest) Format(f fmt.State, _ rune) {
	printTo(f, "chat request (%d system bytes, %d messages, at most %d tokens)",
		len(r.System), len(r.Messages), r.MaxOutputTokens)
}
func (r ChatRequest) LogValue() slog.Value { return logValue(r) }

func (r ChatResponse) Format(f fmt.State, _ rune) {
	printTo(f, "chat response (%d bytes, stop %s)", len(r.Text), r.Stop)
}
func (r ChatResponse) LogValue() slog.Value { return logValue(r) }

func (r Reply) Format(f fmt.State, _ rune) { printTo(f, "reply (%d bytes)", len(r.Text)) }
func (r Reply) LogValue() slog.Value       { return logValue(r) }

func (r Result) Format(f fmt.State, _ rune) {
	if r.Reply == nil {
		printTo(f, "no reply")
		return
	}
	r.Reply.Format(f, 'v')
}
func (r Result) LogValue() slog.Value { return logValue(r) }

func printTo(w io.Writer, format string, args ...any) { _, _ = fmt.Fprintf(w, format, args...) }

func logValue(v fmt.Formatter) slog.Value { return slog.StringValue(fmt.Sprint(v)) }
