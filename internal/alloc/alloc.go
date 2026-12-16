// Package alloc shares one viewer's line across the pictures they look at (docs/group-call/07 section 5).
package alloc

import (
	"slices"
	"time"
)

// None means no picture; 0, 1 and 2 are the layers q, h and f.
const None = -1

var floors = [3]float64{150, 500, 1500}

// Voice costs in kbps.
const (
	TalkingKbps = 42
	SilentKbps  = 4
)

type Tile struct {
	Want     int // the layer this tile would like: None when it is not shown
	Pinned   bool
	Dominant bool
	Sending  [3]bool
	Kbps     [3]float64 // measured rate of each layer
}

func (t Tile) cost(layer int) float64 {
	if layer == None {
		return 0
	}
	return max(floors[layer], t.Kbps[layer])
}

// smallest is the lowest layer being sent. With nothing sent yet it is q, so that room is kept for it.
func (t Tile) smallest() int {
	for i, ok := range t.Sending {
		if ok {
			return i
		}
	}
	return 0
}

// Cost is what the pictures of a choice take.
func Cost(tiles []Tile, layers []int) (sum float64) {
	for i, t := range tiles {
		sum += t.cost(layers[i])
	}
	return sum
}

// Allocate picks a layer per tile within budget kbps. tiles are in seat order.
func Allocate(budget float64, tiles []Tile) []int {
	out := make([]int, len(tiles))
	for i, t := range tiles {
		out[i] = None
		if t.Want != None {
			out[i] = t.smallest()
		}
	}
	// the order of importance: pinned or full, dominant, main, grid; then the lower seat
	rank := func(t Tile) int {
		switch {
		case t.Pinned || t.Want == 2:
			return 0
		case t.Dominant:
			return 1
		case t.Want == 1:
			return 2
		}
		return 3
	}
	order := make([]int, len(tiles))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return rank(tiles[a]) - rank(tiles[b]) })
	for j := len(order) - 1; j >= 0 && Cost(tiles, out) > budget; j-- {
		out[order[j]] = None
	}
	// one step for everybody before a second step for anybody
	for step := 1; step <= 2; step++ {
		for _, i := range order {
			t := tiles[i]
			if out[i] == None || out[i] >= step || t.Want < step || !t.Sending[step] {
				continue
			}
			if Cost(tiles, out)-t.cost(out[i])+t.cost(step) <= budget {
				out[i] = step
			}
		}
	}
	return out
}

const (
	downAfter = 4
	upAfter   = 3
	upWait    = 10 * time.Second
)

// Steady keeps one tile from flapping: an estimate has to say the same for a few readings, and a step down is not
// undone for a while.
type Steady struct {
	Layer     int
	low, high int
	lastDown  time.Time
}

// Next takes the allocator's latest choice. force applies it at once: the person asked for something else.
func (s *Steady) Next(choice int, force bool, now time.Time) int {
	switch {
	case force:
		s.Layer, s.low, s.high = choice, 0, 0
	case choice < s.Layer:
		s.low, s.high = s.low+1, 0
		if s.low >= downAfter {
			s.Layer, s.low, s.lastDown = choice, 0, now
		}
	case choice > s.Layer:
		s.high, s.low = s.high+1, 0
		if s.high >= upAfter && now.Sub(s.lastDown) >= upWait {
			s.Layer, s.high = choice, 0
		}
	default:
		s.low, s.high = 0, 0
	}
	return s.Layer
}
