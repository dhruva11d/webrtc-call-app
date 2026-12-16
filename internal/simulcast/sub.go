package simulcast

import (
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
	"log"
	"math"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/interceptor/pkg/cc"

	"call-app/internal/adapt"
	"call-app/internal/netem"
	"call-app/internal/roomauth"
)

type simSub struct {
	id   string
	room string
	reg  *simRegistry
	sel  *selector
	pc   *webrtc.PeerConnection

	audioWrite func(*rtp.Packet) error // set before the viewer is registered, nil when it did not ask for audio
	audioRED   bool                    // the viewer takes redundant audio
	opusPT     uint8                   // the payload type the viewer uses for Opus
	auto       atomic.Bool
	adMu       sync.Mutex
	ad         *adapt.LossAdapter

	bweMode atomic.Bool

	lossBits atomic.Uint64 // latest viewer-reported loss in percent, as float64 bits
	lossAt   atomic.Int64  // when it was reported, unix nanoseconds
	bweAd    *adapt.BWEAdapter

	serMu   sync.Mutex
	series  []seriesPoint
	started time.Time

	est       cc.BandwidthEstimator
	shaper    *netem.ShapedConn
	mux       ice.UDPMux
	done      chan struct{}
	closeOnce sync.Once

	mime       string
	mismatched atomic.Bool
	// slot marks a line of a group downlink: it has no connection, estimator or control endpoints of its own.
	slot bool
}

func (s *simSub) warnMismatch(publisherMime string) {
	if s.mismatched.CompareAndSwap(false, true) {
		log.Printf("[sub %s] this viewer was set up for %s but the publisher sends %s: reload the viewer page", s.tag(), s.mime, publisherMime)
	}
}

func (s *simSub) policyName() string {
	if s.bweMode.Load() {
		return "bwe"
	}
	return "loss"
}

func (s *simSub) onEstimate(estKbps float64, now time.Time) {
	if !s.auto.Load() || !s.bweMode.Load() {
		return
	}
	s.adMu.Lock()
	layer, changed := s.bweAd.ObserveWithLoss(estKbps, s.reg.rateSnapshot(), s.recentLoss(now), now)
	s.adMu.Unlock()
	if changed {
		log.Printf("[sub %s] auto(bwe): estimate %.0f kbps, moving to layer %q", s.tag(), estKbps, layer)
		s.sel.setTarget(layer)
	}
}

// recentLoss is the loss the viewer last reported, or 0 when the report is older than a few seconds.
func (s *simSub) recentLoss(now time.Time) float64 {
	if now.UnixNano()-s.lossAt.Load() > int64(4*time.Second) {
		return 0
	}
	return math.Float64frombits(s.lossBits.Load())
}

func (s *simSub) onLoss(lossPct float64) {
	s.lossBits.Store(math.Float64bits(lossPct))
	s.lossAt.Store(time.Now().UnixNano())
	if !s.auto.Load() || s.bweMode.Load() {
		return
	}
	s.adMu.Lock()
	layer, changed := s.ad.Observe(lossPct, time.Now())
	s.adMu.Unlock()
	if lossPct >= adapt.LossUpPct || changed {
		log.Printf("[sub %s] auto: reported loss %.1f%% on %q", s.tag(), lossPct, s.sel.currentLayer())
	}
	if changed {
		log.Printf("[sub %s] auto: moving to layer %q", s.tag(), layer)
		s.sel.setTarget(layer)
	}
}

func (s *simSub) setAuto(on, bwe bool) {
	if on {
		s.adMu.Lock()
		s.ad = adapt.NewLossAdapter(s.sel.targetLayer())
		s.bweAd = adapt.NewBWEAdapter(s.sel.targetLayer())
		s.adMu.Unlock()
		s.bweMode.Store(bwe)
	}
	s.auto.Store(on)
}

// tag is the short form of the secret id that is safe to put in logs.
func (s *simSub) tag() string { return s.id[:min(8, len(s.id))] }

// subFor finds the viewer named by ?id= and requires a viewer token for its room.
func subFor(w http.ResponseWriter, r *http.Request, auth *roomauth.Auth) *simSub {
	sub := findSub(r)
	if sub == nil {
		http.Error(w, "unknown subscriber", http.StatusNotFound)
		return nil
	}
	if !auth.Check(w, r, roomauth.RoleSubscribe, sub.room, "") {
		return nil
	}
	return sub
}

func findSub(r *http.Request) *simSub {
	return rooms.findSub(r.URL.Query().Get("id"))
}
