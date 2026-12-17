package simulcast

import (
	"fmt"
	"testing"
	"time"
)

// T-CHAOS-03, the loss half: a tenth of what the server sends to one person is lost. Nobody else may notice.
func TestOneBadLineDoesNotSpoilTheCallForTheOthers(t *testing.T) {
	const people = 4
	s, room := newSFU(t), freshRoom(t)
	seats := map[string]int{}
	for i := 0; i < people; i++ {
		seats[fmt.Sprintf("p%d", i)] = i
	}
	SetSeats(room, 1, seats)
	var viewers []*viewer
	for i := 0; i < people; i++ {
		name := fmt.Sprintf("p%d", i)
		s.publish(room, name, byte('0'+i), false)
		viewers = append(viewers, s.watch(room, name))
	}
	waitFor(t, "everybody to see and hear everybody", 20*time.Second, func() bool {
		for me, v := range viewers {
			for k := 0; k < people; k++ {
				if k != me && (v.videoCount(k) < 6 || v.voiceFrom(k, byte('0'+k)) < 6) {
					return false
				}
			}
		}
		return true
	})

	const bad = 0
	line := rooms.findDown(viewers[bad].id).shaper
	line.Set(10, 0)
	for _, v := range viewers {
		v.mu.Lock()
		for k := range v.voice {
			v.voice[k] = map[int]int{}
		}
		v.mu.Unlock()
	}
	time.Sleep(8 * time.Second)
	video := map[[2]int]int{}
	for me, v := range viewers {
		for k := 0; k < people; k++ {
			if k != me {
				video[[2]int{me, k}] = v.videoCount(k)
			}
		}
	}
	time.Sleep(2 * time.Second)

	if line.Dropped() == 0 {
		t.Fatal("no loss was applied, the test proves nothing")
	}
	for me, v := range viewers {
		for k := 0; k < people; k++ {
			if k == me || me == bad {
				continue
			}
			if v.videoCount(k) <= video[[2]int{me, k}] {
				t.Errorf("viewer %d, on a good line: the picture of seat %d stopped", me, k)
			}
			v.mu.Lock()
			lo, hi, got := 1<<30, 0, 0
			for f := range v.voice[k] {
				lo, hi = min(lo, f&0xffff), max(hi, f&0xffff)
			}
			hi -= 25 // the newest half second may still be on its way
			for f := range v.voice[k] {
				if f&0xffff <= hi {
					got++
				}
			}
			v.mu.Unlock()
			span := hi - lo + 1
			if span < 250 {
				t.Errorf("viewer %d, on a good line: only %d voice frames from seat %d in 10 s", me, span, k)
			} else if missing := span - got; missing*100 > span {
				t.Errorf("viewer %d, on a good line: %d of %d voice frames from seat %d are missing", me, missing, span, k)
			}
		}
		if me != bad {
			if d := rooms.findDown(v.id).shaper.Dropped(); d != 0 {
				t.Errorf("viewer %d: %d packets were dropped on a line nobody touched", me, d)
			}
		}
	}
}

// T-CHAOS-02, the server's half: a person whose connection is replaced (Wi-Fi to mobile) publishes again, and their new
// connection numbers its packets from somewhere else. The others must go on hearing and seeing them at once.
func TestSomeoneWhoPublishesAgainIsHeardAndSeenAtOnce(t *testing.T) {
	s, room := newSFU(t), freshRoom(t)
	SetSeats(room, 1, map[string]int{"p0": 0, "p1": 1})
	first := s.publish(room, "p0", '0', false)
	v := s.watch(room, "p1")
	waitFor(t, "six seconds of the first connection's voice", 30*time.Second, func() bool {
		return v.voiceFrom(0, '0') >= 300 && v.videoCount(0) > 0
	})

	first.close()
	s.publish(room, "p0", '7', false)
	waitFor(t, "voice from the new connection", 3*time.Second, func() bool { return v.voiceFrom(0, '7') >= 20 })
	waitFor(t, "a picture from the new connection", 5*time.Second, func() bool { return v.count(0, '7', 0) > 0 })
}
