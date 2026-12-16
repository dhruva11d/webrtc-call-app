package rtprewrite

import (
	"testing"
	"time"

	"github.com/pion/rtp"
)

func pkt(seq uint16, ts uint32) *rtp.Packet {
	return &rtp.Packet{Header: rtp.Header{SequenceNumber: seq, Timestamp: ts}}
}

func TestFirstSourcePassesThrough(t *testing.T) {
	var r Rewriter
	r.BeginSource()
	p := pkt(100, 5000)
	r.Rewrite(p, time.Now())
	if p.SequenceNumber != 100 || p.Timestamp != 5000 {
		t.Fatalf("first source must be unchanged, got seq=%d ts=%d", p.SequenceNumber, p.Timestamp)
	}
}

func TestSwitchKeepsSequenceContinuousAndTimestampForward(t *testing.T) {
	var r Rewriter
	now := time.Now()
	r.BeginSource()
	for i := uint16(0); i < 3; i++ {
		r.Rewrite(pkt(100+i, 1000+uint32(i)*3000), now.Add(time.Duration(i)*33*time.Millisecond))
	}
	lastTS := r.lastTS

	r.BeginSource()
	p := pkt(40000, 7)
	r.Rewrite(p, now.Add(time.Second))
	if p.SequenceNumber != 103 {
		t.Fatalf("sequence must continue at 103, got %d", p.SequenceNumber)
	}
	if p.Timestamp <= lastTS {
		t.Fatalf("timestamp must move forward: last %d, new %d", lastTS, p.Timestamp)
	}
	if gap := p.Timestamp - lastTS; gap < 80000 || gap > 100000 {
		t.Fatalf("a ~1 s pause should be ~90000 ticks, got %d", gap)
	}

	next := pkt(40001, 7+3000)
	r.Rewrite(next, now.Add(time.Second+33*time.Millisecond))
	if next.SequenceNumber != 104 || next.Timestamp-p.Timestamp != 3000 {
		t.Fatalf("spacing inside one source must be preserved, got seq=%d dts=%d", next.SequenceNumber, next.Timestamp-p.Timestamp)
	}
}

func TestSequenceWrapAround(t *testing.T) {
	var r Rewriter
	now := time.Now()
	r.BeginSource()
	r.Rewrite(pkt(65535, 10), now)
	r.BeginSource()
	p := pkt(500, 20)
	r.Rewrite(p, now.Add(time.Second))
	if p.SequenceNumber != 0 {
		t.Fatalf("sequence after 65535 must wrap to 0, got %d", p.SequenceNumber)
	}
}

func TestLatePacketDoesNotMoveTheSwitchReference(t *testing.T) {
	var r Rewriter
	now := time.Now()
	mk := func(seq uint16, ts uint32) *rtp.Packet {
		return &rtp.Packet{Header: rtp.Header{SequenceNumber: seq, Timestamp: ts}}
	}
	for i, seq := range []uint16{100, 101, 103} { // 102 is lost
		r.Rewrite(mk(seq, 9000), now.Add(time.Duration(i)*time.Millisecond))
	}
	late := mk(102, 9000)
	r.Rewrite(late, now.Add(10*time.Millisecond))
	if late.SequenceNumber != 102 {
		t.Fatalf("a late packet keeps its place in the stream: got %d want 102", late.SequenceNumber)
	}
	r.BeginSource()
	next := mk(5000, 1)
	r.Rewrite(next, now.Add(20*time.Millisecond))
	if next.SequenceNumber != 104 {
		t.Fatalf("after a switch the stream continues after the newest packet (103): got %d want 104", next.SequenceNumber)
	}
}

func TestSkippedPacketsLeaveNoHoleAndALatePacketKeepsItsNumber(t *testing.T) {
	var r Rewriter
	now := time.Now()
	r.BeginSource()
	send := func(seq uint16) uint16 {
		p := pkt(seq, 3000)
		r.Rewrite(p, now)
		return p.SequenceNumber
	}
	got := []uint16{send(65534)}
	r.Skip(65535) // padding
	got = append(got, send(0))
	r.Skip(1) // padding
	r.Skip(2) // padding
	got = append(got, send(4))
	got = append(got, send(3)) // a packet from after the padding that arrives late
	want := []uint16{65534, 65535, 1, 0}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestMoreSkipsThanAreRememberedStillCount(t *testing.T) {
	var r Rewriter
	now := time.Now()
	r.BeginSource()
	r.Rewrite(pkt(10, 1), now)
	for i := 1; i <= maxSkipped+100; i++ {
		r.Skip(uint16(10 + i))
	}
	p := pkt(uint16(10+maxSkipped+101), 2)
	r.Rewrite(p, now)
	if p.SequenceNumber != 11 {
		t.Fatalf("want 11, got %d", p.SequenceNumber)
	}
}

func TestAPacketFromBeforeASkipIsNotShifted(t *testing.T) {
	var r Rewriter
	now := time.Now()
	r.BeginSource()
	send := func(seq uint16) uint16 {
		p := pkt(seq, 3000)
		r.Rewrite(p, now)
		return p.SequenceNumber
	}
	send(10) // 11 is delayed on the network
	if !r.Skip(12) {
		t.Fatal("padding that arrives in order is left out")
	}
	if a, b := send(13), send(11); a != 12 || b != 11 {
		t.Fatalf("got %d then %d, want 12 then 11", a, b)
	}
}

func TestLatePaddingIsSentToFillTheNumberReservedForIt(t *testing.T) {
	var r Rewriter
	now := time.Now()
	r.BeginSource()
	r.Rewrite(pkt(65535, 1), now)
	p := pkt(1, 1) // packet 0, which is padding, is delayed
	r.Rewrite(p, now)
	if r.Skip(0) {
		t.Fatal("padding that arrives late must be sent: leaving it out would repeat a number later")
	}
	late, next := pkt(0, 1), pkt(2, 1)
	r.Rewrite(late, now)
	r.Rewrite(next, now)
	if late.SequenceNumber != 0 || next.SequenceNumber != 2 || p.SequenceNumber != 1 {
		t.Fatalf("got %d %d %d", p.SequenceNumber, late.SequenceNumber, next.SequenceNumber)
	}
	if r.Skip(2) {
		t.Fatal("a repeated packet is not left out twice")
	}
}
