package rtprewrite

import (
	"time"

	"github.com/pion/rtp"
)

const videoClockRate = 90000

// maxSkipped bounds the memory of left-out packets; a later packet from before them still gets its own number.
const maxSkipped = 256

type Rewriter struct {
	// Rate is the clock rate of the stream; 0 means video (90000).
	Rate    uint32
	skipped []uint16
	high    uint16 // newest packet of the source seen, sent or left out
	started bool
	fresh   bool
	lastSeq uint16
	lastTS  uint32
	lastAt  time.Time
	seqOff  uint16
	tsOff   uint32
}

func (r *Rewriter) BeginSource() { r.fresh = true }

// Skip leaves packet seq out without leaving a hole in the numbering. It reports false for a late packet, whose number
// is already reserved: that one has to be sent.
func (r *Rewriter) Skip(seq uint16) bool {
	if r.fresh || !r.started {
		return true
	}
	// validate:allow M14 uint16 subtraction compared with half the range is the wrap-safe form
	if r.high-seq < 0x8000 {
		return false
	}
	r.high = seq
	if len(r.skipped) == maxSkipped {
		r.seqOff--
		r.skipped = r.skipped[1:]
	}
	r.skipped = append(r.skipped[:len(r.skipped):len(r.skipped)], seq)
	return true
}

func (r *Rewriter) Rewrite(p *rtp.Packet, now time.Time) {
	if r.fresh {
		if r.started {
			r.seqOff = r.lastSeq + 1 - p.SequenceNumber
			rate := r.Rate
			if rate == 0 {
				rate = videoClockRate
			}
			elapsed := uint32(now.Sub(r.lastAt).Seconds() * float64(rate))
			if elapsed == 0 {
				elapsed = 1
			}
			r.tsOff = r.lastTS + elapsed - p.Timestamp
		}
		r.fresh = false
		r.skipped = nil
		r.high = p.SequenceNumber
	}
	// validate:allow M14 uint16 subtraction compared with half the range is the wrap-safe form
	if p.SequenceNumber-r.high < 0x8000 {
		r.high = p.SequenceNumber
	}
	off := r.seqOff
	for _, s := range r.skipped {
		// validate:allow M14 uint16 subtraction compared with half the range is the wrap-safe form
		if p.SequenceNumber-s < 0x8000 {
			off--
		}
	}
	p.SequenceNumber += off
	p.Timestamp += r.tsOff
	// validate:allow M14 uint16 subtraction compared with half the range is the wrap-safe form
	if r.started && r.lastSeq-p.SequenceNumber < 0x8000 && p.SequenceNumber != r.lastSeq {
		return // a late retransmission: keep the newest packet as the reference for a later layer switch
	}
	r.lastSeq = p.SequenceNumber
	r.lastTS = p.Timestamp
	r.lastAt = now
	r.started = true
}
