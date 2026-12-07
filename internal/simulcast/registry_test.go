package simulcast

import "testing"

func TestRecordRateSmoothsAndResetsOnNewPublisher(t *testing.T) {
	r := &simRegistry{layers: map[string]*simLayer{}, subs: map[string]*simSub{}, rates: map[string]float64{}}
	r.recordRate("f", 1000)
	r.recordRate("f", 2000)
	got := r.rateSnapshot()["f"]
	if got <= 1000 || got >= 2000 {
		t.Fatalf("second sample must move the average part of the way, got %v", got)
	}
	snap := r.rateSnapshot()
	snap["f"] = 0
	if r.rateSnapshot()["f"] == 0 {
		t.Fatal("the snapshot must be a copy")
	}
	r.newPublisher()
	if len(r.rateSnapshot()) != 0 {
		t.Fatal("a new publisher must start with no measured rates")
	}
}
