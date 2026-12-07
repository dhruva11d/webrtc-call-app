package adapt

import (
	"testing"
	"time"
)

func feedBWE(a *BWEAdapter, est float64, secs int, t0 time.Time, from int) (string, int) {
	for i := 0; i < secs; i++ {
		if l, ch := a.Observe(est, nil, t0.Add(time.Duration(from+i)*time.Second)); ch {
			return l, from + i
		}
	}
	return "", -1
}

func TestFittingLayerUsesHeadroom(t *testing.T) {
	cases := map[float64]int{100: 0, 200: 0, 600: 1, 800: 1, 1800: 2, 5000: 2}
	for est, want := range cases {
		if got := fittingLayer(est, nil); got != want {
			t.Errorf("estimate %.0f: want index %d, got %d", est, want, got)
		}
	}
}

func TestMeasuredRateOverridesTheAssumedNeed(t *testing.T) {
	measured := map[string]float64{"q": 150, "h": 500, "f": 16000}
	cases := map[float64]int{2440: 1, 17000: 1, 19000: 2, 30000: 2}
	for est, want := range cases {
		if got := fittingLayer(est, measured); got != want {
			t.Errorf("estimate %.0f with f measured at 16000: want index %d, got %d", est, want, got)
		}
	}
}

func TestMeasuredRateBelowTheFloorIsIgnored(t *testing.T) {
	if got := fittingLayer(1800, map[string]float64{"f": 200}); got != 2 {
		t.Fatalf("a tiny measured rate must not lower the floor, got index %d", got)
	}
}

func TestDropsToTheFittingLayerAfterTwoLowReadingsWhenTheViewerReportsLoss(t *testing.T) {
	a := NewBWEAdapter("f")
	t0 := time.Now()
	for i := 10; i < 15; i++ {
		if l, ch := a.ObserveWithLoss(300, nil, 8, t0.Add(time.Duration(i)*time.Second)); ch {
			if l != "q" || i != 11 {
				t.Fatalf("want q after two lossy readings, got %q at %d", l, i)
			}
			return
		}
	}
	t.Fatal("no step down despite 8% reported loss")
}

func TestLowEstimateWithoutLossNeedsManyReadingsBeforeStepDown(t *testing.T) {
	a := NewBWEAdapter("f")
	t0 := time.Now()
	l, at := feedBWE(a, 300, 20, t0, 10)
	if l != "q" || at != 10+bweDownQuiet-1 {
		t.Fatalf("want q after %d quiet low readings, got %q at %d", bweDownQuiet, l, at)
	}
}

func TestShortEstimateDipWithoutLossDoesNotMoveTheViewer(t *testing.T) {
	a := NewBWEAdapter("h")
	measured := map[string]float64{"q": 150, "h": 340}
	t0 := time.Now()
	for i := 0; i < 40; i++ {
		est := 900.0
		if i%12 >= 4 && i%12 < 8 { // a 4 s dip below what h needs, as the PC experiment shows
			est = 250
		}
		if l, ch := a.Observe(est, measured, t0.Add(time.Duration(i)*time.Second)); ch && l == "q" {
			t.Fatalf("a 4 s estimate dip with no loss must not step down (at %ds)", i)
		}
	}
}

func TestStepsUpOneLayerAfterSustainedHeadroom(t *testing.T) {
	a := NewBWEAdapter("q")
	t0 := time.Now()
	if l, _ := feedBWE(a, 5000, 4, t0, 20); l != "" {
		t.Fatalf("four good readings are not enough, got %q", l)
	}
	if l, _ := feedBWE(a, 5000, 20, t0, 24); l != "h" {
		t.Fatalf("want one step up to h, got %q", l)
	}
}

func TestFailedProbeLengthensTheWait(t *testing.T) {
	a := NewBWEAdapter("h")
	t0 := time.Now()
	_, at := feedBWE(a, 5000, 30, t0, 20)
	if at < 0 {
		t.Fatal("expected a step up")
	}
	if _, at2 := feedBWE(a, 300, 10, t0, at+1); at2 < 0 {
		t.Fatal("expected a step down")
	}
	if a.upWait <= baseUpWait {
		t.Fatalf("a failed probe must lengthen the wait, got %v", a.upWait)
	}
}

func TestStepsUpWhenEstimateIsPinnedAtTheReceivedRateCeiling(t *testing.T) {
	a := NewBWEAdapter("q")
	measured := map[string]float64{"q": 150}
	t0 := time.Now()
	var got string
	for i := 0; i < 40 && got == ""; i++ {
		got, _ = a.Observe(245, measured, t0.Add(time.Duration(i)*time.Second))
	}
	if got != "h" {
		t.Fatalf("estimate pinned at 1.6x the sent rate must trigger a trial step up, got %q", got)
	}
}

func TestNoTrialWhenEstimateIsNotPinned(t *testing.T) {
	a := NewBWEAdapter("q")
	measured := map[string]float64{"q": 150}
	t0 := time.Now()
	for i := 0; i < 120; i++ {
		if l, ch := a.Observe(160, measured, t0.Add(time.Duration(i)*time.Second)); ch {
			t.Fatalf("estimate barely above the sent rate means the link is full, got a move to %q", l)
		}
	}
}

func TestFailedTrialBacksOffAndDropsBack(t *testing.T) {
	a := NewBWEAdapter("q")
	measured := map[string]float64{"q": 150, "h": 500}
	t0 := time.Now()
	_, at := feedBWE2(a, 245, measured, 40, t0, 0)
	if at < 0 {
		t.Fatal("expected a trial step up")
	}
	if l, at2 := feedBWE2(a, 120, measured, 10, t0, at+1); l != "q" || at2 < 0 {
		t.Fatalf("a collapsing estimate must drop back to q, got %q", l)
	}
	if a.upWait <= baseUpWait {
		t.Fatalf("failed trial must lengthen the wait, got %v", a.upWait)
	}
}

func feedBWE2(a *BWEAdapter, est float64, measured map[string]float64, secs int, t0 time.Time, from int) (string, int) {
	for i := 0; i < secs; i++ {
		if l, ch := a.Observe(est, measured, t0.Add(time.Duration(from+i)*time.Second)); ch {
			return l, from + i
		}
	}
	return "", -1
}

// Phone logs from 2026-12-02: with the 180p layer sent at 140-180 kbps the estimate sat at 270-300 kbps
// (1.8-2.0x) on a 5 ms Wi-Fi link and the viewer never left 180p.
func TestStepsUpWhenEstimateIsTwiceTheSentRateOnTheLowestLayer(t *testing.T) {
	a := NewBWEAdapter("q")
	t0 := time.Now()
	est := []float64{274, 291, 300, 300, 270, 285, 295}
	rate := []float64{139, 152, 163, 180, 150, 152, 160}
	var got string
	for i := 0; i < 60 && got == ""; i++ {
		got, _ = a.Observe(est[i%len(est)], map[string]float64{"q": rate[i%len(rate)]}, t0.Add(time.Duration(i)*time.Second))
	}
	if got != "h" {
		t.Fatalf("an estimate at 1.8-2.0x the sent rate is still limited by the sender and must trigger a trial, got %q", got)
	}
}

func TestEstimateFarAboveTheSentRateIsNotTreatedAsPinned(t *testing.T) {
	a := NewBWEAdapter("q")
	if a.appLimited(400, map[string]float64{"q": 150}) {
		t.Fatal("2.7x the sent rate is real headroom for the normal path, not the sender's ceiling")
	}
}

// PC experiment 2026-12-02: after a step-up the estimate snaps to about 1.5x the rate being sent
// (1160 kbps with h at 340 and f at 750), below the layer floor, so a working layer was dropped every cycle.
func TestKeepsAWorkingLayerWhoseMeasuredRateIsBelowItsFloor(t *testing.T) {
	a := NewBWEAdapter("h")
	measured := map[string]float64{"q": 150, "h": 340, "f": 750}
	t0 := time.Now()
	for i := 0; i < 60; i++ {
		if l, ch := a.Observe(510, measured, t0.Add(time.Duration(i)*time.Second)); ch && l != "f" {
			t.Fatalf("h is delivered at 340 kbps with an estimate of 510, it must not step down (got %q at %ds)", l, i)
		}
	}
}

func TestStillStepsDownWhenTheEstimateFallsBelowTheMeasuredRate(t *testing.T) {
	a := NewBWEAdapter("h")
	measured := map[string]float64{"q": 150, "h": 340}
	t0 := time.Now()
	if l, at := feedBWE2(a, 250, measured, 10, t0, 0); l != "q" || at < 0 {
		t.Fatalf("an estimate below the delivered rate means the link cannot carry it, got %q", l)
	}
}
