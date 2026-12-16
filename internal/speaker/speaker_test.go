package speaker

import (
	"testing"
	"time"
)

// run plays `talk` (name to level, per 20 ms step) for d and returns the last answer.
func run(det *Detector, start *time.Time, d time.Duration, talk map[string]uint8) (dominant string, active []string) {
	for end := start.Add(d); start.Before(end); *start = start.Add(20 * time.Millisecond) {
		for name, level := range talk {
			det.Heard(name, level, true, *start)
		}
		if start.UnixMilli()%100 == 0 {
			dominant, active, _ = det.Tick(*start, []string{"a", "b", "c"})
		}
	}
	return dominant, active
}

// T-SPK-01: the vectors of docs/group-call/07 section 3 that matter most.
func TestWhoIsSpeaking(t *testing.T) {
	det, now := &Detector{}, time.UnixMilli(1_000_000)
	if dom, _ := run(det, &now, 300*time.Millisecond, map[string]uint8{"a": 30}); dom != "" {
		t.Fatalf("a cough named %q", dom)
	}
	run(det, &now, 3*time.Second, nil)
	if dom, active := run(det, &now, time.Second, map[string]uint8{"a": 30}); dom != "a" || len(active) != 1 {
		t.Fatalf("after 1 s of a: dominant %q active %v", dom, active)
	}
	// b joins in, louder: the floor is held for 2 s, then b takes over
	both := map[string]uint8{"a": 30, "b": 20}
	if dom, _ := run(det, &now, 500*time.Millisecond, both); dom != "a" {
		t.Fatalf("switched too soon to %q", dom)
	}
	if dom, active := run(det, &now, 3*time.Second, both); dom != "b" || len(active) != 2 {
		t.Fatalf("after 3.5 s of both: dominant %q active %v", dom, active)
	}
	if dom, active := run(det, &now, 3*time.Second, map[string]uint8{"a": 127, "b": 90}); dom != "" || len(active) != 0 {
		t.Fatalf("silence and noise: dominant %q active %v", dom, active)
	}
}
