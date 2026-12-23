package conch

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/njdaniel/conch-agents/core"
)

// The parts of Conch's JSON that this library uses. Conch's documentation and
// fixtures are the contract. Fields that aren't here are ignored. A pointer is a
// field that must be there: without it the answer is refused, not guessed at.

type wireError struct {
	Code string `json:"code"`
}

type wireWhoAmI struct {
	ID    *int64          `json:"id"`
	Kind  *string         `json:"kind"`
	Name  *string         `json:"name"`
	Class string          `json:"identity_class"`
	Guest json.RawMessage `json:"guest"`
}

func (w wireWhoAmI) principal() (core.Principal, error) {
	if w.ID == nil || *w.ID <= 0 || w.Kind == nil || w.Name == nil || *w.Name == "" {
		return core.Principal{}, fail(core.TransportBadResponse)
	}
	kind, err := core.ParseKind(*w.Kind)
	if err != nil {
		return core.Principal{}, fail(core.TransportBadResponse)
	}
	return core.Principal{ID: *w.ID, Kind: kind, Name: *w.Name, Guest: w.Class == "guest" || present(w.Guest)}, nil
}

type wireChannels struct {
	Channels *[]struct {
		ID   *int64  `json:"id"`
		Name *string `json:"name"`
	} `json:"channels"`
}

func (w wireChannels) find(name string) (int64, error) {
	if w.Channels == nil {
		return 0, fail(core.TransportBadResponse)
	}
	var found int64
	for _, c := range *w.Channels {
		if c.ID == nil || *c.ID <= 0 || c.Name == nil || *c.Name == "" {
			return 0, fail(core.TransportBadResponse)
		}
		if *c.Name != name {
			continue
		}
		if found != 0 {
			return 0, fail(core.TransportBadResponse) // names are unique
		}
		found = *c.ID
	}
	// As a part of an address, these two would lead to another route.
	if found == 0 || name == "." || name == ".." {
		return 0, fail(core.TransportNotFound)
	}
	return found, nil
}

type wireMembers struct {
	Members *[]struct {
		ID           *int64          `json:"principal_id"`
		Kind         string          `json:"kind"`
		Name         string          `json:"name"`
		HistoryAfter int64           `json:"history_after"`
		Guest        json.RawMessage `json:"guest"`
	} `json:"members"`
}

func (w wireMembers) principals() ([]core.Principal, error) {
	if w.Members == nil {
		return nil, fail(core.TransportBadResponse)
	}
	seen := map[int64]bool{}
	out := make([]core.Principal, 0, len(*w.Members))
	for _, m := range *w.Members {
		if m.ID == nil || *m.ID <= 0 || seen[*m.ID] || m.HistoryAfter < 0 {
			return nil, fail(core.TransportBadResponse)
		}
		seen[*m.ID] = true
		p := core.Principal{ID: *m.ID, Name: m.Name, Guest: present(m.Guest)}
		// Conch may leave the kind out. That one, and a kind we don't know, stay
		// zero, which counts as neither a person nor an agent.
		p.Kind, _ = core.ParseKind(m.Kind)
		if m.HistoryAfter > 0 {
			p.HistoryAfter = &m.HistoryAfter
		}
		out = append(out, p)
	}
	return out, nil
}

type wireMessages struct {
	Messages  *[]wireMessage `json:"messages"`
	NextAfter int64          `json:"next_after"`
}

const messageSchema = "conch.message.v2"

type wireMessage struct {
	Schema       string          `json:"schema"`
	ID           *int64          `json:"id"`
	ChannelID    *int64          `json:"channel_id"`
	AuthorID     *int64          `json:"author_id"`
	CreatedAt    *time.Time      `json:"created_at"`
	Body         *string         `json:"body"`
	ThreadRootID int64           `json:"thread_root_id"`
	EditedAt     time.Time       `json:"edited_at"`
	Removed      bool            `json:"removed"`
	Audience     json.RawMessage `json:"audience"`
}

// event converts a message in s's channel. The author has only an id. If the
// audience is of a kind that this library doesn't know, so has the event.
func (m wireMessage) event(s core.Scope) (core.Event, error) {
	bad := fail(core.TransportBadResponse)
	if m.Schema != messageSchema || m.ID == nil || *m.ID <= 0 || m.ChannelID == nil || *m.ChannelID <= 0 {
		return core.Event{}, bad
	}
	if *m.ChannelID != s.ChannelID {
		return core.Event{}, fail(core.TransportScopeChanged)
	}
	if m.AuthorID == nil || *m.AuthorID <= 0 || m.CreatedAt == nil || m.CreatedAt.IsZero() || m.Body == nil ||
		m.ThreadRootID < 0 || m.ThreadRootID >= *m.ID {
		return core.Event{}, bad
	}
	audience, known, err := parseAudience(m.Audience, *m.AuthorID)
	if err != nil {
		return core.Event{}, err
	}
	if !known {
		return core.Event{ID: *m.ID}, nil
	}
	s.Audience = audience
	return core.Event{
		ID: *m.ID, Scope: s, Author: core.Principal{ID: *m.AuthorID}, CreatedAt: *m.CreatedAt, Text: *m.Body,
		ThreadRootID: m.ThreadRootID, EditedAt: m.EditedAt, Removed: m.Removed,
	}, nil
}

// parseAudience takes only a missing audience for the whole channel. known is
// false for a kind that Conch has added since.
func parseAudience(raw json.RawMessage, author int64) (a core.Audience, known bool, err error) {
	if len(raw) == 0 {
		return core.ChannelAudience, true, nil
	}
	bad := fail(core.TransportBadResponse)
	var w struct {
		Kind         string  `json:"kind"`
		NetID        int64   `json:"net_id"`
		PrincipalIDs []int64 `json:"principal_ids"`
	}
	if json.Unmarshal(raw, &w) != nil || w.Kind == "" { // also for null
		return "", false, bad
	}
	switch w.Kind {
	case "net":
		if w.PrincipalIDs != nil {
			return "", false, bad
		}
		a, err = core.NetAudience(w.NetID)
	case "principals":
		includesAuthor := false
		for _, id := range w.PrincipalIDs {
			includesAuthor = includesAuthor || id == author
		}
		if !includesAuthor || w.NetID != 0 {
			return "", false, bad
		}
		a, err = core.WhisperAudience(w.PrincipalIDs...)
	default:
		return "", false, nil
	}
	if err != nil {
		return "", false, bad
	}
	return a, true, nil
}

type wirePost struct {
	Body         string `json:"body"`
	ThreadRootID int64  `json:"thread_root_id"`
}

type wirePosted struct {
	Message *wireMessage `json:"message"`
}

func present(raw json.RawMessage) bool { return len(raw) > 0 && !bytes.Equal(raw, []byte("null")) }
