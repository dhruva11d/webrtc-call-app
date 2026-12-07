package simulcast

import "testing"

func TestSeqTrackerRejectsDuplicatesBeforeCounting(t *testing.T) {
	var tr seqTracker
	accepted := 0
	for _, s := range []uint16{17601, 17601, 17601, 17602, 17601, 17602, 17603} {
		if tr.accept(s) {
			accepted++
		}
	}
	if accepted != 3 {
		t.Fatalf("a packet seen many times must count once, accepted %d of 7, want 3", accepted)
	}
	if tr.lost != 0 {
		t.Fatalf("no packet is missing, lost=%d", tr.lost)
	}
}

func TestSeqTrackerCountsGapsAndWrap(t *testing.T) {
	var tr seqTracker
	for _, s := range []uint16{65534, 65535, 2} {
		if !tr.accept(s) {
			t.Fatalf("seq %d is new and must be accepted", s)
		}
	}
	if tr.lost != 2 {
		t.Fatalf("65535 -> 2 skips 0 and 1, lost=%d want 2", tr.lost)
	}
}

func TestSeqTrackerAcceptsALatePacketThatFillsAGapExactlyOnce(t *testing.T) {
	var tr seqTracker
	for _, s := range []uint16{100, 101, 104} { // 102 and 103 are skipped
		tr.accept(s)
	}
	if tr.lost != 2 {
		t.Fatalf("lost=%d want 2", tr.lost)
	}
	if !tr.accept(102) {
		t.Fatal("a retransmission that fills a gap must be forwarded")
	}
	if tr.accept(102) {
		t.Fatal("the same retransmission twice must be forwarded once")
	}
	if tr.accept(90) {
		t.Fatal("a packet that was never missing must not be accepted")
	}
	if !tr.accept(103) || tr.recovered != 2 {
		t.Fatalf("both skipped packets should be recovered, recovered=%d", tr.recovered)
	}
}

func TestSeqTrackerFillsAGapAcrossTheWrap(t *testing.T) {
	var tr seqTracker
	for _, s := range []uint16{65534, 1} { // 65535 and 0 skipped
		tr.accept(s)
	}
	if !tr.accept(65535) || !tr.accept(0) {
		t.Fatal("late packets across the wrap must be accepted")
	}
}

func TestSeqTrackerDoesNotWaitForAHugeJump(t *testing.T) {
	var tr seqTracker
	tr.accept(10)
	tr.accept(10 + maxTrackedGap + 50) // the stream restarted: nothing to wait for
	if len(tr.missing) != 0 {
		t.Fatalf("a huge jump must not fill the table, got %d entries", len(tr.missing))
	}
	if tr.accept(20) {
		t.Fatal("a packet from before a restart must be rejected")
	}
}

func TestSeqTrackerTableStaysBounded(t *testing.T) {
	var tr seqTracker
	seq := uint16(0)
	tr.accept(seq)
	for i := 0; i < 5000; i++ { // every other packet is lost and never recovered
		seq += 2
		tr.accept(seq)
	}
	if len(tr.missing) > pruneAbove+maxTrackedGap {
		t.Fatalf("missing table grew to %d", len(tr.missing))
	}
}
