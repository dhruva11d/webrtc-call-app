package calls

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func version(t *testing.T, pool *pgxpool.Pool, callID string) int64 {
	t.Helper()
	var v int64
	if err := pool.QueryRow(context.Background(), "SELECT participants_version FROM calls WHERE id = $1", callID).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func lateInvite(t *testing.T, pool *pgxpool.Pool, callID, userID string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		"UPDATE call_participants SET invite_deadline = now() - interval '200 milliseconds' WHERE call_id = $1 AND user_id = $2", callID, userID); err != nil {
		t.Fatal(err)
	}
}

// T-STORE-01 (accept): the invitee gets the lowest free seat, the second person to join makes the call active, and
// every change raises the version by exactly one (T-STORE-10).
func TestAcceptingAnInviteGivesTheLowestFreeSeatAndStartsTheCall(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	host, others := crowd(t, pool, "acc", 3)
	g := startGroup(t, s, host, others...)

	a, err := s.AcceptGroup(ctx, g.ID, others[0])
	if err != nil || !a.Changed || a.State != StateActive || a.Version != 2 || a.MyStatus != "joined" || a.MySeat != 1 {
		t.Fatalf("first accept: %+v %v", a, err)
	}
	if slices.Contains(a.Invited, others[0]) || len(a.Invited) != 2 {
		t.Fatalf("still invited: %v", a.Invited)
	}
	b, err := s.AcceptGroup(ctx, g.ID, others[1])
	if err != nil || b.State != StateActive || b.Version != 3 || b.MySeat != 2 {
		t.Fatalf("second accept: %+v %v", b, err)
	}

	r := rows(t, pool, g.ID)[others[0]]
	if r.status != "joined" || r.seat == nil || *r.seat != 1 || !r.joined || r.deadline {
		t.Fatalf("row after accept: %+v (joined, seat 1, joined_at set, no invite deadline left)", r)
	}
	var deadline, answered bool
	pool.QueryRow(ctx, "SELECT state_deadline IS NOT NULL, answered_at IS NOT NULL FROM calls WHERE id = $1", g.ID).Scan(&deadline, &answered)
	if deadline || !answered {
		t.Fatalf("an active call has no ring deadline (%v) and an answered time (%v)", deadline, answered)
	}
	if n := countEvents(t, pool, g.ID, "accepted"); n != 2 {
		t.Fatalf("accepted events: %d, want 2", n)
	}

	// a repeat changes nothing and says the same thing
	again, err := s.AcceptGroup(ctx, g.ID, others[0])
	if err != nil || again.Changed || again.Version != 3 || again.MySeat != 1 || countEvents(t, pool, g.ID, "accepted") != 2 {
		t.Fatalf("repeat: %+v %v", again, err)
	}
}

// AC-13-2 as written ("two accept for the last place, one is told the call is full") cannot happen for people who were
// invited: a ringing invitee already holds a place. So nine at once all get in, each with a different seat.
func TestNineInviteesAcceptingAtOnceAllGetADifferentSeat(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	host, others := crowd(t, pool, "nin", 9)
	g := startGroup(t, s, host, others...)

	var wg sync.WaitGroup
	got := make([]GroupCall, len(others))
	errs := make([]error, len(others))
	begin := make(chan struct{})
	for i, u := range others {
		wg.Add(1)
		go func() { defer wg.Done(); <-begin; got[i], errs[i] = s.AcceptGroup(ctx, g.ID, u) }()
	}
	close(begin)
	wg.Wait()

	var seats []int
	for i := range others {
		if errs[i] != nil || got[i].MyStatus != "joined" {
			t.Fatalf("person %d: %+v %v", i, got[i], errs[i])
		}
		seats = append(seats, got[i].MySeat)
	}
	slices.Sort(seats)
	if !slices.Equal(seats, []int{1, 2, 3, 4, 5, 6, 7, 8, 9}) {
		t.Fatalf("seats %v, want 1 to 9 once each", seats)
	}
	if v := version(t, pool, g.ID); v != 10 {
		t.Fatalf("version %d, want 1 + nine changes = 10", v)
	}
}

func TestASeatThatWasFreedIsGivenToTheNextPerson(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	host, others := crowd(t, pool, "fre", 3)
	g := startGroup(t, s, host, others...)
	for _, u := range others[:2] {
		if _, err := s.AcceptGroup(ctx, g.ID, u); err != nil {
			t.Fatal(err)
		}
	}
	// leaving is item 5; here the row is closed by hand so that the seat is free
	pool.Exec(ctx, "UPDATE call_participants SET status = 'left', left_at = now() WHERE call_id = $1 AND user_id = $2", g.ID, others[0])
	c, err := s.AcceptGroup(ctx, g.ID, others[2])
	if err != nil || c.MySeat != 1 {
		t.Fatalf("%+v %v, want the freed seat 1", c, err)
	}
}

func TestDecliningFreesThePersonAndTheCallGoesOn(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	host, others := crowd(t, pool, "dec", 3)
	g := startGroup(t, s, host, others...)

	d, err := s.DeclineGroup(ctx, g.ID, others[0])
	if err != nil || !d.Changed || d.State != StateRinging || d.Version != 2 || d.MyStatus != "declined" || d.MySeat != -1 {
		t.Fatalf("decline: %+v %v", d, err)
	}
	r := rows(t, pool, g.ID)[others[0]]
	if r.status != "declined" || r.seat != nil {
		t.Fatalf("row: %+v", r)
	}
	if busy, _ := s.hasOpenCall(ctx, others[0]); busy {
		t.Fatal("a person who declined must be free")
	}
	if countEvents(t, pool, g.ID, "declined") != 1 {
		t.Fatal("want exactly one declined event")
	}
	// a person who declined can be rung again by another call
	if _, err := s.Start(ctx, "", host2(t, pool, others[0]), others[0]); err != nil {
		t.Fatalf("a free person must be callable: %v", err)
	}

	// repeat, and the other answers after a decline, change nothing
	for name, f := range map[string]func() (GroupCall, error){
		"repeat decline": func() (GroupCall, error) { return s.DeclineGroup(ctx, g.ID, others[0]) },
		"accept after":   func() (GroupCall, error) { return s.AcceptGroup(ctx, g.ID, others[0]) },
		"host accepts":   func() (GroupCall, error) { return s.AcceptGroup(ctx, g.ID, host) },
		"host declines":  func() (GroupCall, error) { return s.DeclineGroup(ctx, g.ID, host) },
	} {
		got, err := f()
		if err != nil || got.Changed || got.Version != 2 {
			t.Fatalf("%s: %+v %v", name, got, err)
		}
	}
	if h := rows(t, pool, g.ID)[host]; h.status != "joined" || h.seat == nil || *h.seat != 0 {
		t.Fatalf("the host row must be untouched: %+v", h)
	}
}

// host2 makes a connected stranger for the one to one call in the test above.
func host2(t *testing.T, pool *pgxpool.Pool, to string) string {
	t.Helper()
	u := newUser(t, pool, "caller_"+to[:8])
	connect(t, pool, u, to)
	return u
}

func TestAPersonWhoHasJoinedCannotDeclineAndStaysJoined(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	host, others := crowd(t, pool, "jnd", 2)
	g := startGroup(t, s, host, others...)
	if _, err := s.AcceptGroup(ctx, g.ID, others[0]); err != nil {
		t.Fatal(err)
	}
	d, err := s.DeclineGroup(ctx, g.ID, others[0])
	if err != nil || d.Changed || d.MyStatus != "joined" || d.MySeat != 1 || d.Version != 2 {
		t.Fatalf("%+v %v", d, err)
	}
}

// An answer after the person's own deadline is a missed call, the same rule as a 1:1 call, and it does not depend on a
// sweeper having run.
func TestAnAnswerAfterTheInviteDeadlineIsMissed(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	host, others := crowd(t, pool, "lat", 3)
	g := startGroup(t, s, host, others...)
	lateInvite(t, pool, g.ID, others[0])
	lateInvite(t, pool, g.ID, others[1])

	a, err := s.AcceptGroup(ctx, g.ID, others[0])
	if err != nil || !a.Changed || a.MyStatus != "missed" || a.MySeat != -1 || a.Version != 2 {
		t.Fatalf("late accept: %+v %v", a, err)
	}
	d, err := s.DeclineGroup(ctx, g.ID, others[1])
	if err != nil || d.MyStatus != "missed" || d.Version != 3 {
		t.Fatalf("late decline: %+v %v", d, err)
	}
	if countEvents(t, pool, g.ID, "accepted") != 0 || countEvents(t, pool, g.ID, "missed") != 2 {
		t.Fatal("want no accepted event and two missed events")
	}
	if busy, _ := s.hasOpenCall(ctx, others[0]); busy {
		t.Fatal("a missed person must be free")
	}
	// the person who is still in time can still join
	if c, err := s.AcceptGroup(ctx, g.ID, others[2]); err != nil || c.MyStatus != "joined" {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestOnlyPeopleInAGroupCallCanAnswerItAndStrangersLearnNothing(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	host, others := crowd(t, pool, "str", 2)
	g := startGroup(t, s, host, others...)
	outsider := newUser(t, pool, "outsider")
	before := version(t, pool, g.ID)
	for name, f := range map[string]func() error{
		"outsider accepts":         func() error { _, err := s.AcceptGroup(ctx, g.ID, outsider); return err },
		"outsider declines":        func() error { _, err := s.DeclineGroup(ctx, g.ID, outsider); return err },
		"call that does not exist": func() error { _, err := s.AcceptGroup(ctx, nobody, others[0]); return err },
		"not an id":                func() error { _, err := s.AcceptGroup(ctx, "x", others[0]); return err },
	} {
		if err := f(); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: %v, want ErrNotFound (the same answer for all of them)", name, err)
		}
	}
	if version(t, pool, g.ID) != before {
		t.Fatal("a stranger changed the call")
	}
}

func TestTheGroupAnswersRefuseAOneToOneCallAndLeaveItAlone(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	caller, callee := pair(t, pool, "dir", "ect")
	c := start(t, s, caller, callee)
	if _, err := s.AcceptGroup(ctx, c.ID, callee); !errors.Is(err, ErrNotFound) {
		t.Fatalf("accept: %v", err)
	}
	if _, err := s.DeclineGroup(ctx, c.ID, callee); !errors.Is(err, ErrNotFound) {
		t.Fatalf("decline: %v", err)
	}
	if v, err := s.Get(ctx, c.ID, callee); err != nil || v.State != StateRinging {
		t.Fatalf("the 1:1 call must be untouched: %+v %v", v, err)
	}
}

// The 1:1 requests settle an overdue deadline by ending the call. A group call's own deadline is not theirs to settle.
func TestAnOverdueGroupCallIsNotEndedByAOneToOneRequest(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	host, others := crowd(t, pool, "ovr", 2)
	g := startGroup(t, s, host, others...)
	overdue(t, pool, g.ID)
	for name, f := range map[string]func() error{
		"accept":  func() error { _, err := s.Accept(ctx, g.ID, others[0]); return err },
		"decline": func() error { _, err := s.Decline(ctx, g.ID, others[0]); return err },
		"cancel":  func() error { _, err := s.Cancel(ctx, g.ID, host); return err },
		"media":   func() error { _, err := s.MediaState(ctx, g.ID, host, MediaConnected); return err },
	} {
		if err := f(); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: %v, want ErrNotFound", name, err)
		}
	}
	var state string
	pool.QueryRow(ctx, "SELECT state FROM calls WHERE id = $1", g.ID).Scan(&state)
	if state != StateRinging {
		t.Fatalf("the group call is now %q", state)
	}
}

// Accept and decline from the same person at the same moment: exactly one is applied, and what is stored agrees with it.
func TestAcceptRacingDeclineHasExactlyOneWinner(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	for round := 0; round < 15; round++ {
		host, others := crowd(t, pool, "rac"+string(rune('a'+round)), 2)
		g := startGroup(t, s, host, others...)
		var wg sync.WaitGroup
		begin := make(chan struct{})
		wg.Add(2)
		go func() { defer wg.Done(); <-begin; s.AcceptGroup(ctx, g.ID, others[0]) }()
		go func() { defer wg.Done(); <-begin; s.DeclineGroup(ctx, g.ID, others[0]) }()
		close(begin)
		wg.Wait()
		r := rows(t, pool, g.ID)[others[0]]
		acc, dec := countEvents(t, pool, g.ID, "accepted"), countEvents(t, pool, g.ID, "declined")
		ok := (r.status == "joined" && r.seat != nil && acc == 1 && dec == 0) || (r.status == "declined" && r.seat == nil && acc == 0 && dec == 1)
		if !ok || version(t, pool, g.ID) != 2 {
			t.Fatalf("round %d: row %+v accepted %d declined %d version %d", round, r, acc, dec, version(t, pool, g.ID))
		}
	}
}

func TestNobodyCanJoinACallThatHasEnded(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	host, others := crowd(t, pool, "end", 2)
	g := startGroup(t, s, host, others...)
	pool.Exec(ctx, "UPDATE calls SET state = 'ended', end_reason = 'cancelled', ended_at = now(), state_deadline = NULL WHERE id = $1", g.ID)
	a, err := s.AcceptGroup(ctx, g.ID, others[0])
	if err != nil || a.Changed || a.State != StateEnded || a.MyStatus == "joined" || a.MySeat != -1 {
		t.Fatalf("%+v %v", a, err)
	}
	if r := rows(t, pool, g.ID)[others[0]]; r.seat != nil || r.status == "joined" {
		t.Fatalf("an ended call gave a seat: %+v", r)
	}
}
