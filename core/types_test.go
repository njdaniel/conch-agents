package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

func scope() Scope {
	return Scope{"https://conch.example", DefaultCommunity, 7, ChannelAudience}
}

func key(t *testing.T, s Scope) string {
	t.Helper()
	k, err := s.Key()
	if err != nil {
		t.Fatalf("%+v: %v", s, err)
	}
	return k
}

func TestScopeKey(t *testing.T) {
	// Stored keys depend on this exact form.
	if got, want := key(t, scope()), "https:%2F%2Fconch.example/default/7/channel"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	// Each differs from the others in one part, or tries to imitate another
	// scope with separators inside a name.
	scopes := []Scope{scope()}
	for _, change := range []func(*Scope){
		func(s *Scope) { s.Instance = "https://other.example" },
		func(s *Scope) { s.Instance = "http://conch.example" },
		func(s *Scope) { s.Instance = "https://conch.example:8443" },
		func(s *Scope) { s.ChannelID = 8 },
		func(s *Scope) { s.Audience = "net:3" },
		func(s *Scope) { s.Audience = "net:4" },
		func(s *Scope) { s.Audience = "whisper:3,4" },
		func(s *Scope) { s.Audience = "whisper:3,4,7" },
		func(s *Scope) { s.Community = "other" },
		func(s *Scope) { s.Community = "Default" },
		func(s *Scope) { s.Community = "default/7" },
		func(s *Scope) { s.Community = "default/7/channel" },
		func(s *Scope) { s.Community = "default%2F7" },
		func(s *Scope) { s.Community = "default 7" },
		func(s *Scope) { s.Community = "default+7" },
		func(s *Scope) { s.Community = "default\x007" },
		func(s *Scope) { s.Community = "default\xff" },
		func(s *Scope) { s.Community = "default\ufffd" },
		func(s *Scope) { s.Community = ".." },
	} {
		s := scope()
		change(&s)
		scopes = append(scopes, s)
	}
	seen := map[string]Scope{}
	for i, s := range scopes {
		k := key(t, s)
		if other, dup := seen[k]; dup {
			t.Errorf("%+v and %+v share the key %q", s, other, k)
		}
		seen[k] = s
		if strings.Count(k, "/") != 3 {
			t.Errorf("%q doesn't have four parts", k)
		}
		for _, other := range scopes[:i] {
			if s == other {
				t.Errorf("%+v equals another scope", s)
			}
		}
	}
	if s := scope(); s != scope() || key(t, s) != key(t, scope()) {
		t.Error("identical scopes must be equal")
	}
}

func TestInvalidScopeHasNoKey(t *testing.T) {
	tests := []struct {
		want   InputError
		change func(*Scope)
	}{
		{InvalidOrigin, func(s *Scope) { *s = Scope{} }},
		{InvalidOrigin, func(s *Scope) { s.Instance = "https://Conch.example" }},
		{InvalidOrigin, func(s *Scope) { s.Instance += "/" }},
		{InvalidCommunity, func(s *Scope) { s.Community = "" }},
		{InvalidChannelID, func(s *Scope) { s.ChannelID = 0 }},
		{InvalidChannelID, func(s *Scope) { s.ChannelID = -7 }},
		{InvalidAudience, func(s *Scope) { s.Audience = "" }},
	}
	for _, tt := range tests {
		s := scope()
		tt.change(&s)
		if k, err := s.Key(); k != "" || !errors.Is(err, tt.want) {
			t.Errorf("%+v: got %q, %v; want %v", s, k, err, tt.want)
		}
	}
}

func TestAudience(t *testing.T) {
	a, err := WhisperAudience(7, 3, 4, 3)
	if err != nil || a != "whisper:3,4,7" {
		t.Errorf("got %q, %v", a, err)
	}
	if n, err := NetAudience(3); err != nil || n != "net:3" {
		t.Errorf("got %q, %v", n, err)
	}
	for _, ids := range [][]int64{nil, {3}, {3, 3}, {0, 3}, {-1, 3}} {
		if a, err := WhisperAudience(ids...); a != "" || !errors.Is(err, InvalidAudience) {
			t.Errorf("whisper %v: got %q, %v", ids, a, err)
		}
	}
	many := make([]int64, maxWhisper+1)
	for i := range many {
		many[i] = int64(i + 1)
	}
	if a, err := WhisperAudience(many[:maxWhisper]...); err != nil || a.Validate() != nil {
		t.Errorf("the largest whisper: %v", err)
	}
	if a, err := WhisperAudience(many...); a != "" || !errors.Is(err, InvalidAudience) {
		t.Errorf("too large a whisper: got %q, %v", a, err)
	}
	if a, err := NetAudience(0); a != "" || !errors.Is(err, InvalidAudience) {
		t.Errorf("net 0: got %q, %v", a, err)
	}
	for _, a := range []Audience{"channel", "net:3", "whisper:3,4"} {
		if err := a.Validate(); err != nil {
			t.Errorf("%q: %v", a, err)
		}
	}
	for _, a := range []Audience{
		"", "Channel", "channel ", "net", "net:", "net:0", "net:-1", "net:03", "net:+3", "net:3,4",
		"net:9223372036854775808", "whisper:", "whisper:3", "whisper:4,3", "whisper:3,3",
		"whisper:3,04", "whisper:3, 4", "whisper:3,4,", "whisper:0,3", "other:3",
	} {
		if err := a.Validate(); !errors.Is(err, InvalidAudience) {
			t.Errorf("%q: got %v", a, err)
		}
	}
}

func TestNormalizeOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		"https://conch.example":       "https://conch.example",
		"HTTPS://Conch.Example/":      "https://conch.example",
		"https://conch.example:443":   "https://conch.example",
		"https://conch.example:0443":  "https://conch.example",
		"http://conch.example:443":    "http://conch.example:443",
		"http://127.0.0.1:80":         "http://127.0.0.1",
		"http://localhost:8080":       "http://localhost:8080",
		"http://[0:0:0:0:0:0:0:1]:81": "http://[::1]:81",
		"http://my_host":              "http://my_host",
		"http://10.example":           "http://10.example",
		"http://1.2.3.4.example":      "http://1.2.3.4.example",
	} {
		got, err := NormalizeOrigin(raw)
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", raw, got, err, want)
		}
		if again, err := NormalizeOrigin(got); err != nil || again != got {
			t.Errorf("%q isn't stable: %q, %v", got, again, err)
		}
	}
	for _, raw := range []string{
		"", "conch.example", "//conch.example", "ftp://conch.example", "https:conch.example",
		"https://", "https://:443", "https://conch.example:", "https://conch.example:0",
		"https://conch.example:65536", "https://conch.example:x", "https://conch.example.",
		"https://a..b", "https://user@conch.example", "https://user:hunter2@conch.example",
		"https://conch.example/c/one", "https://conch.example?", "https://conch.example?a=b",
		"https://conch.example#", "https://conch.example#a", "https://cönch.example",
		"https://conch%2eexample", "https://con ch.example", "https://[::1%25eth0]", "https://[127.0.0.1]",
		"http://[::ffff:127.0.0.1]", "http://127.1", "http://2130706433", "http://0177.0.0.1",
		"http://0x7f.0.0.1", "http://127.0.0.0x1", "http://127.0.0.01", "http://256.1.1.1",
		"http://\u212Aelvin", "http://a.123",
		"https://conch.example\n", "https://" + strings.Repeat("a", 254),
	} {
		got, err := NormalizeOrigin(raw)
		if got != "" || !errors.Is(err, InvalidOrigin) {
			t.Errorf("%q: got %q, %v", raw, got, err)
		}
	}
}

func FuzzNormalizeOrigin(f *testing.F) {
	f.Add("https://conch.example:443/")
	f.Add("http://[::ffff:1.2.3.4]:80")
	f.Fuzz(func(t *testing.T, raw string) {
		got, err := NormalizeOrigin(raw)
		if err != nil {
			return
		}
		if again, err := NormalizeOrigin(got); err != nil || again != got {
			t.Fatalf("%q -> %q -> %q, %v", raw, got, again, err)
		}
	})
}

func TestKind(t *testing.T) {
	var zero Kind
	if zero == KindHuman || zero == KindAgent || zero.String() != "invalid" {
		t.Error("the zero Kind must be invalid")
	}
	for s, want := range map[string]Kind{"human": KindHuman, "agent": KindAgent} {
		if got, err := ParseKind(s); err != nil || got != want || got.String() != s {
			t.Errorf("%q: got %v, %v", s, got, err)
		}
	}
	for _, s := range []string{"", "Human", "bot", "invalid"} {
		if got, err := ParseKind(s); got != 0 || !errors.Is(err, InvalidPrincipalKind) {
			t.Errorf("%q: got %v, %v", s, got, err)
		}
	}
}

func TestZeroValuesClaimNothing(t *testing.T) {
	var (
		h Hosting
		r Role
		s StopReason
		o Outcome
	)
	for _, v := range []fmt.Stringer{h, r, s, o} {
		if v.String() != "invalid" {
			t.Errorf("zero %T is %q", v, v)
		}
	}
	if h == HostingLocal {
		t.Error("an unknown model location must not look local")
	}
}

func TestOutcome(t *testing.T) {
	for _, o := range []Outcome{OutcomeReplied, OutcomeDropped, OutcomeFailed} {
		if got, err := ParseOutcome(o.String()); err != nil || got != o {
			t.Errorf("%v: got %v, %v", o, got, err)
		}
	}
	for _, s := range []string{"", "invalid", "Replied"} {
		if got, err := ParseOutcome(s); got != 0 || !errors.Is(err, InvalidOutcome) {
			t.Errorf("%q: got %v, %v", s, got, err)
		}
	}
}

func TestCanSee(t *testing.T) {
	bound := func(n int64) *int64 { return &n }
	member := Principal{ID: 1, Kind: KindHuman}
	guest := Principal{ID: 1, Kind: KindHuman, Guest: true}
	with := func(p Principal, after *int64) Principal { p.HistoryAfter = after; return p }

	tests := []struct {
		name string
		p    Principal
		e    Event
		want bool
	}{
		{"member without a bound", member, Event{ID: 1}, true},
		{"guest without a bound sees nothing", guest, Event{ID: 1 << 40}, false},
		{"guest with a zero bound sees nothing", with(guest, bound(0)), Event{ID: 1 << 40}, false},
		{"member with a zero bound", with(member, bound(0)), Event{ID: 1}, true},
		{"guest, at the bound", with(guest, bound(10)), Event{ID: 10}, false},
		{"guest, after the bound", with(guest, bound(10)), Event{ID: 11}, true},
		{"guest, new reply in an old thread", with(guest, bound(10)), Event{ID: 12, ThreadRootID: 9}, false},
		{"guest, reply in a new thread", with(guest, bound(10)), Event{ID: 12, ThreadRootID: 11}, true},
		{"converted guest keeps the bound", with(member, bound(10)), Event{ID: 10}, false},
		{"agent with a bound", with(Principal{ID: 1, Kind: KindAgent}, bound(10)), Event{ID: 10}, false},
		{"old event claiming a new root", with(guest, bound(10)), Event{ID: 5, ThreadRootID: 900}, false},
		{"event that is its own root", with(guest, bound(10)), Event{ID: 11, ThreadRootID: 11}, false},
		{"negative bound", with(member, bound(-1)), Event{ID: 11}, false},
		{"unknown kind", Principal{ID: 1}, Event{ID: 11}, false},
		{"undefined kind", Principal{ID: 1, Kind: 9}, Event{ID: 11}, false},
		{"no principal", Principal{}, Event{ID: 11}, false},
		{"no event", member, Event{}, false},
		{"negative root", member, Event{ID: 11, ThreadRootID: -1}, false},
	}
	for _, tt := range tests {
		if got := tt.p.CanSee(tt.e); got != tt.want {
			t.Errorf("%s: got %v", tt.name, got)
		}
	}
}

// Text must not appear however a value is printed, logged or encoded.
func TestTextIsNotPrinted(t *testing.T) {
	const secret = "sentinel-text"
	e := Event{ID: 42, Scope: scope(), Author: Principal{ID: 3, Name: secret}, Text: secret}
	m := ChatMessage{RoleUser, secret}
	req := ChatRequest{System: secret, Messages: []ChatMessage{m}}
	for _, v := range []any{
		e, &e, []Event{e}, map[string]Event{"a": e}, struct{ E Event }{e},
		e.Author, &e.Author, Page{Events: []Event{e}}, &Page{Events: []Event{e}},
		Invocation{e, []Event{e}}, &Invocation{e, []Event{e}},
		m, &m, []ChatMessage{m}, req, &req,
		ChatResponse{Text: secret}, &ChatResponse{Text: secret}, Reply{secret}, &Reply{secret},
		Result{&Reply{secret}}, &Result{&Reply{secret}}, Result{},
	} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
			if out := fmt.Sprintf(verb, v); strings.Contains(out, secret) || strings.Contains(out, fmt.Sprintf("%x", secret)) {
				t.Errorf("%s of %T: %s", verb, v, out)
			}
		}
		var buf bytes.Buffer
		slog.New(slog.NewTextHandler(&buf, nil)).Info("x", "v", v)
		slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "v", v)
		if strings.Contains(buf.String(), secret) {
			t.Errorf("slog of %T: %s", v, &buf)
		}
		out, err := json.Marshal(v)
		if err != nil {
			t.Errorf("%T: %v", v, err)
		}
		if strings.Contains(string(out), secret) {
			t.Errorf("json of %T: %s", v, out)
		}
	}
	if got, want := fmt.Sprint(e), "event 42 (channel 7, author 3, 13 bytes)"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
