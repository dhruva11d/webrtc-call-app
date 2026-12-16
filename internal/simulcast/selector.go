package simulcast

import (
	"sync"
	"time"

	"github.com/pion/rtp"

	"call-app/internal/rtprewrite"
	"call-app/internal/vp8"
)

type selector struct {
	mu          sync.Mutex
	current     string
	target      string
	waitingFrom time.Time
	lastAsk     time.Time
	rw          rtprewrite.Rewriter
	write       func(*rtp.Packet) error
	askKeyframe func(rid string)
	onSwitch    func(from, to string, waited time.Duration)

	isKey    func([]byte) bool
	fwdBytes uint64
	// dropEmpty leaves out packets without a payload (padding a browser sends to probe the line).
	dropEmpty bool
	// retired is set when a downlink slot moves to another person: an already queued packet of the old one is not written.
	retired bool
	// held keeps video back while the viewer's connection is still being set up: what is written then is thrown away.
	held bool
}

// release lets video through, starting on a keyframe.
func (s *selector) release() {
	s.mu.Lock()
	s.held = false
	s.mu.Unlock()
	s.reset()
}

// layerOff is the target of a slot the viewer is not showing: it matches no layer, and the slot sends no video.
const layerOff = "off"

// retire stops this selector for good and returns where its numbering got to, for the one that takes over the track.
func (s *selector) retire() rtprewrite.Rewriter {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.retired = true
	return s.rw
}

func (s *selector) keyframe(payload []byte) bool {
	if s.isKey != nil {
		return s.isKey(payload)
	}
	return vp8.IsKeyframe(payload)
}

func (s *selector) snapshot() (current, target string, bytes uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current, s.target, s.fwdBytes
}

func (s *selector) targetLayer() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.target
}

func (s *selector) setTarget(rid string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rid != s.target {
		s.target = rid
		s.waitingFrom = time.Now()
		s.lastAsk = time.Time{}
		if rid == layerOff {
			// showing it again must start on a keyframe
			s.current = ""
		}
	}
}

func (s *selector) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current = ""
	s.waitingFrom = time.Now()
	s.lastAsk = time.Time{}
}

func (s *selector) currentLayer() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current
}

func (s *selector) handle(rid string, pkt *rtp.Packet) { s.forward(rid, pkt, "") }

// forward is handle with a stand-in: the layer to use while the publisher is not sending the target.
func (s *selector) forward(rid string, pkt *rtp.Packet, standIn string) {
	// The request is made outside the selector's lock: it takes the registry's lock, and the registry takes
	// this one when a publisher reconnects.
	if s.pass(rid, pkt, standIn) && s.askKeyframe != nil {
		s.askKeyframe(rid)
	}
}

// pass writes pkt if it belongs to this viewer and reports whether a keyframe must be requested.
func (s *selector) pass(rid string, pkt *rtp.Packet, standIn string) (needKeyframe bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if s.retired || s.held || s.target == layerOff {
		return false
	}

	want := s.target
	if standIn != "" {
		want = standIn
	}
	if rid == want && rid != s.current {
		if !s.keyframe(pkt.Payload) {
			if now.Sub(s.lastAsk) > 500*time.Millisecond {
				s.lastAsk = now
				return true
			}
			return false
		}
		from := s.current
		s.current = rid
		s.rw.BeginSource()
		if s.onSwitch != nil {
			s.onSwitch(from, rid, now.Sub(s.waitingFrom))
		}
	}
	if rid != s.current {
		return false
	}
	if s.dropEmpty && len(pkt.Payload) == 0 && s.rw.Skip(pkt.SequenceNumber) {
		return false
	}
	out := pkt.Clone()
	s.rw.Rewrite(out, now)
	s.fwdBytes += uint64(len(out.Payload) + 12)
	s.write(out)
	return false
}
