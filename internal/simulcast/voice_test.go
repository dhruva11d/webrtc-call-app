package simulcast

import (
	"testing"
	"time"

	"github.com/pion/rtp"
)

func TestVoiceNumbersGoOnWhenTheSourceChanges(t *testing.T) {
	n, now := newVoiceNumbering(), time.Now()
	var last uint16
	for i, src := range []struct {
		ssrc  uint32
		first uint16
	}{{10, 40000}, {20, 1}, {30, 39990}, {40, 65500}} {
		for k := uint16(0); k < 100; k++ {
			now = now.Add(20 * time.Millisecond)
			p := &rtp.Packet{Header: rtp.Header{SSRC: src.ssrc, SequenceNumber: src.first + k, Timestamp: uint32(k) * 960}}
			n.number(p, now)
			if (i > 0 || k > 0) && p.SequenceNumber != last+1 {
				t.Fatalf("source %d, packet %d: number %d follows %d", i, k, p.SequenceNumber, last)
			}
			last = p.SequenceNumber
		}
	}
}
