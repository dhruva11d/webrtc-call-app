package alloc

import (
	"slices"
	"testing"
	"time"
)

// T-ALLOC-01: the table of docs/group-call/07 section 5. main x3, grid x3, voices 150 kbps.
func TestAllocate(t *testing.T) {
	tiles := make([]Tile, 6)
	for i := range tiles {
		tiles[i] = Tile{Want: 0, Sending: [3]bool{true, true, true}}
		if i < 3 {
			tiles[i].Want = 1
		}
	}
	budget := func(estimate float64) float64 { return 0.85*estimate - 150 }
	for _, c := range []struct {
		estimate float64
		want     []int
	}{
		{3000, []int{1, 1, 1, 0, 0, 0}},
		{800, []int{0, 0, 0, None, None, None}},
		{200, []int{None, None, None, None, None, None}},
	} {
		if got := Allocate(budget(c.estimate), tiles); !slices.Equal(got, c.want) {
			t.Errorf("%v kbps: %v, want %v", c.estimate, got, c.want)
		}
	}
	tiles[1].Sending[1] = false
	if got, want := Allocate(budget(3000), tiles), []int{1, 0, 1, 0, 0, 0}; !slices.Equal(got, want) {
		t.Errorf("h of the second missing: %v, want %v", got, want)
	}
	pinned := []Tile{{Want: 2, Pinned: true, Sending: [3]bool{true, true, true}}, tiles[0], tiles[2]}
	if got, want := Allocate(budget(3000), pinned), []int{1, 1, 1}; !slices.Equal(got, want) {
		t.Errorf("pinned at 3000: %v, want %v", got, want)
	}
	if got, want := Allocate(budget(3200), pinned), []int{2, 1, 1}; !slices.Equal(got, want) {
		t.Errorf("pinned at 3200: %v, want %v", got, want)
	}
}

// T-ALLOC-02
func TestANoisyEstimateDoesNotFlap(t *testing.T) {
	s, now := Steady{Layer: 1}, time.Unix(1000, 0)
	changes, last := 0, 1
	for i := range 60 {
		choice := 1
		if i/2%2 == 0 { // two low readings, two good ones
			choice = 0
		}
		if got := s.Next(choice, false, now.Add(time.Duration(i)*time.Second)); got != last {
			changes, last = changes+1, got
		}
	}
	if changes != 0 {
		t.Fatalf("%d changes", changes)
	}
}
