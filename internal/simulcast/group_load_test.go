package simulcast

import (
	"fmt"
	"os"
	"testing"
	"time"
)

// T-MEDIA-05 and the running part of T-MEDIA-06: ten people, each sending three layers and voice and each receiving a
// downlink, with 5% of everything the server sends to them lost. G2_SOAK=60s makes the measured window longer.
func TestTenPeopleSeeAndHearEachOtherWithFivePercentLoss(t *testing.T) {
	window := 6 * time.Second
	if v := os.Getenv("G2_SOAK"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			t.Fatal(err)
		}
		window = d
	}
	s, room := newSFU(t), freshRoom(t)
	seats := map[string]int{}
	for i := 0; i < SlotCount; i++ {
		seats[fmt.Sprintf("p%d", i)] = i
	}
	SetSeats(room, 1, seats)
	var viewers []*viewer
	for i := 0; i < SlotCount; i++ {
		name := fmt.Sprintf("p%d", i)
		s.publish(room, name, byte('0'+i), false)
		viewers = append(viewers, s.watch(room, name))
	}
	everyLine := func(do func(v *viewer, me, k int)) {
		for me, v := range viewers {
			for k := 0; k < SlotCount; k++ {
				if k != me {
					do(v, me, k)
				}
			}
		}
	}
	waitFor(t, "every line to start", 20*time.Second, func() bool {
		started := 0
		everyLine(func(v *viewer, _, k int) {
			if v.videoCount(k) > 5 && v.voiceFrom(k, byte('0'+k)) > 5 {
				started++
			}
		})
		return started == SlotCount*(SlotCount-1)
	})
	for _, v := range viewers {
		rooms.findDown(v.id).shaper.Set(5, 0)
	}
	time.Sleep(time.Second)
	for _, v := range viewers {
		v.mu.Lock()
		for k := range v.voice {
			v.voice[k] = map[int]int{}
		}
		v.mu.Unlock()
	}

	time.Sleep(window - 2*time.Second)
	video := map[[2]int]int{}
	everyLine(func(v *viewer, me, k int) { video[[2]int{me, k}] = v.videoCount(k) })
	time.Sleep(2 * time.Second)
	everyLine(func(v *viewer, me, k int) {
		if v.videoCount(k) <= video[[2]int{me, k}] {
			t.Errorf("viewer %d: the picture of seat %d stopped", me, k)
		}
	})
	time.Sleep(500 * time.Millisecond) // late resends

	var expected, missing int
	everyLine(func(v *viewer, me, k int) {
		v.mu.Lock()
		defer v.mu.Unlock()
		lo, hi := 1<<30, 0
		for f := range v.voice[k] {
			if byte(f>>16) != byte('0'+k) {
				t.Errorf("viewer %d: seat %d carries somebody else's voice", me, k)
				return
			}
			lo, hi = min(lo, f&0xffff), max(hi, f&0xffff)
		}
		hi -= 25 // the newest half second may still be on its way
		got := 0
		for f := range v.voice[k] {
			if f&0xffff <= hi {
				got++
			}
		}
		span := hi - lo + 1
		if span < int(window.Seconds()*50*0.8) {
			t.Errorf("viewer %d, seat %d: only %d voice frames in %v", me, k, span, window)
			return
		}
		expected, missing = expected+span, missing+span-got
	})
	var dropped uint64
	for _, v := range viewers {
		dropped += rooms.findDown(v.id).shaper.Dropped()
	}
	share := float64(missing) / float64(max(expected, 1))
	t.Logf("%d packets dropped on purpose; %d of %d voice frames never arrived (%.3f%%) over %v", dropped, missing, expected, share*100, window)
	if dropped == 0 {
		t.Fatal("no loss was applied, the test proves nothing")
	}
	if share >= 0.01 {
		t.Errorf("voice missing %.2f%%, want under 1%%", share*100)
	}
}
