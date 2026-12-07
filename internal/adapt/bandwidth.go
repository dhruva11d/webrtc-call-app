package adapt

import "time"

// Floors used until a layer's real send rate has been measured; the measured rate wins when higher.
var layerNeedKbps = map[string]float64{"q": 150, "h": 500, "f": 1500}

const (
	bweHeadroom   = 0.85
	bweDownNeeded = 2
	bweUpNeeded   = 5

	// The estimate alone saws up and down by itself (PC experiment: 1377 to 356 kbps with nothing changed), so it may only
	// trigger a step down after many low readings. Viewer-reported loss is delivery evidence and keeps the fast path.
	bweDownQuiet   = 8
	bweLossDown    = 3.0
	bweLayerMargin = 1.0

	// GCC caps its estimate near 1.5x the rate it receives, so a sender that
	// only sends the layer the estimate allows can never see the estimate rise.
	bwePinnedMin = 1.2
	// Phone logs (2026-12-02) showed 1.8-2.0x on the lowest layer on a 5 ms Wi-Fi link, so the band reaches 2.2.
	// A wrong trial costs seconds at the higher layer, then the failed-probe backoff doubles the wait.
	bwePinnedMax = 2.2
)

// upSettle is how long a new, higher layer is given before a low estimate can send the viewer back down.
// The estimate falls sharply when a layer switch sends a keyframe burst, then recovers within about ten seconds (PC
// experiment, tools/gate/estimator-lab.mjs); stepping down at once threw the higher layer away every cycle.
const upSettle = 10 * time.Second

type BWEAdapter struct {
	idx        int
	low, high  int
	pinned     int
	lastChange time.Time
	lastUp     time.Time
	upWait     time.Duration
}

func NewBWEAdapter(layer string) *BWEAdapter {
	a := &BWEAdapter{idx: 1, upWait: baseUpWait}
	for i, l := range layerOrder {
		if l == layer {
			a.idx = i
		}
	}
	return a
}

func layerNeed(layer string, measuredKbps map[string]float64) float64 {
	if m := measuredKbps[layer]; m > layerNeedKbps[layer] {
		return m
	}
	return layerNeedKbps[layer]
}

func fittingLayer(estKbps float64, measuredKbps map[string]float64) int {
	best := 0
	for i, l := range layerOrder {
		if estKbps*bweHeadroom >= layerNeed(l, measuredKbps)*bweLayerMargin {
			best = i
		}
	}
	return best
}

func (a *BWEAdapter) appLimited(estKbps float64, measuredKbps map[string]float64) bool {
	if a.idx >= len(layerOrder)-1 {
		return false
	}
	cur := layerNeed(layerOrder[a.idx], measuredKbps)
	return estKbps >= bwePinnedMin*cur && estKbps <= bwePinnedMax*cur
}

// holdsCurrent is true when the layer being delivered has a measured rate and the estimate leaves headroom over it.
// Right after a step-up the estimate is only about 1.5x the rate being sent, so comparing it with the layer's assumed
// need (the floor) would reject a layer that is in fact working; the floors stay for layers not yet tried.
func (a *BWEAdapter) holdsCurrent(estKbps float64, measuredKbps map[string]float64) bool {
	m := measuredKbps[layerOrder[a.idx]]
	return m > 0 && estKbps*bweHeadroom >= m
}

func (a *BWEAdapter) settled(now time.Time) bool {
	return a.lastUp.IsZero() || now.Sub(a.lastUp) >= upSettle
}

func (a *BWEAdapter) stepUp(now time.Time) (string, bool) {
	a.idx++
	a.low, a.high, a.pinned = 0, 0, 0
	a.lastChange = now
	a.lastUp = now
	return layerOrder[a.idx], true
}

func (a *BWEAdapter) Observe(estKbps float64, measuredKbps map[string]float64, now time.Time) (string, bool) {
	return a.ObserveWithLoss(estKbps, measuredKbps, 0, now)
}

// ObserveWithLoss is Observe plus the recent loss the viewer reported, in percent.
func (a *BWEAdapter) ObserveWithLoss(estKbps float64, measuredKbps map[string]float64, lossPct float64, now time.Time) (string, bool) {
	lossy := lossPct >= bweLossDown
	fit := fittingLayer(estKbps, measuredKbps)
	if fit < a.idx && a.holdsCurrent(estKbps, measuredKbps) {
		fit = a.idx
	}
	switch {
	case fit < a.idx:
		a.low++
		a.high, a.pinned = 0, 0
	case fit > a.idx:
		a.high++
		a.low, a.pinned = 0, 0
		if !a.lastUp.IsZero() && now.Sub(a.lastUp) > stableToBase {
			a.upWait = baseUpWait
		}
	default:
		a.low, a.high = 0, 0
		if a.appLimited(estKbps, measuredKbps) {
			a.pinned++
		} else {
			a.pinned = 0
		}
	}

	downNeeded := bweDownQuiet
	if lossy {
		downNeeded = bweDownNeeded
	}
	if a.low >= downNeeded && now.Sub(a.lastChange) >= minHold && (a.settled(now) || lossy) {
		if !a.lastUp.IsZero() && now.Sub(a.lastUp) < failedProbe {
			a.upWait = min(a.upWait*2, maxUpWait)
		}
		a.idx = fit
		a.low, a.high = 0, 0
		a.lastChange = now
		return layerOrder[a.idx], true
	}
	if (a.high >= bweUpNeeded || a.pinned >= bweUpNeeded) && now.Sub(a.lastChange) >= a.upWait {
		return a.stepUp(now)
	}
	return "", false
}
