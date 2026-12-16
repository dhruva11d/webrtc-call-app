package simulcast

import (
	"maps"
	"slices"
	"time"

	"call-app/internal/alloc"
	"call-app/internal/netpath"
)

// What a group room does on its own, ten times a second: who is speaking, what each viewer's line can carry, and
// which layers each publisher needs to send at all (docs/group-call/07 sections 3 and 5).

const (
	tickEvery    = 100 * time.Millisecond
	speakingGap  = 200 * time.Millisecond
	layerKept    = 5 * time.Second  // a layer nobody wants is still asked for this long
	needRepeated = 10 * time.Second // the need is said again, so a publisher that reconnected learns it
	probeKbps    = 400              // tried on top of what is sent while the line shows room
)

type groupEvents struct {
	speaking func(room, dominant string, active []string)
	layers   func(room, name string, need []string)
}

// OnGroupEvents is told who is speaking and which layers a publisher should send. Neither function may block.
func OnGroupEvents(speaking func(room, dominant string, active []string), layers func(room, name string, need []string)) {
	rooms.mu.Lock()
	rooms.events = groupEvents{speaking, layers}
	rooms.mu.Unlock()
}

type needState struct {
	wanted [3]time.Time // when each layer was last wanted
	told   []string
	toldAt time.Time
}

// heard notes one voice packet of a person in a group room.
func (rs *roomSet) heard(room, name string, level uint8, voice bool, now time.Time) {
	rs.mu.Lock()
	g := rs.groups[room]
	rs.mu.Unlock()
	if g == nil {
		return
	}
	g.dmu.Lock()
	g.det.Heard(name, level, voice, now)
	g.dmu.Unlock()
}

func (rs *roomSet) speaking(room string) (dominant string, talking []string) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if g := rs.groups[room]; g != nil {
		return g.dominant, g.talking
	}
	return "", nil
}

func (rs *roomSet) runGroups() {
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	for n := 1; ; n++ {
		now := <-t.C
		rs.mu.Lock()
		if len(rs.groups) == 0 {
			rs.ticking = false
			rs.mu.Unlock()
			return
		}
		names := slices.Collect(maps.Keys(rs.groups))
		rs.mu.Unlock()
		for _, room := range names {
			rs.tickRoom(room, now, n%10 == 0)
		}
	}
}

func (rs *roomSet) tickRoom(room string, now time.Time, second bool) {
	rs.mu.Lock()
	g := rs.groups[room]
	if g == nil || len(g.seats) == 0 {
		rs.mu.Unlock()
		return
	}
	seats := maps.Clone(g.seats)
	downs := maps.Clone(g.downs)
	events := rs.events
	rs.mu.Unlock()

	order := slices.SortedFunc(maps.Keys(seats), func(a, b string) int { return seats[a] - seats[b] })
	g.dmu.Lock()
	dominant, active, changed := g.det.Tick(now, order)
	g.dmu.Unlock()

	rs.mu.Lock()
	newDominant := dominant != g.dominant
	g.dominant, g.talking = dominant, active
	rs.mu.Unlock()
	g.untold = g.untold || changed
	if g.untold && now.Sub(g.spokeAt) >= speakingGap && events.speaking != nil {
		g.untold, g.spokeAt = false, now
		events.speaking(room, dominant, active)
	}

	if newDominant || second {
		for _, d := range downs {
			d.mu.Lock()
			d.allocate(now, newDominant)
			d.mu.Unlock()
		}
	}
	if second && events.layers != nil {
		for name, seat := range seats {
			if need, tell := g.need(name, seat, len(seats), downs, now); tell {
				events.layers(room, name, need)
			}
		}
	}
}

// need is the layers name should send: the largest any viewer wants, held a while after nobody does. A viewer whose
// downlink is not there yet counts as wanting the small one, and with no viewer at all nothing is switched off.
func (g *groupRoom) need(name string, seat, people int, downs map[string]*downlink, now time.Time) ([]string, bool) {
	level, viewers := alloc.None, 0
	for viewer, d := range downs {
		if viewer == name {
			continue
		}
		viewers++
		d.mu.Lock()
		level = max(level, d.wanted(seat))
		d.mu.Unlock()
	}
	switch {
	case viewers == 0:
		level = 2
	case viewers < people-1:
		level = max(level, 0)
	}
	if g.needs == nil {
		g.needs = map[string]*needState{}
	}
	s := g.needs[name]
	if s == nil {
		s = &needState{}
		g.needs[name] = s
	}
	for i := 0; i <= level; i++ {
		s.wanted[i] = now
	}
	top := alloc.None
	for i, at := range s.wanted {
		if now.Sub(at) < layerKept {
			top = i
		}
	}
	need := append([]string{}, layersBySize[:top+1]...)
	if slices.Equal(need, s.told) && !s.toldAt.IsZero() && now.Sub(s.toldAt) < needRepeated {
		return nil, false
	}
	s.told, s.toldAt = need, now
	return need, true
}

func (r *simRegistry) sending(now time.Time) (sending [3]bool, kbps [3]float64) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for i, id := range layersBySize {
		if l := r.layers[id]; l != nil {
			sending[i] = now.UnixNano()-l.lastPacket.Load() < int64(layerSilent) && !l.starved.Load()
			kbps[i] = r.rates[id]
		}
	}
	return sending, kbps
}

func layerName(i int) string {
	if i == alloc.None {
		return layerOff
	}
	return layersBySize[i]
}

// allocate chooses the layer of every slot for what this viewer's line can carry. force applies the choice at once,
// after the viewer or the speaker changed. The caller holds d.mu.
func (d *downlink) allocate(now time.Time, force bool) {
	if d.closed {
		return
	}
	dominant, talking := d.rooms.speaking(d.room)
	var tiles []alloc.Tile
	var seats []int
	voice := 0.0
	for k, slot := range d.slots {
		if slot == nil || slot.source == "" || slot.sub == nil {
			continue
		}
		if slices.Contains(talking, slot.source) {
			voice += alloc.TalkingKbps
		} else {
			voice += alloc.SilentKbps
		}
		t := alloc.Tile{Want: d.wanted(k), Pinned: d.pinned[k], Dominant: slot.source == dominant}
		t.Sending, t.Kbps = slot.sub.reg.sending(now)
		tiles = append(tiles, t)
		seats = append(seats, k)
	}
	estimate := d.estimate()
	if d.tcp {
		estimate *= netpath.TCPShare
	}
	current := make([]int, len(tiles))
	sent := voice
	for i, k := range seats {
		current[i] = d.steady[k].Layer
		if current[i] != alloc.None {
			sent += tiles[i].Kbps[current[i]]
		}
	}
	budget := 0.85*estimate - voice
	// The estimate cannot grow far past what is sent: while the line shows room, try one step more.
	if estimate >= 1.2*sent {
		budget = max(budget, alloc.Cost(tiles, current)+probeKbps)
	}
	for i, layer := range alloc.Allocate(budget, tiles) {
		k := seats[i]
		d.setLayer(k, d.steady[k].Next(layer, force, now))
	}
}

func (d *downlink) setLayer(k, layer int) {
	d.target[k] = layerName(layer)
	if slot := d.slots[k]; slot != nil && slot.sub != nil {
		slot.sub.sel.setTarget(d.target[k])
	}
}
