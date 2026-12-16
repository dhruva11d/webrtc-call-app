package calls

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func aloneAgo(t *testing.T, pool *pgxpool.Pool, callID string, seconds int) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), "UPDATE calls SET alone_since = now() - $2 * interval '1 second' WHERE id = $1", callID, seconds); err != nil {
		t.Fatal(err)
	}
}

func stateOf(t *testing.T, pool *pgxpool.Pool, callID string) (state, reason string) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), "SELECT state, coalesce(end_reason, '') FROM calls WHERE id = $1", callID).Scan(&state, &reason); err != nil {
		t.Fatal(err)
	}
	return
}

func sweep(t *testing.T, s *Store) []GroupChange {
	t.Helper()
	got, err := s.ExpireGroups(context.Background())
	if err != nil {
		t.Fatalf("ExpireGroups: %v", err)
	}
	return got
}

func TestAnInvitePastItsDeadlineIsMissedAndTheCallGoesOn(t *testing.T) {
	s, pool := setup(t)
	g, host, others := accepted(t, s, pool, "swi", 3, 1)
	lateInvite(t, pool, g.ID, others[1])
	before := version(t, pool, g.ID)

	got := sweep(t, s)
	if len(got) != 1 || got[0].ID != g.ID || got[0].Version != before+1 {
		t.Fatalf("%+v", got)
	}
	if r := rows(t, pool, g.ID); r[others[1]].status != "missed" || r[others[2]].status != "invited" || r[others[0]].status != "joined" {
		t.Fatalf("rows: %+v", r)
	}
	if st, _ := stateOf(t, pool, g.ID); st != StateActive {
		t.Fatalf("state %s", st)
	}
	if busy, _ := s.hasOpenCall(context.Background(), others[1]); busy || countEvents(t, pool, g.ID, "missed") != 1 {
		t.Fatal("a missed person is free, with one missed event")
	}
	_ = host
	if again := sweep(t, s); len(again) != 0 {
		t.Fatalf("a second sweep changed %+v", again)
	}
}

// AC-16-1: nobody answered. The host is alone, the last invite runs out, and 30 s after the start the call ends.
func TestWhenNobodyAnswersTheCallEndsAsMissedOnceTheLastInviteIsOver(t *testing.T) {
	s, pool := setup(t)
	g, host, others := accepted(t, s, pool, "sw0", 2, 0)
	aloneAgo(t, pool, g.ID, 31)
	if got := sweep(t, s); len(got) != 0 {
		t.Fatalf("an invitee is still ringing, so the alone timer must not run: %+v", got)
	}
	for _, o := range others {
		lateInvite(t, pool, g.ID, o)
	}
	got := sweep(t, s)
	if len(got) != 1 || got[0].State != StateEnded || got[0].EndReason != ReasonMissed {
		t.Fatalf("%+v", got)
	}
	for _, who := range append(others, host) {
		if busy, _ := s.hasOpenCall(context.Background(), who); busy {
			t.Fatalf("%s is still busy", who)
		}
	}
	if r := rows(t, pool, g.ID); r[host].status != "left" || r[others[0]].status != "missed" {
		t.Fatalf("%+v", r)
	}
}

func TestTheAloneTimerIs30SecondsBeforeAnyoneJoinedAnd60AfterwardsAndIsKeptByTheTransactions(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	// before anyone joined: 30 s
	g, host, others := accepted(t, s, pool, "al1", 2, 0)
	var set bool
	pool.QueryRow(ctx, "SELECT alone_since IS NOT NULL FROM calls WHERE id = $1", g.ID).Scan(&set)
	if !set {
		t.Fatal("a started group call has its host alone from the start")
	}
	for _, o := range others {
		s.DeclineGroup(ctx, g.ID, o)
	}
	aloneAgo(t, pool, g.ID, 29)
	if got := sweep(t, s); len(got) != 0 {
		t.Fatalf("29 s is too early: %+v", got)
	}
	aloneAgo(t, pool, g.ID, 31)
	if got := sweep(t, s); len(got) != 1 || got[0].EndReason != ReasonMissed {
		t.Fatalf("31 s: %+v", got)
	}

	// somebody joined: 60 s, and the second person joining clears the timer, a leave to one person sets it again
	g2, host2, o2 := accepted(t, s, pool, "al2", 2, 1)
	cleared := func() bool {
		var c bool
		pool.QueryRow(ctx, "SELECT alone_since IS NULL FROM calls WHERE id = $1", g2.ID).Scan(&c)
		return c
	}
	if !cleared() {
		t.Fatal("two people are inside: no alone timer")
	}
	s.DeclineGroup(ctx, g2.ID, o2[1])
	s.Leave(ctx, g2.ID, o2[0])
	if cleared() {
		t.Fatal("one person is inside again: the alone timer must be running")
	}
	aloneAgo(t, pool, g2.ID, 59)
	if got := sweep(t, s); len(got) != 0 {
		t.Fatalf("59 s is too early: %+v", got)
	}
	aloneAgo(t, pool, g2.ID, 61)
	if got := sweep(t, s); len(got) != 1 || got[0].State != StateEnded || got[0].EndReason != ReasonCompleted {
		t.Fatalf("61 s: %+v", got)
	}
	_, _ = host, host2
}

func TestAMemberWhoseMediaWasLostForThirtySecondsIsDroppedBySweeping(t *testing.T) {
	s, pool := setup(t)
	g, _, others := accepted(t, s, pool, "swl", 2, 2)
	lostAgo(t, pool, g.ID, others[0], 10)
	lostAgo(t, pool, g.ID, others[1], 40)
	got := sweep(t, s)
	if len(got) != 1 {
		t.Fatalf("%+v", got)
	}
	if r := rows(t, pool, g.ID); r[others[0]].status != "joined" || r[others[1]].status != "dropped" {
		t.Fatalf("%+v", r)
	}
}

func TestACallThatRunsForEightHoursEnds(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	g, _, _ := accepted(t, s, pool, "sw8", 2, 2)
	young, _, _ := accepted(t, s, pool, "sw9", 2, 2)
	pool.Exec(ctx, "UPDATE calls SET created_at = now() - interval '8 hours 1 minute' WHERE id = $1", g.ID)
	got := sweep(t, s)
	if len(got) != 1 || got[0].ID != g.ID || got[0].State != StateEnded || got[0].EndReason != ReasonCompleted {
		t.Fatalf("%+v", got)
	}
	if st, _ := stateOf(t, pool, young.ID); st != StateActive || countOpen(t, pool, g.ID) != 0 {
		t.Fatal("only the old call ends, and it frees everybody")
	}
	if r := rows(t, pool, g.ID); r[g.HostID].status != "left" {
		t.Fatalf("%+v", r)
	}
}

func TestSweepingLeavesOneToOneAndEndedCallsAlone(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	anna, ben := pair(t, pool, "anna", "benn")
	c := live(t, s, anna, ben)
	pool.Exec(ctx, "UPDATE calls SET created_at = now() - interval '9 hours' WHERE id = $1", c.ID)
	g, _, _ := accepted(t, s, pool, "swe", 2, 2)
	pool.Exec(ctx, "UPDATE calls SET state = 'ended', end_reason = 'completed', ended_at = now(), state_deadline = NULL WHERE id = $1", g.ID)
	if got := sweep(t, s); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	if v, err := s.Get(ctx, c.ID, anna); err != nil || v.State != StateActive {
		t.Fatalf("%+v %v", v, err)
	}
}

// T-STORE-07: two sweepers running at the same moment: every change is made once.
func TestTwoSweepersAtOnceMakeEachChangeOnce(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	for round := 0; round < 10; round++ {
		g, _, others := accepted(t, s, pool, fmt.Sprintf("sx%c", 'a'+round), 3, 1)
		lateInvite(t, pool, g.ID, others[1])
		lateInvite(t, pool, g.ID, others[2])
		lostAgo(t, pool, g.ID, others[0], 40)
		var wg sync.WaitGroup
		errs := make([]error, 2)
		begin := make(chan struct{})
		for i := range errs {
			wg.Add(1)
			go func() { defer wg.Done(); <-begin; _, errs[i] = s.ExpireGroups(ctx) }()
		}
		close(begin)
		wg.Wait()
		// three changes: two missed, one dropped, and then nobody is inside but the host (alone, not due yet)
		if errs[0] != nil || errs[1] != nil || countEvents(t, pool, g.ID, "missed") != 2 || countEvents(t, pool, g.ID, "dropped") != 1 || version(t, pool, g.ID) != 2+3 {
			t.Fatalf("round %d: %v %v missed %d dropped %d version %d", round, errs[0], errs[1], countEvents(t, pool, g.ID, "missed"), countEvents(t, pool, g.ID, "dropped"), version(t, pool, g.ID))
		}
	}
}

// The sweeper picks candidates first and acts later, so each action must look again under the call lock.
func TestEachSweeperActionDoesNothingWhenItsRuleIsNotDue(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	g, _, others := accepted(t, s, pool, "ndu", 2, 1)
	before := version(t, pool, g.ID)
	if done, err := s.MissInvite(ctx, g.ID, others[1]); err != nil || done { // invited 0 s ago
		t.Fatalf("%v %v", done, err)
	}
	if done, err := s.MissInvite(ctx, g.ID, others[0]); err != nil || done { // joined, not invited
		t.Fatalf("%v %v", done, err)
	}
	if err := s.EndIfAlone(ctx, g.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.EndIfTooOld(ctx, g.ID); err != nil {
		t.Fatal(err)
	}
	if st, _ := stateOf(t, pool, g.ID); st != StateActive || version(t, pool, g.ID) != before {
		t.Fatalf("something ran early: %s, version %d (was %d)", st, version(t, pool, g.ID), before)
	}
	// and on a call that is not a group call, or does not exist
	anna, ben := pair(t, pool, "anna", "benn")
	c := live(t, s, anna, ben)
	for _, id := range []string{c.ID, nobody, "x"} {
		if err := s.EndIfTooOld(ctx, id); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
}

func TestASweepSaysWhomToTellPersonally(t *testing.T) {
	s, pool := setup(t)
	g, host, others := accepted(t, s, pool, "tld", 3, 2)
	lateInvite(t, pool, g.ID, others[2])
	lostAgo(t, pool, g.ID, others[1], 40)
	got := sweep(t, s)
	why := map[string]string{}
	for _, x := range got[0].Told {
		why[x.UserID] = x.Reason
	}
	if len(got) != 1 || len(why) != 2 || why[others[2]] != "missed" || why[others[1]] != "dropped" {
		t.Fatalf("%+v: the missed invitee and the dropped person, not the people who stay", got)
	}
	// the call ends: everybody whose row closed with it is told
	pool.Exec(context.Background(), "UPDATE calls SET created_at = now() - interval '9 hours' WHERE id = $1", g.ID)
	got = sweep(t, s)
	var ids []string
	for _, x := range got[0].Told {
		if x.Reason != ReasonCompleted {
			t.Fatalf("everybody is told the reason of the call: %+v", got[0].Told)
		}
		ids = append(ids, x.UserID)
	}
	if len(got) != 1 || got[0].State != StateEnded || !slices.Equal(ids, sorted([]string{host, others[0]})) {
		t.Fatalf("%+v", got)
	}
}
