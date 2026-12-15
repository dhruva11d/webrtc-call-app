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

// friend makes a new user who is a connection of `of`.
func friend(t *testing.T, pool *pgxpool.Pool, of, name string) string {
	t.Helper()
	u := newUser(t, pool, name)
	connect(t, pool, of, u)
	return u
}

func invite(t *testing.T, s *Store, callID, by, who string) (GroupCall, InviteOutcome) {
	t.Helper()
	g, out, err := s.Invite(context.Background(), callID, by, who)
	if err != nil {
		t.Fatalf("Invite: %v", err)
	}
	return g, out
}

func countOpen(t *testing.T, pool *pgxpool.Pool, callID string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), "SELECT count(*) FROM call_participants WHERE call_id = $1 AND left_at IS NULL", callID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// AC-12-1: anyone who is in the call can add one of their own connections, not only the host.
func TestAnyJoinedPersonCanInviteOneOfTheirOwnConnections(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	host, others := crowd(t, pool, "inv", 2)
	g := startGroup(t, s, host, others...)
	if _, err := s.AcceptGroup(ctx, g.ID, others[0]); err != nil {
		t.Fatal(err)
	}
	mine := friend(t, pool, others[0], "frommember")

	got, out := invite(t, s, g.ID, others[0], mine)
	if out != Invited || !got.Changed || got.Version != 3 || !slices.Contains(got.Invited, mine) || got.MyStatus != "joined" {
		t.Fatalf("%v %+v", out, got)
	}
	r := rows(t, pool, g.ID)[mine]
	if r.role != "member" || r.status != "invited" || r.seat != nil || r.joined || !r.deadline || r.invitedBy != others[0] {
		t.Fatalf("row: %+v (the inviter is the member, not the host)", r)
	}
	if busy, _ := s.hasOpenCall(ctx, mine); !busy {
		t.Fatal("an invited person is busy")
	}
	// the host is not connected to this person, so the host cannot invite them into another call
	if _, _, err := s.Invite(ctx, g.ID, host, newUser(t, pool, "nobodyknows")); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("%v", err)
	}
}

func TestInvitingOnARingingGroupCallExtendsItsDeadline(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	host, others := crowd(t, pool, "ext", 2)
	g := startGroup(t, s, host, others...)
	pool.Exec(ctx, "UPDATE calls SET state_deadline = now() + interval '2 seconds' WHERE id = $1", g.ID)
	invite(t, s, g.ID, host, friend(t, pool, host, "latecomer"))
	var left float64
	pool.QueryRow(ctx, "SELECT extract(epoch FROM state_deadline - now()) FROM calls WHERE id = $1", g.ID).Scan(&left)
	if left < 40 {
		t.Fatalf("the call would end in %.0f s, before the new invite's own 45 s are over", left)
	}
}

// T-SEC-05 for invite: strangers all get the same answer, whatever is true about them, and before "full".
func TestInvitingAStrangerIsRefusedTheSameWayAndBeforeFull(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	host, others := crowd(t, pool, "sec", 9) // host + 9 invited = 10: full
	g := startGroup(t, s, host, others...)
	busyOne, buddy := pair(t, pool, "busyone", "buddy")
	start(t, s, busyOne, buddy)
	free := newUser(t, pool, "freestranger")
	for name, who := range map[string]string{"free": free, "busy": busyOne, "made up": nobody, "not an id": "x"} {
		if _, _, err := s.Invite(ctx, g.ID, host, who); !errors.Is(err, ErrNotConnected) {
			t.Fatalf("%s stranger: %v, want ErrNotConnected even though the call is full", name, err)
		}
	}
	if countOpen(t, pool, g.ID) != 10 {
		t.Fatal("a refused invite changed the call")
	}
}

func TestOnlyAJoinedPersonOfTheCallCanInvite(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	host, others := crowd(t, pool, "who", 2)
	g := startGroup(t, s, host, others...)
	target := friend(t, pool, others[0], "target")
	outsider := friend(t, pool, target, "outsider")
	connect(t, pool, outsider, host)
	s.DeclineGroup(ctx, g.ID, others[1])
	for name, by := range map[string]string{"still ringing": others[0], "declined": others[1], "outsider": outsider} {
		if _, _, err := s.Invite(ctx, g.ID, by, target); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: %v, want ErrNotFound", name, err)
		}
	}
	if _, _, err := s.Invite(ctx, nobody, host, target); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no such call: %v", err)
	}
	if _, _, err := s.Invite(ctx, g.ID, host, host); !errors.Is(err, ErrSelfCall) {
		t.Fatalf("self: %v", err)
	}
}

func TestInvitingSomeoneWhoIsAlreadyInTheCallChangesNothing(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	host, others := crowd(t, pool, "alr", 2)
	g := startGroup(t, s, host, others...)
	s.AcceptGroup(ctx, g.ID, others[0])
	before := version(t, pool, g.ID)
	for _, who := range others { // one is joined, one is still ringing
		got, out := invite(t, s, g.ID, host, who)
		if out != AlreadyIn || got.Changed || got.Version != before {
			t.Fatalf("%v %+v", out, got)
		}
	}
	if countEvents(t, pool, g.ID, "invited") != 0 {
		t.Fatal("no invite event for people who were already in")
	}
}

// T-STORE-03 (invite path): a busy person is not rung; the answer says so.
func TestInvitingABusyPersonRingsNobodyAndSaysBusy(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	host, others := crowd(t, pool, "bsy", 2)
	g := startGroup(t, s, host, others...)
	sam := friend(t, pool, host, "sam")
	z := friend(t, pool, sam, "zed")
	elsewhere := start(t, s, z, sam)
	before := version(t, pool, g.ID)

	got, out := invite(t, s, g.ID, host, sam)
	if out != InviteBusy || got.Changed || got.Version != before {
		t.Fatalf("%v %+v", out, got)
	}
	if _, in := rows(t, pool, g.ID)[sam]; in {
		t.Fatal("a busy person has no row")
	}
	if v, err := s.Get(ctx, elsewhere.ID, sam); err != nil || v.State != StateRinging {
		t.Fatalf("the other call must be untouched: %+v %v", v, err)
	}
}

func TestACallThatIsFullRefusesTheInviteAndAFreedPlaceAcceptsIt(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	host, others := crowd(t, pool, "ful", 9)
	g := startGroup(t, s, host, others...)
	sam := friend(t, pool, host, "sam")
	if _, _, err := s.Invite(ctx, g.ID, host, sam); !errors.Is(err, ErrCallFull) {
		t.Fatalf("%v, want ErrCallFull", err)
	}
	if _, in := rows(t, pool, g.ID)[sam]; in || countOpen(t, pool, g.ID) != 10 {
		t.Fatal("a refused invite left a row")
	}
	s.DeclineGroup(ctx, g.ID, others[0])
	if _, out := invite(t, s, g.ID, host, sam); out != Invited {
		t.Fatalf("%v", out)
	}
}

// The key is (call_id, user_id): a person who answered no, did not answer or left is invited again by reopening
// their row. A plain INSERT would fail on the key, and a bare ON CONFLICT DO NOTHING would hide that as "busy".
func TestInvitingAgainAPersonWhoDeclinedMissedOrLeftReopensTheirRow(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	host, others := crowd(t, pool, "again", 4)
	g := startGroup(t, s, host, others...)
	s.AcceptGroup(ctx, g.ID, others[0])
	s.DeclineGroup(ctx, g.ID, others[1])
	lateInvite(t, pool, g.ID, others[2])
	s.DeclineGroup(ctx, g.ID, others[2]) // late: missed
	pool.Exec(ctx, "UPDATE call_participants SET status = 'left', left_at = now() WHERE call_id = $1 AND user_id = $2", g.ID, others[0])
	want := map[string]string{others[0]: "left", others[1]: "declined", others[2]: "missed"}
	for who, was := range want {
		if st := rows(t, pool, g.ID)[who].status; st != was {
			t.Fatalf("setup: %s is %q, want %q", who, st, was)
		}
	}
	for who := range want {
		before := version(t, pool, g.ID)
		got, out := invite(t, s, g.ID, host, who)
		if out != Invited || !got.Changed || got.Version != before+1 {
			t.Fatalf("%v %+v", out, got)
		}
		r := rows(t, pool, g.ID)[who]
		if r.status != "invited" || r.seat != nil || r.joined || !r.deadline || r.invitedBy != host {
			t.Fatalf("reopened row: %+v", r)
		}
		var n int
		pool.QueryRow(ctx, "SELECT count(*) FROM call_participants WHERE call_id = $1 AND user_id = $2", g.ID, who).Scan(&n)
		if n != 1 {
			t.Fatalf("%d rows for one person", n)
		}
		// and they can answer again
		if a, err := s.AcceptGroup(ctx, g.ID, who); err != nil || a.MyStatus != "joined" || a.MySeat < 1 {
			t.Fatalf("accept after reopen: %+v %v", a, err)
		}
	}
}

func TestReinvitingSomeoneWhoIsNowBusyElsewhereSaysBusyAndLeavesTheRowClosed(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	host, others := crowd(t, pool, "rbz", 2)
	g := startGroup(t, s, host, others...)
	s.DeclineGroup(ctx, g.ID, others[0])
	z := friend(t, pool, others[0], "zed")
	start(t, s, z, others[0])
	got, out := invite(t, s, g.ID, host, others[0])
	if out != InviteBusy || got.Changed {
		t.Fatalf("%v %+v", out, got)
	}
	if r := rows(t, pool, g.ID)[others[0]]; r.status != "declined" {
		t.Fatalf("row: %+v", r)
	}
}

// T-STORE-02 and AC-12-2 (the data half): a running 1:1 call becomes a group call, and the first two people are not
// touched: same media room, same state, same media states.
func TestInvitingOnARunningOneToOneCallMakesItAGroupCallWithoutTouchingTheFirstTwo(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	anna, ben := pair(t, pool, "anna", "benn")
	c := live(t, s, anna, ben)
	sam := friend(t, pool, ben, "sam") // the callee invites: anyone in the call may

	type snap struct {
		state, room string
		media       [2]string
	}
	take := func() (x snap) {
		pool.QueryRow(ctx, "SELECT state, media_room FROM calls WHERE id = $1", c.ID).Scan(&x.state, &x.room)
		for i, u := range []string{anna, ben} {
			pool.QueryRow(ctx, "SELECT media_state FROM call_participants WHERE call_id = $1 AND user_id = $2", c.ID, u).Scan(&x.media[i])
		}
		return
	}
	was := take()
	got, out := invite(t, s, c.ID, ben, sam)
	if out != Invited || !got.Changed || got.Version != 1 || got.State != StateActive || got.HostID != anna || got.Kind != "group" {
		t.Fatalf("%v %+v", out, got)
	}
	if now := take(); now != was {
		t.Fatalf("the first two were touched: %+v became %+v", was, now)
	}
	var kind string
	var max int
	pool.QueryRow(ctx, "SELECT kind, max_participants FROM calls WHERE id = $1", c.ID).Scan(&kind, &max)
	r := rows(t, pool, c.ID)
	if kind != "group" || max != 10 {
		t.Fatalf("%s %d", kind, max)
	}
	if a, b := r[anna], r[ben]; a.status != "joined" || a.seat == nil || *a.seat != 0 || b.status != "joined" || b.seat == nil || *b.seat != 1 {
		t.Fatalf("the two get seats 0 and 1: %+v %+v", a, b)
	}
	if r[sam].status != "invited" || countEvents(t, pool, c.ID, "group_upgraded") != 1 {
		t.Fatalf("%+v", r[sam])
	}
	// the new group call answers to the group requests, and no longer to the 1:1 ones
	if a, err := s.AcceptGroup(ctx, c.ID, sam); err != nil || a.MySeat != 2 {
		t.Fatalf("%+v %v", a, err)
	}
	if _, err := s.End(ctx, c.ID, anna); !errors.Is(err, ErrNotFound) {
		t.Fatalf("1:1 end on a group call: %v", err)
	}
}

func TestOnlyARunningOneToOneCallCanBecomeAGroupCall(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	anna, ben := pair(t, pool, "anna", "benn")
	sam := friend(t, pool, anna, "sam")
	ringing := start(t, s, anna, ben)
	if _, _, err := s.Invite(ctx, ringing.ID, anna, sam); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ringing: %v", err)
	}
	if _, err := s.Accept(ctx, ringing.ID, ben); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Invite(ctx, ringing.ID, anna, sam); !errors.Is(err, ErrInvalid) {
		t.Fatalf("connecting: %v", err)
	}
	if _, err := s.End(ctx, ringing.ID, anna); err != nil {
		t.Fatal(err)
	}
	// an ended call has no open people, so its old members are strangers to it
	if _, _, err := s.Invite(ctx, ringing.ID, anna, sam); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ended: %v", err)
	}
	var kind string
	pool.QueryRow(ctx, "SELECT kind FROM calls WHERE id = $1", ringing.ID).Scan(&kind)
	if kind != "direct" {
		t.Fatalf("kind %s", kind)
	}
}

// Your prediction for this item: a failed invite must leave a 1:1 call a 1:1 call.
func TestABusyInviteLeavesAOneToOneCallAOneToOneCall(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	anna, ben := pair(t, pool, "anna", "benn")
	c := live(t, s, anna, ben)
	sam := friend(t, pool, anna, "sam")
	z := friend(t, pool, sam, "zed")
	start(t, s, z, sam)

	got, out := invite(t, s, c.ID, anna, sam)
	if out != InviteBusy || got.Changed {
		t.Fatalf("%v %+v", out, got)
	}
	var kind string
	var max int
	var seats int
	pool.QueryRow(ctx, "SELECT kind, max_participants FROM calls WHERE id = $1", c.ID).Scan(&kind, &max)
	pool.QueryRow(ctx, "SELECT count(seat) FROM call_participants WHERE call_id = $1", c.ID).Scan(&seats)
	if kind != "direct" || max != 2 || seats != 0 || version(t, pool, c.ID) != 0 || countEvents(t, pool, c.ID, "group_upgraded") != 0 {
		t.Fatalf("the 1:1 call changed: %s %d seats %d", kind, max, seats)
	}
	if v, err := s.Get(ctx, c.ID, anna); err != nil || v.State != StateActive {
		t.Fatalf("the 1:1 call must still answer 1:1 requests: %+v %v", v, err)
	}
}

func TestTwoPeopleInvitingTheSamePersonAtOnceRingThemOnce(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	for round := 0; round < 10; round++ {
		host, others := crowd(t, pool, fmt.Sprintf("dbl%c", 'a'+round), 2)
		g := startGroup(t, s, host, others...)
		s.AcceptGroup(ctx, g.ID, others[0])
		sam := friend(t, pool, host, fmt.Sprintf("samd%c", 'a'+round))
		connect(t, pool, others[0], sam)
		var wg sync.WaitGroup
		outs := make([]InviteOutcome, 2)
		errs := make([]error, 2)
		begin := make(chan struct{})
		for i, by := range []string{host, others[0]} {
			wg.Add(1)
			go func() { defer wg.Done(); <-begin; _, outs[i], errs[i] = s.Invite(ctx, g.ID, by, sam) }()
		}
		close(begin)
		wg.Wait()
		if errs[0] != nil || errs[1] != nil || countEvents(t, pool, g.ID, "invited") != 1 || version(t, pool, g.ID) != 3 {
			t.Fatalf("round %d: %v %v %v, events %d, version %d", round, outs, errs[0], errs[1], countEvents(t, pool, g.ID, "invited"), version(t, pool, g.ID))
		}
		if !(outs[0] == Invited && outs[1] == AlreadyIn || outs[0] == AlreadyIn && outs[1] == Invited) {
			t.Fatalf("round %d: %v", round, outs)
		}
	}
}

func TestTwoCallsInvitingTheSamePersonAtOnceOneRingsAndOneIsToldBusy(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	for round := 0; round < 10; round++ {
		h1, o1 := crowd(t, pool, fmt.Sprintf("ca%c", 'a'+round), 2)
		h2, o2 := crowd(t, pool, fmt.Sprintf("cb%c", 'a'+round), 2)
		g1, g2 := startGroup(t, s, h1, o1...), startGroup(t, s, h2, o2...)
		sam := friend(t, pool, h1, fmt.Sprintf("sams%c", 'a'+round))
		connect(t, pool, h2, sam)
		var wg sync.WaitGroup
		outs := make([]InviteOutcome, 2)
		errs := make([]error, 2)
		begin := make(chan struct{})
		for i, c := range []struct{ id, by string }{{g1.ID, h1}, {g2.ID, h2}} {
			wg.Add(1)
			go func() { defer wg.Done(); <-begin; _, outs[i], errs[i] = s.Invite(ctx, c.id, c.by, sam) }()
		}
		close(begin)
		wg.Wait()
		var open int
		pool.QueryRow(ctx, "SELECT count(*) FROM call_participants WHERE user_id = $1 AND left_at IS NULL", sam).Scan(&open)
		if errs[0] != nil || errs[1] != nil || open != 1 || !(outs[0] == Invited && outs[1] == InviteBusy || outs[0] == InviteBusy && outs[1] == Invited) {
			t.Fatalf("round %d: %v %v %v open %d", round, outs, errs[0], errs[1], open)
		}
	}
}

// Nine people are in; two invites for the last place at once: one place, one winner, one ErrCallFull.
func TestTwoInvitesForTheLastPlaceHaveOneWinner(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	for round := 0; round < 10; round++ {
		host, others := crowd(t, pool, fmt.Sprintf("lst%c", 'a'+round), 8)
		g := startGroup(t, s, host, others...)
		x, y := friend(t, pool, host, fmt.Sprintf("lx%c", 'a'+round)), friend(t, pool, host, fmt.Sprintf("ly%c", 'a'+round))
		var wg sync.WaitGroup
		errs := make([]error, 2)
		begin := make(chan struct{})
		for i, who := range []string{x, y} {
			wg.Add(1)
			go func() { defer wg.Done(); <-begin; _, _, errs[i] = s.Invite(ctx, g.ID, host, who) }()
		}
		close(begin)
		wg.Wait()
		full := 0
		for _, err := range errs {
			if errors.Is(err, ErrCallFull) {
				full++
			} else if err != nil {
				t.Fatalf("round %d: %v", round, err)
			}
		}
		if full != 1 || countOpen(t, pool, g.ID) != 10 {
			t.Fatalf("round %d: %d refused as full, %d open", round, full, countOpen(t, pool, g.ID))
		}
	}
}

// Two people invite two different people into a running 1:1 call at the same moment: it is upgraded once, both are rung.
func TestTwoInvitesOnTheSameOneToOneCallUpgradeItOnce(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	for round := 0; round < 10; round++ {
		anna, ben := pair(t, pool, fmt.Sprintf("an%c", 'a'+round), fmt.Sprintf("be%c", 'a'+round))
		c := live(t, s, anna, ben)
		x, y := friend(t, pool, anna, fmt.Sprintf("ux%c", 'a'+round)), friend(t, pool, ben, fmt.Sprintf("uy%c", 'a'+round))
		var wg sync.WaitGroup
		errs := make([]error, 2)
		begin := make(chan struct{})
		for i, c2 := range []struct{ by, who string }{{anna, x}, {ben, y}} {
			wg.Add(1)
			go func() { defer wg.Done(); <-begin; _, _, errs[i] = s.Invite(ctx, c.ID, c2.by, c2.who) }()
		}
		close(begin)
		wg.Wait()
		if errs[0] != nil || errs[1] != nil || countEvents(t, pool, c.ID, "group_upgraded") != 1 || version(t, pool, c.ID) != 2 || countOpen(t, pool, c.ID) != 4 {
			t.Fatalf("round %d: %v %v upgrades %d version %d open %d", round, errs[0], errs[1], countEvents(t, pool, c.ID, "group_upgraded"), version(t, pool, c.ID), countOpen(t, pool, c.ID))
		}
	}
}
