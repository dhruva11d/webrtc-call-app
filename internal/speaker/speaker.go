// Package speaker decides who is speaking in a group call from the audio level on each voice packet
// (docs/group-call/07 section 3). It has no clock of its own: time is an argument.
package speaker

import (
	"slices"
	"time"
)

const (
	loudest   = 60 // a level (dBov below full scale, 0 is loudest) up to this counts as speech
	window    = 500 * time.Millisecond
	levelSpan = 2 * time.Second
	frames    = 25 // voice packets in a window; missing ones count as silence
	shareOn   = 0.4
	shareOff  = 0.2
	enter     = 500 * time.Millisecond
	hold      = 2 * time.Second
	release   = 1500 * time.Millisecond
)

type frame struct {
	at     time.Time
	level  uint8
	voiced bool
}

type person struct {
	heard      []frame
	active     bool
	lastActive time.Time
}

// Detector is the state of one call. It is not safe for concurrent use.
type Detector struct {
	people         map[string]*person
	dominant       string
	dominantSince  time.Time
	candidate      string
	candidateSince time.Time
	lastActive     []string
	lastDominant   string
}

// Heard notes one voice packet. voice is the sender's own voice activity flag.
func (d *Detector) Heard(name string, level uint8, voice bool, now time.Time) {
	if d.people == nil {
		d.people = map[string]*person{}
	}
	p := d.people[name]
	if p == nil {
		p = &person{}
		d.people[name] = p
	}
	p.heard = append(p.heard, frame{now, level, voice && level <= loudest})
}

// Tick looks at the last window. order is everybody in the call, lowest seat first: people not in it are forgotten.
// changed is true when the dominant speaker or the set of people speaking differs from the last tick.
func (d *Detector) Tick(now time.Time, order []string) (dominant string, active []string, changed bool) {
	for name := range d.people {
		if !slices.Contains(order, name) {
			delete(d.people, name)
		}
	}
	best, bestLevel := "", 0.0
	for _, name := range order {
		p := d.people[name]
		if p == nil {
			continue
		}
		p.heard = slices.DeleteFunc(p.heard, func(f frame) bool { return now.Sub(f.at) >= levelSpan })
		voiced, sum, n := 0, 0, 0
		for _, f := range p.heard {
			if !f.voiced {
				continue
			}
			sum += 127 - int(f.level)
			n++
			if now.Sub(f.at) < window {
				voiced++
			}
		}
		share := float64(voiced) / frames
		p.active = share >= shareOn || p.active && share >= shareOff
		if !p.active {
			continue
		}
		p.lastActive = now
		active = append(active, name)
		level := float64(sum) / float64(n)
		if level > bestLevel || level == bestLevel && name == d.dominant {
			best, bestLevel = name, level
		}
	}

	if best == "" || best == d.dominant {
		d.candidate = ""
	} else if best != d.candidate {
		d.candidate, d.candidateSince = best, now
	}
	if d.candidate != "" && now.Sub(d.candidateSince) >= enter && (d.dominant == "" || now.Sub(d.dominantSince) >= hold) {
		d.dominant, d.dominantSince, d.candidate = d.candidate, now, ""
	}
	if d.dominant != "" {
		p := d.people[d.dominant]
		if p == nil || !p.active && now.Sub(p.lastActive) >= release {
			d.dominant = ""
		}
	}

	changed = d.dominant != d.lastDominant || !slices.Equal(active, d.lastActive)
	d.lastDominant, d.lastActive = d.dominant, active
	return d.dominant, active, changed
}
