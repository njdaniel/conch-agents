package runner

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/provider/mock"
)

// Whatever comes before a message that can't be read is left out of the loop
// guard's history, because that message may be an agent's.
func TestUnbroken(t *testing.T) {
	good := func(id int64) core.Event {
		return core.Event{ID: id, Author: core.Principal{ID: 1, Kind: core.KindHuman}, CreatedAt: time.Unix(1, 0),
			Scope: core.Scope{Instance: instance, Community: core.DefaultCommunity, ChannelID: 1, Audience: core.ChannelAudience}}
	}
	bad := func(id int64) core.Event { return core.Event{ID: id} }
	tests := map[string]struct {
		recent []core.Event
		want   []int64
	}{
		"all readable":             {[]core.Event{good(1), good(2), good(5)}, []int64{1, 2}},
		"only after the gap":       {[]core.Event{good(1), bad(2), good(3), good(5)}, []int64{3}},
		"in any order":             {[]core.Event{good(5), good(3), bad(2), good(1)}, []int64{3}},
		"gap just before":          {[]core.Event{good(1), good(2), bad(4), good(5)}, nil},
		"a later gap is no matter": {[]core.Event{good(1), good(5), bad(6)}, []int64{1}},
		"message not reached":      {[]core.Event{good(1), good(2)}, nil},
		"no id":                    {[]core.Event{good(1), bad(0), good(5)}, nil},
	}
	for name, tt := range tests {
		var got []int64
		for _, e := range unbroken(tt.recent, 5) {
			got = append(got, e.ID)
		}
		if len(got) != len(tt.want) || (len(got) > 0 && got[0] != tt.want[0]) {
			t.Errorf("%s: %v, want %v", name, got, tt.want)
		}
	}
}

// A stop command that comes just before posting still wins.
func TestStopJustBeforePosting(t *testing.T) {
	c := &channel{}
	if c.startPosting(&item{stopped: true}) {
		t.Error("a stopped message may be posted")
	}
	it := &item{}
	if !c.startPosting(it) || !it.posting {
		t.Error("a message that wasn't stopped may not be posted")
	}
}

// Conch no longer says what somebody who left could see, so it is nothing. If it
// doesn't even say that they are a person, they get no answer.
func TestPromptForSomebodyWhoLeft(t *testing.T) {
	for _, known := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			p := mock.New()
			w.provider = p
			bob := joined(w, "bob", core.KindHuman)
			w.wrap = func(tr core.Transport) core.Transport {
				return hookedTransport{Transport: tr, edit: func(e *core.Event) {
					if known && e.Author.ID == bob {
						e.Author.Kind = core.KindHuman
					}
				}}
			}
			stop := w.start()
			w.say("EARLIER")
			w.server.Post(w.lab, bob, core.ChannelAudience, "@bot hi")
			w.server.Leave(w.lab, bob)
			settle(10 * time.Second)
			want := 0
			if known {
				want = 1
			}
			if n := len(p.Requests()); n != want {
				t.Errorf("known %v: %d model calls, want %d", known, n, want)
			}
			for _, r := range p.Requests() {
				for _, m := range r.Messages {
					if strings.Contains(m.Text, "EARLIER") {
						t.Error("the prompt holds an earlier message")
					}
				}
			}
			w.wantStopped(stop, nil)
		})
	}
}
