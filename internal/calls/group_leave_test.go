package calls

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func hostOf(t *testing.T, pool *pgxpool.Pool, callID string) string {
	t.Helper()
	var h string
	if err := pool.QueryRow(context.Background(), "SELECT host_id FROM calls WHERE id = $1", callID).Scan(&h); err != nil {
		t.Fatal(err)
	}
	return h
}

// joinedAgo sets when a person joined, so the order of joining is exact whatever the clock does.
func joinedAgo(t *testing.T, pool *pgxpool.Pool, callID, userID string, seconds int) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		"UPDATE call_participants SET joined_at = now() - $3 * interval '1 second' WHERE call_id = $1 AND user_id = $2", callID, userID, seconds); err != nil {
		t.Fatal(err)
	}
}

func lostAgo(t *testing.T, pool *pgxpool.Pool, callID, userID string, seconds int) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		"UPDATE call_participants SET lost_at = now() - $3 * interval '1 second' WHERE call_id = $1 AND user_id = $2", callID, userID, seconds); err != nil {
		t.Fatal(err)
	}
}

// accepted starts a group call and has the first n invitees accept, so those n and the host are joined.
func accepted(t *testing.T, s *Store, pool *pgxpool.Pool, prefix string, invitees, joined int) (GroupCall, string, []string) {
	t.Helper()
	host, others := crowd(t, pool, prefix, invitees)
	g := startGroup(t, s, host, others...)
	for _, u := range others[:joined] {
		if _, err := s.AcceptGroup(context.Background(), g.ID, u); err != nil {
			t.Fatal(err)
		}
	}
	return g, host, others
}

func TestLeavingFreesTheSeatAndThePersonAndRaisesTheVersionOnce(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	g, host, others := accepted(t, s, pool, "lv", 3, 2)
	before := version(t, pool, g.ID)

	got, err := s.Leave(ctx, g.ID, others[0])
	if err != nil || !got.Changed || got.Version != before+1 || got.MyStatus != "left" || got.MySeat != -1 || got.State != StateActive || got.HostID != host {
		t.Fatalf("%+v %v", got, err)
	}
	if busy, _ := s.hasOpenCall(ctx, others[0]); busy {
		t.Fatal("a person who left must be free")
	}
	if countEvents(t, pool, g.ID, "left") != 1 {
		t.Fatal("want one left event")
	}
	// the seat is given to the next person to join
	if a, err := s.AcceptGroup(ctx, g.ID, others[2]); err != nil || a.MySeat != 1 {
		t.Fatalf("%+v %v, want the freed seat 1", a, err)
	}
	// repeats and people who are not joined change nothing
	v := version(t, pool, g.ID)
	if again, err := s.Leave(ctx, g.ID, others[0]); err != nil || again.Changed || version(t, pool, g.ID) != v {
		t.Fatalf("repeat: %+v %v", again, err)
	}
	if _, err := s.Leave(ctx, g.ID, newUser(t, pool, "outsider")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stranger: %v", err)
	}
}

func TestAPersonWhoIsStillRingingCannotLeaveOnlyDecline(t *testing.T) {
	s, pool := setup(t)
	g, _, others := accepted(t, s, pool, "rg", 2, 1)
	got, err := s.Leave(context.Background(), g.ID, others[1])
	if err != nil || got.Changed || got.MyStatus != "invited" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestLeaveIsRefusedOnAOneToOneCallAndStrangersStillLearnNothing(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	anna, ben := pair(t, pool, "anna", "benn")
	c := live(t, s, anna, ben)
	if _, err := s.Leave(ctx, c.ID, ben); !errors.Is(err, ErrWrongKind) {
		t.Fatalf("member of a 1:1 call: %v", err)
	}
	if _, err := s.Leave(ctx, c.ID, newUser(t, pool, "outsider")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stranger on a 1:1 call: %v", err)
	}
	if _, err := s.Leave(ctx, nobody, ben); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no such call: %v", err)
	}
	if v, err := s.Get(ctx, c.ID, anna); err != nil || v.State != StateActive {
		t.Fatalf("the 1:1 call must be untouched: %+v %v", v, err)
	}
}

// The new host is the joined person who has been in longest, not the lowest seat: seats are reused.
func TestWhenTheHostLeavesTheOldestJoinedPersonBecomesHost(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	host, others := crowd(t, pool, "hnd", 3) // ben, cleo, dan
	ben, cleo, dan := others[0], others[1], others[2]
	g := startGroup(t, s, host, others...)
	s.AcceptGroup(ctx, g.ID, ben)
	s.AcceptGroup(ctx, g.ID, cleo)
	joinedAgo(t, pool, g.ID, ben, 300)
	joinedAgo(t, pool, g.ID, cleo, 240)
	if _, err := s.Leave(ctx, g.ID, ben); err != nil {
		t.Fatal(err)
	}
	d, err := s.AcceptGroup(ctx, g.ID, dan)
	if err != nil || d.MySeat != 1 {
		t.Fatalf("dan should take the freed seat 1: %+v %v", d, err)
	}
	joinedAgo(t, pool, g.ID, dan, 60)
	before := version(t, pool, g.ID)

	got, err := s.Leave(ctx, g.ID, host)
	if err != nil || got.HostID != cleo || got.State != StateActive || got.Version != before+1 {
		t.Fatalf("%+v %v, want cleo as host and one version step", got, err)
	}
	if hostOf(t, pool, g.ID) != cleo {
		t.Fatal("host_id was not changed")
	}
	if r := rows(t, pool, g.ID)[cleo]; r.role != "host" || r.status != "joined" {
		t.Fatalf("cleo's row: %+v", r)
	}
	if countEvents(t, pool, g.ID, "host_changed") != 1 {
		t.Fatal("want one host_changed event")
	}
}

func TestTwoPeopleWhoJoinedAtTheSameMomentTheLowerSeatWins(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	g, host, others := accepted(t, s, pool, "tie", 3, 3)
	for _, u := range others {
		pool.Exec(ctx, "UPDATE call_participants SET joined_at = '2026-01-01 10:00:00+00' WHERE call_id = $1 AND user_id = $2", g.ID, u)
	}
	s.Leave(ctx, g.ID, host)
	if h := hostOf(t, pool, g.ID); h != others[0] { // accepted first, so seat 1
		t.Fatalf("host %s, want the person in seat 1 (%s)", h, others[0])
	}
}

func TestWhenTheHostLeavesButRingsAreStillOutTheCallGoesOnForThoseInside(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	g, host, others := accepted(t, s, pool, "ngo", 3, 1)
	got, err := s.Leave(ctx, g.ID, host)
	if err != nil || got.State != StateActive || got.HostID != others[0] || !slices.Equal(got.Invited, sorted(others[1:])) {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestTheLastPersonLeavingEndsTheCallAsCompleted(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	g, host, others := accepted(t, s, pool, "lst", 2, 1)
	if got, err := s.Leave(ctx, g.ID, others[0]); err != nil || got.State != StateActive || got.HostID != host {
		t.Fatalf("one person alone does not end the call (the alone timer does): %+v %v", got, err)
	}
	got, err := s.Leave(ctx, g.ID, host)
	if err != nil || got.State != StateEnded || got.EndReason != ReasonCompleted {
		t.Fatalf("%+v %v", got, err)
	}
	if countOpen(t, pool, g.ID) != 0 {
		t.Fatal("an ended call has no open people")
	}
	for _, who := range append(others, host) {
		if busy, _ := s.hasOpenCall(ctx, who); busy {
			t.Fatalf("%s is still busy", who)
		}
	}
	if r := rows(t, pool, g.ID)[others[1]]; r.status != "cancelled" {
		t.Fatalf("a ring that was still out when the call ended is cancelled: %+v", r)
	}
}

// Q2 of the brief: hanging up before anyone answered stops every ring.
func TestTheHostHangingUpBeforeAnyoneAnsweredCancelsAllRings(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	g, host, others := accepted(t, s, pool, "hng", 2, 0)
	before := version(t, pool, g.ID)
	got, err := s.Leave(ctx, g.ID, host)
	if err != nil || got.State != StateEnded || got.EndReason != ReasonCancelled || got.Version != before+1 {
		t.Fatalf("%+v %v", got, err)
	}
	for _, o := range others {
		if r := rows(t, pool, g.ID)[o]; r.status != "cancelled" {
			t.Fatalf("invitee row: %+v", r)
		}
		if busy, _ := s.hasOpenCall(ctx, o); busy {
			t.Fatal("a cancelled invitee must be free")
		}
		// answering the cancelled ring changes nothing
		if a, err := s.AcceptGroup(ctx, g.ID, o); err != nil || a.Changed || a.MySeat != -1 {
			t.Fatalf("late accept: %+v %v", a, err)
		}
	}
}

func TestDroppingNeedsThirtySecondsOfLostMediaAndChecksAgainUnderTheLock(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	g, host, others := accepted(t, s, pool, "drp", 3, 3)
	before := version(t, pool, g.ID)
	// never lost, then lost only 10 s ago: both are too early
	for name, lost := range map[string]int{"never lost": 0, "lost 10 s ago": 10} {
		if lost > 0 {
			lostAgo(t, pool, g.ID, others[0], lost)
		}
		got, err := s.DropIfLost(ctx, g.ID, others[0])
		if err != nil || got.Changed || got.MyStatus != "joined" {
			t.Fatalf("%s: %+v %v", name, got, err)
		}
	}
	if version(t, pool, g.ID) != before {
		t.Fatal("nothing should have changed")
	}

	lostAgo(t, pool, g.ID, others[0], 40)
	got, err := s.DropIfLost(ctx, g.ID, others[0])
	if err != nil || !got.Changed || got.MyStatus != "dropped" || got.Version != before+1 || got.HostID != host {
		t.Fatalf("%+v %v", got, err)
	}
	if busy, _ := s.hasOpenCall(ctx, others[0]); busy || countEvents(t, pool, g.ID, "dropped") != 1 {
		t.Fatal("a dropped person is free, with one dropped event")
	}
	if again, err := s.DropIfLost(ctx, g.ID, others[0]); err != nil || again.Changed {
		t.Fatalf("repeat: %+v %v", again, err)
	}

	// the host dropped: handover, same rule as leaving
	lostAgo(t, pool, g.ID, host, 31)
	got, err = s.DropIfLost(ctx, g.ID, host)
	if err != nil || got.HostID != others[1] || got.State != StateActive {
		t.Fatalf("%+v %v", got, err)
	}
	// the last one dropped: the call ends as dropped
	lostAgo(t, pool, g.ID, others[1], 31)
	s.DropIfLost(ctx, g.ID, others[1])
	lostAgo(t, pool, g.ID, others[2], 31)
	got, err = s.DropIfLost(ctx, g.ID, others[2])
	if err != nil || got.State != StateEnded || got.EndReason != ReasonDropped {
		t.Fatalf("%+v %v", got, err)
	}
}

// Leave and drop at the same moment for one person: one wins, one event, one version step.
func TestLeaveRacingDropHasOneWinner(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	for round := 0; round < 15; round++ {
		g, _, others := accepted(t, s, pool, fmt.Sprintf("ld%c", 'a'+round), 2, 2)
		lostAgo(t, pool, g.ID, others[0], 40)
		before := version(t, pool, g.ID)
		var wg sync.WaitGroup
		begin := make(chan struct{})
		wg.Add(2)
		go func() { defer wg.Done(); <-begin; s.Leave(ctx, g.ID, others[0]) }()
		go func() { defer wg.Done(); <-begin; s.DropIfLost(ctx, g.ID, others[0]) }()
		close(begin)
		wg.Wait()
		r := rows(t, pool, g.ID)[others[0]]
		events := countEvents(t, pool, g.ID, "left") + countEvents(t, pool, g.ID, "dropped")
		if (r.status != "left" && r.status != "dropped") || events != 1 || version(t, pool, g.ID) != before+1 {
			t.Fatalf("round %d: %+v events %d version %d (was %d)", round, r, events, version(t, pool, g.ID), before)
		}
	}
}

// Two people are the only ones inside and both leave at once: exactly one of them ends the call.
func TestTheLastTwoLeavingAtOnceEndTheCallOnce(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	for round := 0; round < 15; round++ {
		g, host, others := accepted(t, s, pool, fmt.Sprintf("tw%c", 'a'+round), 2, 1)
		var wg sync.WaitGroup
		errs := make([]error, 2)
		begin := make(chan struct{})
		for i, who := range []string{host, others[0]} {
			wg.Add(1)
			go func() { defer wg.Done(); <-begin; _, errs[i] = s.Leave(ctx, g.ID, who) }()
		}
		close(begin)
		wg.Wait()
		var state, reason string
		pool.QueryRow(ctx, "SELECT state, coalesce(end_reason, '') FROM calls WHERE id = $1", g.ID).Scan(&state, &reason)
		if errs[0] != nil || errs[1] != nil || state != StateEnded || reason != ReasonCompleted || countOpen(t, pool, g.ID) != 0 || countEvents(t, pool, g.ID, "completed") != 1 {
			t.Fatalf("round %d: %v %v %s/%s open %d completed events %d", round, errs[0], errs[1], state, reason, countOpen(t, pool, g.ID), countEvents(t, pool, g.ID, "completed"))
		}
	}
}

// The host hangs up at the very moment the only invitee accepts. Either the host left first (call cancelled, accept
// is too late) or the accept came first (invitee joined, then becomes host). Never an empty running call.
func TestHostLeavingRacingTheFirstAcceptNeverLeavesAnEmptyCall(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	for round := 0; round < 20; round++ {
		g, host, others := accepted(t, s, pool, fmt.Sprintf("hr%c", 'a'+round), 2, 0)
		var wg sync.WaitGroup
		begin := make(chan struct{})
		wg.Add(2)
		go func() { defer wg.Done(); <-begin; s.Leave(ctx, g.ID, host) }()
		go func() { defer wg.Done(); <-begin; s.AcceptGroup(ctx, g.ID, others[0]) }()
		close(begin)
		wg.Wait()
		var state, reason string
		pool.QueryRow(ctx, "SELECT state, coalesce(end_reason, '') FROM calls WHERE id = $1", g.ID).Scan(&state, &reason)
		r := rows(t, pool, g.ID)
		switch {
		case state == StateEnded && reason == ReasonCancelled && countOpen(t, pool, g.ID) == 0 && r[others[0]].seat == nil && r[others[1]].status == "cancelled":
		case state == StateActive && hostOf(t, pool, g.ID) == others[0] && r[others[0]].status == "joined" && r[host].status == "left" && r[others[1]].status == "invited":
		default:
			t.Fatalf("round %d: %s/%s host %s rows %+v", round, state, reason, hostOf(t, pool, g.ID), r)
		}
	}
}
