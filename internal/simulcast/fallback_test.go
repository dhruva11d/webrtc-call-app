package simulcast

import (
	"math"
	"testing"
	"time"

	"github.com/pion/rtp"
)

func oneViewer(target string, layers ...string) (*simRegistry, *simSub, *[]*rtp.Packet) {
	got := &[]*rtp.Packet{}
	sel := &selector{target: target, write: func(p *rtp.Packet) error { *got = append(*got, p); return nil }}
	sub := &simSub{id: "viewer-1", sel: sel}
	r := &simRegistry{layers: map[string]*simLayer{}, subs: map[string]*simSub{"a": sub}, rates: map[string]float64{}}
	for _, rid := range layers {
		r.layers[rid] = &simLayer{}
	}
	return r, sub, got
}

// A weak sender (an emulator, a phone on a poor uplink) sends only the small picture. A viewer waiting
// for the middle one must be given the small one, not a black screen.
func TestAViewerGetsTheSmallPictureWhenTheOneItWantsIsNotSent(t *testing.T) {
	r, sub, got := oneViewer("h", "q")
	r.dispatch("q", mk(1, 100, keyPayload))
	if len(*got) != 1 || sub.sel.currentLayer() != "q" {
		t.Fatalf("want the q keyframe forwarded, got %d packets, current %q", len(*got), sub.sel.currentLayer())
	}
}

func TestTheViewerReturnsToItsLayerWhenItIsSentAndLeavesItAgainWhenItStops(t *testing.T) {
	r, sub, got := oneViewer("h", "q", "h")
	r.dispatch("h", mk(1, 100, keyPayload))
	r.dispatch("q", mk(50, 100, keyPayload))
	if len(*got) != 1 || sub.sel.currentLayer() != "h" {
		t.Fatalf("q must not replace a target that is being sent: %d packets, current %q", len(*got), sub.sel.currentLayer())
	}

	r.layers["h"].lastPacket.Store(time.Now().Add(-2 * layerSilent).UnixNano())
	r.dispatch("q", mk(51, 103, keyPayload))
	if sub.sel.currentLayer() != "q" {
		t.Fatalf("a target that stopped must be replaced by q, current %q", sub.sel.currentLayer())
	}

	r.dispatch("h", mk(2, 200, keyPayload))
	if sub.sel.currentLayer() != "h" || sub.sel.targetLayer() != "h" {
		t.Fatalf("must go back to h, current %q target %q", sub.sel.currentLayer(), sub.sel.targetLayer())
	}
}

func TestTheStandInIsTheNearestSmallerLayerBeforeAnyLargerOne(t *testing.T) {
	for _, c := range []struct {
		target  string
		sending [3]bool
		want    string
	}{
		{"f", [3]bool{true, true, false}, "h"},
		{"h", [3]bool{true, false, true}, "q"},
		{"q", [3]bool{false, true, true}, "h"},
		{"h", [3]bool{true, true, true}, ""},
		{"h", [3]bool{}, ""},
	} {
		if got := standIn(c.target, c.sending); got != c.want {
			t.Errorf("standIn(%q, %v) = %q, want %q", c.target, c.sending, got, c.want)
		}
	}
}

func TestAPublisherReconnectingWhileAViewerWaitsForAKeyframeDoesNotDeadlock(t *testing.T) {
	r, sub, _ := oneViewer("h")
	inside := make(chan struct{})
	sub.sel.askKeyframe = func(rid string) {
		close(inside)
		time.Sleep(100 * time.Millisecond) // long enough for newPublisher to be waiting
		r.askKeyframe(rid, kfSelector, "test")
	}
	done := make(chan struct{}, 2)
	go func() { sub.sel.handle("h", mk(1, 100, deltaPayload)); done <- struct{}{} }()
	<-inside
	go func() { r.newPublisher(); done <- struct{}{} }()
	for range 2 {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("deadlock between a keyframe request and a publisher reconnecting")
		}
	}
}

func setFPS(l *simLayer, fps float64, now time.Time) {
	l.fpsBits.Store(math.Float64bits(fps))
	l.lastPacket.Store(now.UnixNano())
}

// A browser with a weak uplink may not switch the biggest picture off but let a few frames of it through. A viewer
// kept on it sees a frozen picture, although packets keep arriving.
func TestAViewerIsMovedOffALayerThatOnlyTricklesAndBackWhenItKeepsUp(t *testing.T) {
	r, sub, _ := oneViewer("f", "q", "h", "f")
	now := time.Now()
	setFPS(r.layers["q"], 30, now)
	setFPS(r.layers["h"], 30, now)
	setFPS(r.layers["f"], 30, now)
	r.dispatch("f", mk(1, 100, keyPayload))
	if sub.sel.currentLayer() != "f" {
		t.Fatalf("a healthy f must be shown, current %q", sub.sel.currentLayer())
	}

	setFPS(r.layers["f"], 2, now)
	r.judge(r.layers["f"], now)
	r.dispatch("h", mk(10, 200, keyPayload))
	if sub.sel.currentLayer() != "h" {
		t.Fatalf("f is starved: the viewer must be moved to h, current %q", sub.sel.currentLayer())
	}

	// Back at full rate: not at once, only after it has kept up for starvedRecover.
	setFPS(r.layers["f"], 30, now)
	r.judge(r.layers["f"], now)
	r.dispatch("f", mk(2, 300, keyPayload))
	if sub.sel.currentLayer() != "h" {
		t.Fatalf("one good reading must not bring the viewer back, current %q", sub.sel.currentLayer())
	}
	later := now.Add(starvedRecover)
	r.judge(r.layers["f"], later)
	r.dispatch("f", mk(3, 400, keyPayload))
	if sub.sel.currentLayer() != "f" {
		t.Fatalf("f kept up: the viewer must return, current %q", sub.sel.currentLayer())
	}
}

func TestNothingIsStarvedWhenTheCameraItselfIsSlow(t *testing.T) {
	r, _, _ := oneViewer("f", "q", "h", "f")
	now := time.Now()
	for _, rid := range []string{"q", "h"} {
		setFPS(r.layers[rid], 8, now)
	}
	setFPS(r.layers["f"], 2, now)
	r.judge(r.layers["f"], now)
	if r.layers["f"].starved.Load() {
		t.Fatal("with the best layer at 8 fps nothing can be told: f must not be starved")
	}
}

func TestFramesAreCountedPerWindow(t *testing.T) {
	var l simLayer
	start := time.Now()
	for i := range 30 {
		if l.countFrame(true, start.Add(time.Duration(i)*30*time.Millisecond)) {
			t.Fatalf("window completed too early at packet %d", i)
		}
	}
	if !l.countFrame(false, start.Add(frameWindow)) {
		t.Fatal("window must complete after frameWindow")
	}
	if got := l.fps(); math.Abs(got-30) > 0.5 {
		t.Fatalf("fps = %.1f, want about 30", got)
	}
}

// T-MEDIA-07: a browser pads a layer it has stopped sending; padding must not make that layer count as live.
func TestPaddingAloneDoesNotMakeALayerLive(t *testing.T) {
	r, sub, got := oneViewer("f", "h", "f")
	r.dispatch("f", mk(1, 100, nil))
	r.dispatch("h", mk(1, 100, keyPayload))
	if len(*got) != 1 || sub.sel.currentLayer() != "h" {
		t.Fatalf("f sends only padding, so h stands in: %d packets, current %q", len(*got), sub.sel.currentLayer())
	}
}
