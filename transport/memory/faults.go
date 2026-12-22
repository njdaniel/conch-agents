package memory

import "github.com/njdaniel/conch-agents/core"

// Fault is something that goes wrong between an agent and Conch. Faults are
// kept apart from transporttest because a healthy server never shows them.
type Fault uint8

const (
	// Outage fails every call before it reaches Conch.
	Outage Fault = iota + 1
	// OverlappingPages starts each page of Events with some that come before it.
	OverlappingPages
	// StuckPages makes every page of Events claim there is more, and point
	// back to where it started. A caller that trusts it never finishes.
	StuckPages
)

// overlap is how many earlier events OverlappingPages repeats.
const overlap = 2

// SetFaults replaces the faults that every connection meets. Call it with none
// to recover. It doesn't affect LoseReplies.
func (s *Server) SetFaults(faults ...Fault) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.faults = map[Fault]bool{}
	for _, f := range faults {
		must(f >= Outage && f <= StuckPages, "unknown fault")
		s.faults[f] = true
	}
}

// LoseReplies posts each reply from now on, but gives the caller an error of
// this kind, as if only the answer had been lost. The kind is TransportTimeout,
// TransportUnavailable or TransportBadResponse, or zero to recover.
func (s *Server) LoseReplies(kind core.TransportErrorKind) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch kind {
	case 0, core.TransportTimeout, core.TransportUnavailable, core.TransportBadResponse:
		s.lostReply = kind
	default:
		panic("memory: Conch gives this error only when it posts nothing")
	}
}
