package events

import (
	"context"
	"log"
	"time"

	"call-app/internal/calls"
)

// Sweeper ends calls whose deadline has passed and tells both people. The deadlines are in the
// database, so a restarted server finds them all on its first sweep.
type Sweeper struct {
	Calls  *calls.Store
	Notify Notifier
	Rooms  RoomCloser    // optional: closes the media room of each call it ends
	Push   Pusher        // optional: stops the callee's phone ringing for a missed call
	Every  time.Duration // between sweeps; 1 s by default, so a ring ends within about a second of 45 s
}

// Sweep runs once and returns how many calls it ended.
func (s *Sweeper) Sweep(ctx context.Context) (int, error) {
	ended, err := s.Calls.ExpireDue(ctx)
	if err != nil {
		return 0, err
	}
	for _, c := range ended {
		s.Notify.Send(c.CallerID, stateOf(c, ""))
		s.Notify.Send(c.CalleeID, stateOf(c, ""))
		if c.EndReason == calls.ReasonMissed {
			stopRinging(ctx, s.Calls, s.Push, c)
		}
		if s.Rooms != nil && c.MediaRoom != "" {
			s.Rooms.CloseRoom(c.MediaRoom)
		}
	}
	return len(ended) + s.sweepGroups(ctx), nil
}

// sweepGroups applies the time rules of group calls and tells the people they changed. It returns how many calls changed.
// A failure is logged and does not stop the 1:1 sweep: the next sweep looks again.
func (s *Sweeper) sweepGroups(ctx context.Context) int {
	n, ok := s.Notify.(GroupNotifier)
	if !ok {
		return 0
	}
	changes, err := s.Calls.ExpireGroups(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("events: group sweep failed: %v", err)
		}
		return 0
	}
	t := tell{Calls: s.Calls, N: n, Rooms: s.Rooms, Push: s.Push}
	for _, c := range changes {
		t.changed(ctx, c.GroupCall, c.Told, "")
	}
	return len(changes)
}

// Run sweeps at once, so a restart settles everything that expired while the server was down, then
// keeps sweeping until ctx ends. Old request ids are forgotten about once an hour.
func (s *Sweeper) Run(ctx context.Context) {
	every := s.Every
	if every <= 0 {
		every = time.Second
	}
	tick, purge := time.NewTicker(every), time.NewTicker(time.Hour)
	defer tick.Stop()
	defer purge.Stop()
	for {
		sweepCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		if n, err := s.Sweep(sweepCtx); err != nil && ctx.Err() == nil {
			log.Printf("events: sweep failed: %v", err)
		} else if n > 0 {
			log.Printf("events: ended %d overdue call(s)", n)
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-purge.C:
			if _, err := s.Calls.PurgeRequests(ctx); err != nil && ctx.Err() == nil {
				log.Printf("events: purge failed: %v", err)
			}
		case <-tick.C:
		}
	}
}
