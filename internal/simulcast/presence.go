package simulcast

import (
	"context"
	"time"

	"github.com/pion/webrtc/v4"
)

// PresenceFunc is told when a publisher's media starts (up) or stops. It must not block.
type PresenceFunc func(room, user string, up bool)

// DefaultSilence is how long a publisher may send nothing before it counts as gone. Any packet counts,
// audio included, so a phone that turned its camera off is still present.
const DefaultSilence = 3 * time.Second

// StartPresence reports every change of presence to report until ctx ends. A publisher is present while
// its current connection sends packets, and gone as soon as that connection closes or goes silent.
func StartPresence(ctx context.Context, silence time.Duration, report PresenceFunc) {
	rooms.mu.Lock()
	rooms.report = report
	rooms.mu.Unlock()
	go func() {
		tick := time.NewTicker(500 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-tick.C:
				rooms.scan(now, silence)
			}
		}
	}()
}

func (rs *roomSet) emit(room, user string, up bool) {
	rs.mu.Lock()
	report := rs.report
	rs.mu.Unlock()
	if report != nil {
		report(room, user, up)
	}
}

func (rs *roomSet) scan(now time.Time, silence time.Duration) {
	rs.mu.Lock()
	regs := make([]*simRegistry, 0, len(rs.regs))
	for _, r := range rs.regs {
		if r.claimed {
			regs = append(regs, r)
		}
	}
	rs.mu.Unlock()
	for _, r := range regs {
		if changed, up := r.checkPresence(now, silence); changed {
			rs.emit(r.room, r.user, up)
		}
	}
}

// touch notes a packet from the current publisher.
func (r *simRegistry) touch() { r.lastRTP.Store(time.Now().UnixNano()) }

// startPublisher makes pc the publisher of this name. Packets from an older connection no longer count:
// nothing counts until pc itself sends one.
func (r *simRegistry) startPublisher(pc *webrtc.PeerConnection) {
	r.newPublisher()
	r.mu.Lock()
	r.current = pc
	r.mu.Unlock()
	r.lastRTP.Store(0)
}

// checkPresence reports whether the publisher's presence changed since it was last reported.
func (r *simRegistry) checkPresence(now time.Time, silence time.Duration) (changed, up bool) {
	last := r.lastRTP.Load()
	r.mu.Lock()
	defer r.mu.Unlock()
	present := r.current != nil && last != 0 && now.Sub(time.Unix(0, last)) <= silence
	if present == r.live {
		return false, false
	}
	r.live = present
	return true, present
}

// publisherGone is called when a connection closes. It reports a change only if pc is the current
// publisher: an old connection closing after the phone reconnected must not make the person look gone.
func (r *simRegistry) publisherGone(pc *webrtc.PeerConnection) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current != pc {
		return false
	}
	r.current = nil
	was := r.live
	r.live = false
	return was
}

// CloseRoom ends every connection in a room and forgets it, so a finished call leaves nothing behind
// and frees the viewer UDP ports. It reports nothing to the presence handler.
func CloseRoom(room string) int { return rooms.closeRoom(room) }

func (rs *roomSet) closeRoom(room string) int {
	rs.mu.Lock()
	var regs []*simRegistry
	for key, r := range rs.regs {
		if r.room == room {
			regs = append(regs, r)
			delete(rs.regs, key)
		}
	}
	group := rs.groups[room]
	if group != nil {
		rs.shut(room)
	}
	rs.mu.Unlock()
	if group != nil {
		for _, d := range group.downs {
			d.close()
		}
	}

	var pcs []*webrtc.PeerConnection
	for _, r := range regs {
		r.mu.Lock()
		if r.current != nil {
			pcs = append(pcs, r.current) // a publisher that has sent no video has no layer yet
		}
		r.live, r.current = false, nil
		for _, l := range r.layers {
			if l.pc != nil {
				pcs = append(pcs, l.pc)
			}
		}
		for _, s := range r.subs {
			if s.pc != nil {
				pcs = append(pcs, s.pc)
			}
		}
		r.mu.Unlock()
	}
	for _, pc := range pcs {
		pc.Close()
	}
	return len(regs)
}
