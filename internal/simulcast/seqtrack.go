package simulcast

// maxTrackedGap is the largest jump treated as "packets are missing and may still arrive". A bigger jump
// means the stream restarted, so there is nothing to wait for.
const maxTrackedGap = 512

// pruneAbove is the size at which entries older than pruneAge are forgotten, so a stream that never
// recovers cannot grow the table.
const (
	pruneAbove = 1024
	pruneAge   = 1024
)

type seqTracker struct {
	started   bool
	last      uint16
	lost      uint64 // sequence numbers skipped when a later packet arrived
	recovered uint64 // skipped sequence numbers that arrived afterwards (a retransmission)
	missing   map[uint16]struct{}
}

// accept reports whether the packet should be forwarded: every new packet, and a late packet that fills a
// gap exactly once. Duplicates and packets that were never missing are rejected.
func (t *seqTracker) accept(seq uint16) bool {
	if !t.started {
		t.started = true
		t.last = seq
		return true
	}
	gap := seq - t.last
	switch {
	case gap == 0:
		return false
	case gap >= 0x8000: // older than the newest packet
		if _, ok := t.missing[seq]; ok {
			delete(t.missing, seq)
			t.recovered++
			return true
		}
		return false
	}
	if gap > 1 {
		t.lost += uint64(gap - 1)
		if gap-1 <= maxTrackedGap {
			if t.missing == nil {
				t.missing = make(map[uint16]struct{})
			}
			for s := t.last + 1; s != seq; s++ {
				t.missing[s] = struct{}{}
			}
			if len(t.missing) > pruneAbove {
				for s := range t.missing {
					if t.last-s > pruneAge && t.last-s < 0x8000 {
						delete(t.missing, s)
					}
				}
			}
		}
	}
	t.last = seq
	return true
}
