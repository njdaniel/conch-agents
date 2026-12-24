// Package statetest checks that a core.State keeps the promises that stop an
// agent from answering twice. An application with its own State should run it.
//
// It can't check what happens across a restart, or that a second process is
// kept out. Test those separately.
package statetest

import (
	"errors"
	"sync"
	"testing"

	"github.com/njdaniel/conch-agents/core"
)

// Run tests the State that open returns. open is called once for each subtest
// and must return an empty State that accepts the given channels, which are
// all on one server and community.
func Run(t *testing.T, open func(t *testing.T, channels []core.Scope) core.State) {
	a := core.Scope{Instance: "https://conch.example", Community: core.DefaultCommunity, ChannelID: 1, Audience: core.ChannelAudience}
	b := a
	b.ChannelID = 11 // starts with the same digit as a
	whisper := in(t, a, func() (core.Audience, error) { return core.WhisperAudience(1, 2) })
	net := in(t, a, func() (core.Audience, error) { return core.NetAudience(1) })

	tests := []struct {
		name string
		run  func(t *testing.T, s core.State)
	}{
		{"cursor", func(t *testing.T, s core.State) {
			wantCursor(t, s, a, 0, false)
			ok(t, s.SetCursor(a, 0)) // an empty channel
			wantCursor(t, s, a, 0, true)
			ok(t, s.SetCursor(a, 10))
			ok(t, s.SetCursor(a, 5))
			wantCursor(t, s, a, 10, true)
			wantCursor(t, s, b, 0, false)
		}},
		{"claim once in each scope", func(t *testing.T, s core.State) {
			for _, sc := range []core.Scope{a, b, whisper, net} {
				wantClaim(t, s, sc, 20, true)
				wantClaim(t, s, sc, 20, false)
			}
			ok(t, s.Finish(a, 20, core.OutcomeFailed, 0))
			wantClaim(t, s, a, 20, false)
			// Only ResetCursor forgets a claim.
			ok(t, s.SetCursor(a, 30))
			ok(t, s.SetCursor(a, 1))
			wantClaim(t, s, a, 20, false)
		}},
		{"other servers and communities", func(t *testing.T, s core.State) {
			// They may be refused, but never taken for the same channel.
			wantClaim(t, s, a, 20, true)
			ok(t, s.SetCursor(a, 20))
			server, community := a, a
			server.Instance = "https://other.example"
			community.Community = "other"
			for _, sc := range []core.Scope{server, community} {
				if fresh, err := s.Claim(sc, 20, 0); err != nil {
					refused(t, err)
				} else if !fresh {
					t.Errorf("a claim on %s, %s counts for %s, %s", a.Instance, a.Community, sc.Instance, sc.Community)
				}
				if _, set, err := s.Cursor(sc); err != nil {
					refused(t, err)
				} else if set {
					t.Errorf("the cursor of %s, %s counts for %s, %s", a.Instance, a.Community, sc.Instance, sc.Community)
				}
			}
		}},
		{"concurrent claims have one winner", func(t *testing.T, s core.State) {
			for id := int64(1); id <= 10; id++ {
				var wg sync.WaitGroup
				won := make(chan struct{}, 16)
				for range cap(won) {
					wg.Go(func() {
						fresh, err := s.Claim(a, id, 0)
						if err != nil {
							t.Error(err)
						} else if fresh {
							won <- struct{}{}
						}
					})
				}
				wg.Wait()
				if len(won) != 1 {
					t.Fatalf("event %d has %d winners", id, len(won))
				}
			}
		}},
		{"finish", func(t *testing.T, s core.State) {
			refused(t, s.Finish(a, 1, core.OutcomeDropped, 0)) // never claimed
			for i, o := range []core.Outcome{core.OutcomeReplied, core.OutcomeDropped, core.OutcomeFailed} {
				id, reply := int64(i+1), int64(0)
				if o == core.OutcomeReplied {
					reply = 100
				}
				wantClaim(t, s, a, id, true)
				refused(t, s.Finish(a, id, 0, 0))
				refused(t, s.Finish(a, id, 99, 0))
				refused(t, s.Finish(a, id, o, 100-reply)) // only a reply has an id
				refused(t, s.Finish(a, id, o, -1))
				refused(t, s.Finish(whisper, id, o, reply))
				ok(t, s.Finish(a, id, o, reply))
				ok(t, s.Finish(a, id, o, reply)) // so that a caller may repeat it after an error
			}
			refused(t, s.Finish(a, 1, core.OutcomeFailed, 0)) // the first result stands
			refused(t, s.Finish(a, 1, core.OutcomeReplied, 101))
		}},
		{"replied in thread", func(t *testing.T, s core.State) {
			// A trigger outside a thread is the root of the one its reply starts.
			wantClaim(t, s, a, 5, true)
			wantReplied(t, s, a, 5, false)
			ok(t, s.Finish(a, 5, core.OutcomeReplied, 6))
			wantReplied(t, s, a, 5, true)

			fresh, err := s.Claim(a, 9, 3)
			if err != nil || !fresh {
				t.Fatal(fresh, err)
			}
			ok(t, s.Finish(a, 9, core.OutcomeReplied, 10))
			wantReplied(t, s, a, 3, true)
			wantReplied(t, s, a, 9, false)
			wantReplied(t, s, b, 3, false)
			wantReplied(t, s, whisper, 3, false)

			wantClaim(t, s, a, 12, true)
			ok(t, s.Finish(a, 12, core.OutcomeFailed, 0))
			wantReplied(t, s, a, 12, false)
		}},
		{"reset", func(t *testing.T, s core.State) {
			scopes := []core.Scope{a, whisper, net}
			for _, sc := range append(scopes, b) {
				for id := int64(4); id <= 6; id++ {
					wantClaim(t, s, sc, id, true)
				}
				ok(t, s.Finish(sc, 6, core.OutcomeReplied, 7))
			}
			ok(t, s.SetCursor(a, 6))
			ok(t, s.SetCursor(b, 6))
			refused(t, s.ResetCursor(a, 7)) // forwards
			refused(t, s.ResetCursor(a, -1))
			ok(t, s.ResetCursor(a, 5))
			wantCursor(t, s, a, 5, true)
			for _, sc := range scopes {
				wantReplied(t, s, sc, 6, false)
				wantClaim(t, s, sc, 4, false)
				wantClaim(t, s, sc, 5, false)
				wantClaim(t, s, sc, 6, true)
				wantClaim(t, s, sc, 6, false)
			}
			wantCursor(t, s, b, 6, true)
			wantClaim(t, s, b, 6, false)
		}},
		{"malformed input", func(t *testing.T, s core.State) {
			bad := a
			bad.Instance = "https://CONCH.example"
			noAudience := a
			noAudience.Audience = ""
			for _, sc := range []core.Scope{{}, bad, noAudience} {
				_, err := s.Claim(sc, 1, 0)
				refused(t, err)
				refused(t, s.Finish(sc, 1, core.OutcomeDropped, 0))
				_, err = s.RepliedInThread(sc, 1)
				refused(t, err)
			}
			for _, sc := range []core.Scope{{}, bad, noAudience, whisper, net} {
				_, _, err := s.Cursor(sc)
				refused(t, err)
				refused(t, s.SetCursor(sc, 1))
				refused(t, s.ResetCursor(sc, 1))
			}
			refused(t, s.SetCursor(a, -1))
			for _, ids := range [][2]int64{{0, 0}, {-1, 0}, {5, 5}, {5, 6}, {5, -1}} {
				_, err := s.Claim(a, ids[0], ids[1])
				refused(t, err)
			}
			_, err := s.RepliedInThread(a, 0)
			refused(t, err)
			wantCursor(t, s, a, 0, false)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, open(t, []core.Scope{a, b})) })
	}
}

func in(t *testing.T, s core.Scope, audience func() (core.Audience, error)) core.Scope {
	t.Helper()
	au, err := audience()
	if err != nil {
		t.Fatal(err)
	}
	s.Audience = au
	return s
}

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func refused(t *testing.T, err error) {
	t.Helper()
	var se core.StateError
	if !errors.As(err, &se) {
		t.Fatalf("got %v, want a core.StateError", err)
	}
}

func wantCursor(t *testing.T, s core.State, sc core.Scope, id int64, set bool) {
	t.Helper()
	got, gotSet, err := s.Cursor(sc)
	if err != nil || got != id || gotSet != set {
		t.Fatalf("Cursor = %d, %v, %v; want %d, %v", got, gotSet, err, id, set)
	}
}

func wantClaim(t *testing.T, s core.State, sc core.Scope, id int64, want bool) {
	t.Helper()
	fresh, err := s.Claim(sc, id, 0)
	if err != nil || fresh != want {
		t.Fatalf("Claim(%s, %d) = %v, %v; want %v", sc.Audience, id, fresh, err, want)
	}
}

func wantReplied(t *testing.T, s core.State, sc core.Scope, root int64, want bool) {
	t.Helper()
	got, err := s.RepliedInThread(sc, root)
	if err != nil || got != want {
		t.Fatalf("RepliedInThread(%s, %d) = %v, %v; want %v", sc.Audience, root, got, err, want)
	}
}
