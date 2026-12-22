package memory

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
	// LostReplies posts each reply but tells the caller that it timed out.
	LostReplies
)

// overlap is how many earlier events OverlappingPages repeats.
const overlap = 2

// SetFaults replaces the faults that every connection meets. Call it with none
// to recover.
func (s *Server) SetFaults(faults ...Fault) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.faults = map[Fault]bool{}
	for _, f := range faults {
		must(f >= Outage && f <= LostReplies, "unknown fault")
		s.faults[f] = true
	}
}
