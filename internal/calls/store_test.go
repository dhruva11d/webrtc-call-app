package calls

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"call-app/internal/db/dbtest"
)

const nobody = "00000000-0000-4000-8000-000000000000"

func newUser(t *testing.T, pool *pgxpool.Pool, name string) string {
	t.Helper()
	var id string
	err := pool.QueryRow(context.Background(),
		"INSERT INTO users (username, display_name, password_hash) VALUES ($1, $1, 'x') RETURNING id", name).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func connect(t *testing.T, pool *pgxpool.Pool, a, b string) {
	t.Helper()
	_, err := pool.Exec(context.Background(),
		"INSERT INTO connections (user_low, user_high) VALUES (least($1::uuid, $2::uuid), greatest($1::uuid, $2::uuid))", a, b)
	if err != nil {
		t.Fatal(err)
	}
}

func disconnect(t *testing.T, pool *pgxpool.Pool, a, b string) {
	t.Helper()
	_, err := pool.Exec(context.Background(),
		"UPDATE connections SET removed_at = now() WHERE user_low = least($1::uuid, $2::uuid) AND user_high = greatest($1::uuid, $2::uuid)", a, b)
	if err != nil {
		t.Fatal(err)
	}
}

func countCalls(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), "SELECT count(*) FROM calls").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func setup(t *testing.T) (*Store, *pgxpool.Pool) {
	pool := dbtest.Migrated(t)
	return NewStore(pool), pool
}

// pair makes two connected users.
func pair(t *testing.T, pool *pgxpool.Pool, a, b string) (string, string) {
	t.Helper()
	x, y := newUser(t, pool, a), newUser(t, pool, b)
	connect(t, pool, x, y)
	return x, y
}

func start(t *testing.T, s *Store, from, to string) Call {
	t.Helper()
	c, err := s.Start(context.Background(), "", from, to)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// answered starts a call and has the callee accept it.
func answered(t *testing.T, s *Store, caller, callee string) Call {
	t.Helper()
	c := start(t, s, caller, callee)
	got, err := s.Accept(context.Background(), c.ID, callee)
	if err != nil || got.State != StateConnecting {
		t.Fatalf("accept: %+v %v", got, err)
	}
	return got
}

// live starts a call and brings the media of both people up.
func live(t *testing.T, s *Store, caller, callee string) Call {
	t.Helper()
	c := answered(t, s, caller, callee)
	for _, who := range []string{caller, callee} {
		got, err := s.MediaState(context.Background(), c.ID, who, MediaConnected)
		if err != nil {
			t.Fatal(err)
		}
		c = got
	}
	if c.State != StateActive {
		t.Fatalf("want active, got %+v", c)
	}
	return c
}

func overdue(t *testing.T, pool *pgxpool.Pool, callID string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), "UPDATE calls SET state_deadline = now() - interval '200 milliseconds' WHERE id = $1", callID); err != nil {
		t.Fatal(err)
	}
}

func stored(t *testing.T, pool *pgxpool.Pool, callID string) string {
	t.Helper()
	var s string
	if err := pool.QueryRow(context.Background(), "SELECT state || '/' || coalesce(end_reason, '') FROM calls WHERE id = $1", callID).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func label(c Call) string { return c.State + "/" + c.EndReason }

func countEvents(t *testing.T, pool *pgxpool.Pool, callID, kind string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), "SELECT count(*) FROM call_events WHERE call_id = $1 AND kind = $2", callID, kind).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// together runs both functions as close to the same instant as Go allows.
func together(a, b func()) {
	var wg sync.WaitGroup
	gun := make(chan struct{})
	for _, f := range []func(){a, b} {
		wg.Go(func() {
			<-gun
			f()
		})
	}
	close(gun)
	wg.Wait()
}

func TestTwoPeopleCallingOneUserAtOnceRingOnlyOnce(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	for i := range 20 {
		ravi := newUser(t, pool, fmt.Sprintf("ravi_%d", i))
		meena := newUser(t, pool, fmt.Sprintf("meena_%d", i))
		john := newUser(t, pool, fmt.Sprintf("john_%d", i))
		connect(t, pool, meena, ravi)
		connect(t, pool, john, ravi)
		var c1, c2 Call
		var e1, e2 error
		together(
			func() { c1, e1 = s.Start(ctx, "", meena, ravi) },
			func() { c2, e2 = s.Start(ctx, "", john, ravi) })
		if e1 != nil || e2 != nil {
			t.Fatalf("round %d: %v / %v", i, e1, e2)
		}
		got := map[string]int{label(c1): 1}
		got[label(c2)]++
		if got["ringing/"] != 1 || got["ended/busy"] != 1 {
			t.Fatalf("round %d: want one ringing and one busy, got %v", i, got)
		}
	}
}

func TestTwoUsersCallingEachOtherAtOnceGiveOneCallAndNoDeadlock(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	for i := range 20 {
		a, b := pair(t, pool, fmt.Sprintf("a_%d", i), fmt.Sprintf("b_%d", i))
		var c1, c2 Call
		var e1, e2 error
		together(
			func() { c1, e1 = s.Start(ctx, "", a, b) },
			func() { c2, e2 = s.Start(ctx, "", b, a) })
		oneRang := (e1 == nil && c1.State == StateRinging && errors.Is(e2, ErrCallerBusy)) ||
			(e2 == nil && c2.State == StateRinging && errors.Is(e1, ErrCallerBusy))
		if !oneRang {
			t.Fatalf("round %d: %+v %v / %+v %v", i, c1, e1, c2, e2)
		}
	}
}

func TestAUserBeingRungCannotStartACall(t *testing.T) {
	s, pool := setup(t)
	ravi, meena := pair(t, pool, "ravi", "meena")
	asha := newUser(t, pool, "asha")
	connect(t, pool, ravi, asha)
	start(t, s, meena, ravi)
	if _, err := s.Start(context.Background(), "", ravi, asha); !errors.Is(err, ErrCallerBusy) {
		t.Fatalf("want ErrCallerBusy, got %v", err)
	}
}

func TestEndingACallFreesBothUsersEvenIfTheCodeForgets(t *testing.T) {
	s, pool := setup(t)
	ravi, meena := pair(t, pool, "ravi", "meena")
	first := start(t, s, meena, ravi)
	// Deliberately touch only the call row, as buggy code would.
	if _, err := pool.Exec(context.Background(), "UPDATE calls SET state='ended', end_reason='completed', ended_at=now() WHERE id=$1", first.ID); err != nil {
		t.Fatal(err)
	}
	if again := start(t, s, meena, ravi); again.State != StateRinging {
		t.Fatalf("both users must be free again, got %+v", again)
	}
}

func TestAnEndedCallCannotComeBack(t *testing.T) {
	s, pool := setup(t)
	ravi, meena := pair(t, pool, "ravi", "meena")
	c := start(t, s, meena, ravi)
	overdue(t, pool, c.ID)
	if _, err := s.ExpireDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, err := pool.Exec(context.Background(), "UPDATE calls SET state='ringing', end_reason=NULL, ended_at=NULL WHERE id=$1", c.ID)
	if err == nil {
		t.Fatal("the database let an ended call ring again")
	}
}

func TestAcceptInTimeConnectsAndARepeatIsHarmless(t *testing.T) {
	s, pool := setup(t)
	ravi, meena := pair(t, pool, "ravi", "meena")
	c := start(t, s, meena, ravi)
	for range 2 {
		got, err := s.Accept(context.Background(), c.ID, ravi)
		if err != nil || got.State != StateConnecting {
			t.Fatalf("want connecting, got %+v %v", got, err)
		}
	}
	if n := countEvents(t, pool, c.ID, "accepted"); n != 1 {
		t.Fatalf("a repeated accept must change nothing, got %d accepted events", n)
	}
}

func TestAcceptAfterTheDeadlineIsMissedEvenIfNoTimerRan(t *testing.T) {
	s, pool := setup(t)
	ravi, meena := pair(t, pool, "ravi", "meena")
	c := start(t, s, meena, ravi)
	overdue(t, pool, c.ID)
	got, err := s.Accept(context.Background(), c.ID, ravi)
	if err != nil || got.State != StateEnded || got.EndReason != ReasonMissed {
		t.Fatalf("want ended/missed, got %+v %v", got, err)
	}
	if countEvents(t, pool, c.ID, "accepted") != 0 || countEvents(t, pool, c.ID, "missed") != 1 {
		t.Fatal("want no accepted event and exactly one missed event")
	}
}

func TestOnlyThePeopleInACallCanTouchIt(t *testing.T) {
	s, pool := setup(t)
	ravi, meena := pair(t, pool, "ravi", "meena")
	john := newUser(t, pool, "john")
	c := start(t, s, meena, ravi)
	ctx := context.Background()
	for name, f := range map[string]func() (Call, error){
		"accept":  func() (Call, error) { return s.Accept(ctx, c.ID, john) },
		"decline": func() (Call, error) { return s.Decline(ctx, c.ID, john) },
		"cancel":  func() (Call, error) { return s.Cancel(ctx, c.ID, john) },
		"end":     func() (Call, error) { return s.End(ctx, c.ID, john) },
		"media":   func() (Call, error) { return s.MediaState(ctx, c.ID, john, MediaConnected) },
		"unknown": func() (Call, error) { return s.Accept(ctx, nobody, ravi) },
		"garbage": func() (Call, error) { return s.Accept(ctx, "not-a-uuid", ravi) },
	} {
		if _, err := f(); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s by a stranger: want ErrNotFound, got %v", name, err)
		}
	}
	if got := stored(t, pool, c.ID); got != "ringing/" {
		t.Fatalf("a stranger changed the call: %s", got)
	}
	if got, err := s.Accept(ctx, c.ID, meena); err != nil || got.State != StateRinging {
		t.Fatalf("the caller cannot accept her own call: %+v %v", got, err)
	}
}

// A restarted server has no memory: a new Store must decide everything from the saved deadlines.
func TestAfterARestartOverdueCallsEndAndOthersKeepTheirDeadline(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	amy, bob := pair(t, pool, "amy", "bob")
	cat, dan := pair(t, pool, "cat", "dan")
	late := start(t, s, amy, bob)
	early := start(t, s, cat, dan)
	overdue(t, pool, late.ID)
	deadline := func() (d time.Time) {
		if err := pool.QueryRow(ctx, "SELECT state_deadline FROM calls WHERE id=$1", early.ID).Scan(&d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	before := deadline()

	ended, err := NewStore(pool).ExpireDue(ctx)
	if err != nil || len(ended) != 1 || ended[0].ID != late.ID {
		t.Fatalf("want exactly the overdue call to end, got %+v %v", ended, err)
	}
	if !deadline().Equal(before) {
		t.Fatal("a restart must not move a deadline")
	}
}

func TestOnlyConnectedPeopleCanCallEachOther(t *testing.T) {
	s, pool := setup(t)
	ravi, meena := newUser(t, pool, "ravi"), newUser(t, pool, "meena")
	if _, err := s.Start(context.Background(), "", meena, ravi); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("want ErrNotConnected, got %v", err)
	}
	if n := countCalls(t, pool); n != 0 {
		t.Fatalf("a refused call must leave nothing behind, found %d call rows", n)
	}
}

func TestACallToSomethingThatIsNotAUserIdIsRefusedLikeAStranger(t *testing.T) {
	s, pool := setup(t)
	meena := newUser(t, pool, "meena")
	for _, to := range []string{"", "ravi", "not-a-uuid", nobody, "'; drop table users; --"} {
		if _, err := s.Start(context.Background(), "", meena, to); !errors.Is(err, ErrNotConnected) {
			t.Errorf("to %q: want ErrNotConnected, got %v", to, err)
		}
	}
}

func TestAStrangerCannotLearnThatSomeoneIsBusy(t *testing.T) {
	s, pool := setup(t)
	ravi, meena := pair(t, pool, "ravi", "meena")
	john := newUser(t, pool, "john")
	start(t, s, meena, ravi)
	before := countCalls(t, pool)
	// Ravi is busy. A connected person is told so; a stranger must get the same answer as for anyone else.
	if _, err := s.Start(context.Background(), "", john, ravi); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("want ErrNotConnected, got %v", err)
	}
	if countCalls(t, pool) != before {
		t.Fatal("a stranger's attempt created a call row")
	}
}

func TestRemovingAConnectionBlocksCallsBothWaysAndAddingItAgainRestoresThem(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	ravi, meena := pair(t, pool, "ravi", "meena")
	first := live(t, s, meena, ravi)
	if _, err := s.End(ctx, first.ID, ravi); err != nil {
		t.Fatal(err)
	}

	disconnect(t, pool, ravi, meena)
	for _, p := range [][2]string{{meena, ravi}, {ravi, meena}} {
		if _, err := s.Start(ctx, "", p[0], p[1]); !errors.Is(err, ErrNotConnected) {
			t.Fatalf("want ErrNotConnected, got %v", err)
		}
	}
	if _, err := pool.Exec(ctx, "UPDATE connections SET removed_at = NULL"); err != nil {
		t.Fatal(err)
	}
	if again := start(t, s, ravi, meena); again.State != StateRinging {
		t.Fatalf("want ringing after reconnecting, got %+v", again)
	}
}

func TestAcceptAndCancelAtTheSameMomentHaveExactlyOneWinner(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	for i := range 30 {
		caller, callee := pair(t, pool, fmt.Sprintf("caller_%d", i), fmt.Sprintf("callee_%d", i))
		c := start(t, s, caller, callee)
		var got1, got2 Call
		var e1, e2 error
		together(
			func() { got1, e1 = s.Accept(ctx, c.ID, callee) },
			func() { got2, e2 = s.Cancel(ctx, c.ID, caller) })
		final := stored(t, pool, c.ID)
		if e1 != nil || e2 != nil || (final != "connecting/" && final != "ended/cancelled") {
			t.Fatalf("round %d: %v %v final %s", i, e1, e2, final)
		}
		// Whoever lost must be told what really happened, not what they asked for.
		if label(got1) != final || label(got2) != final {
			t.Fatalf("round %d: accept was told %s, cancel was told %s, the call is %s", i, label(got1), label(got2), final)
		}
	}
}

func TestAcceptRacingTheSweeperAfterTheDeadlineAlwaysLoses(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	for i := range 30 {
		caller, callee := pair(t, pool, fmt.Sprintf("caller_%d", i), fmt.Sprintf("callee_%d", i))
		c := start(t, s, caller, callee)
		overdue(t, pool, c.ID)
		var got Call
		var e1, e2 error
		together(
			func() { got, e1 = s.Accept(ctx, c.ID, callee) },
			func() { _, e2 = s.ExpireDue(ctx) })
		if e1 != nil || e2 != nil || stored(t, pool, c.ID) != "ended/missed" || label(got) != "ended/missed" {
			t.Fatalf("round %d: %v %v stored %s, accept was told %s", i, e1, e2, stored(t, pool, c.ID), label(got))
		}
	}
}

func TestDeclineCancelAndEnd(t *testing.T) {
	ctx := context.Background()
	t.Run("the callee declines and both are free again", func(t *testing.T) {
		s, pool := setup(t)
		ravi, meena := pair(t, pool, "ravi", "meena")
		c := start(t, s, meena, ravi)
		for range 2 {
			if got, err := s.Decline(ctx, c.ID, ravi); err != nil || label(got) != "ended/declined" {
				t.Fatalf("want ended/declined, got %+v %v", got, err)
			}
		}
		if countEvents(t, pool, c.ID, "declined") != 1 {
			t.Fatal("a repeated decline must not record a second event")
		}
		if again := start(t, s, meena, ravi); again.State != StateRinging {
			t.Fatalf("both must be free, got %+v", again)
		}
	})
	t.Run("the wrong person or the wrong moment changes nothing", func(t *testing.T) {
		s, pool := setup(t)
		ravi, meena := pair(t, pool, "ravi", "meena")
		c := start(t, s, meena, ravi)
		if got, _ := s.Decline(ctx, c.ID, meena); got.State != StateRinging {
			t.Fatalf("the caller cannot decline: %+v", got)
		}
		if got, _ := s.Cancel(ctx, c.ID, ravi); got.State != StateRinging {
			t.Fatalf("the callee cannot cancel: %+v", got)
		}
		s.Accept(ctx, c.ID, ravi)
		if got, _ := s.Decline(ctx, c.ID, ravi); got.State != StateConnecting {
			t.Fatalf("decline after accept must not apply: %+v", got)
		}
		if got, _ := s.Cancel(ctx, c.ID, meena); got.State != StateConnecting {
			t.Fatalf("cancel after accept must not apply: %+v", got)
		}
	})
	t.Run("the caller cancels while it rings", func(t *testing.T) {
		s, pool := setup(t)
		ravi, meena := pair(t, pool, "ravi", "meena")
		c := start(t, s, meena, ravi)
		if got, err := s.Cancel(ctx, c.ID, meena); err != nil || label(got) != "ended/cancelled" {
			t.Fatalf("want ended/cancelled, got %+v %v", got, err)
		}
		if got, _ := s.Accept(ctx, c.ID, ravi); label(got) != "ended/cancelled" {
			t.Fatalf("a late accept is answered with the real end: %+v", got)
		}
	})
	t.Run("a late decline is a missed call", func(t *testing.T) {
		s, pool := setup(t)
		ravi, meena := pair(t, pool, "ravi", "meena")
		c := start(t, s, meena, ravi)
		overdue(t, pool, c.ID)
		if got, _ := s.Decline(ctx, c.ID, ravi); label(got) != "ended/missed" {
			t.Fatalf("want ended/missed, got %+v", got)
		}
	})
	t.Run("hanging up before the media is up counts as cancelled, by either side", func(t *testing.T) {
		for _, hangsUp := range []string{"caller", "callee"} {
			s, pool := setup(t)
			ravi, meena := pair(t, pool, "ravi", "meena")
			c := answered(t, s, meena, ravi)
			who := map[string]string{"caller": meena, "callee": ravi}[hangsUp]
			if got, err := s.End(ctx, c.ID, who); err != nil || label(got) != "ended/cancelled" {
				t.Fatalf("%s: want ended/cancelled, got %+v %v", hangsUp, got, err)
			}
		}
	})
	t.Run("hanging up a live call completes it and a repeat is harmless", func(t *testing.T) {
		s, pool := setup(t)
		ravi, meena := pair(t, pool, "ravi", "meena")
		c := live(t, s, meena, ravi)
		for _, who := range []string{ravi, meena} {
			if got, err := s.End(ctx, c.ID, who); err != nil || label(got) != "ended/completed" {
				t.Fatalf("want ended/completed, got %+v %v", got, err)
			}
		}
		if countEvents(t, pool, c.ID, "completed") != 1 {
			t.Fatal("one hang-up, one event")
		}
	})
	t.Run("hanging up a call that is still ringing does nothing: use cancel or decline", func(t *testing.T) {
		s, pool := setup(t)
		ravi, meena := pair(t, pool, "ravi", "meena")
		c := start(t, s, meena, ravi)
		if got, _ := s.End(ctx, c.ID, meena); got.State != StateRinging {
			t.Fatalf("got %+v", got)
		}
	})
}

func TestMediaMovesTheCallThroughActiveReconnectingAndBack(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	ravi, meena := pair(t, pool, "ravi", "meena")
	c := answered(t, s, meena, ravi)

	if got, _ := s.MediaState(ctx, c.ID, ravi, MediaConnected); got.State != StateConnecting {
		t.Fatalf("one side up is not enough: %+v", got)
	}
	if got, _ := s.MediaState(ctx, c.ID, meena, MediaConnected); got.State != StateActive {
		t.Fatalf("both up must be active: %+v", got)
	}
	var deadline *time.Time
	if err := pool.QueryRow(ctx, "SELECT state_deadline FROM calls WHERE id = $1", c.ID).Scan(&deadline); err != nil || deadline != nil {
		t.Fatalf("an active call has no deadline: %v %v", deadline, err)
	}

	if got, _ := s.MediaState(ctx, c.ID, meena, MediaLost); got.State != StateReconnecting {
		t.Fatalf("a lost side must make it reconnecting: %+v", got)
	}
	if err := pool.QueryRow(ctx, "SELECT state_deadline FROM calls WHERE id = $1", c.ID).Scan(&deadline); err != nil || deadline == nil {
		t.Fatalf("reconnecting needs a deadline: %v %v", deadline, err)
	}
	if got, _ := s.MediaState(ctx, c.ID, meena, MediaConnecting); got.State != StateReconnecting {
		t.Fatalf("still trying: %+v", got)
	}
	if got, _ := s.MediaState(ctx, c.ID, meena, MediaConnected); got.State != StateActive {
		t.Fatalf("restored must be active: %+v", got)
	}
	if countEvents(t, pool, c.ID, "restored") != 1 || countEvents(t, pool, c.ID, "reconnecting") != 1 {
		t.Fatal("want one reconnecting and one restored event")
	}
	if _, err := s.MediaState(ctx, c.ID, meena, "great"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("want ErrInvalid, got %v", err)
	}
}

func TestMediaReportsBeforeTheCallIsAnsweredAreIgnored(t *testing.T) {
	s, pool := setup(t)
	ravi, meena := pair(t, pool, "ravi", "meena")
	c := start(t, s, meena, ravi)
	if got, _ := s.MediaState(context.Background(), c.ID, ravi, MediaConnected); got.State != StateRinging {
		t.Fatalf("got %+v", got)
	}
	var m string
	if err := pool.QueryRow(context.Background(), "SELECT media_state FROM call_participants WHERE call_id = $1 AND user_id = $2", c.ID, ravi).Scan(&m); err != nil || m != "idle" {
		t.Fatalf("media state must stay idle while ringing, got %q %v", m, err)
	}
}

func TestAMediaReportAfterTheConnectDeadlineDoesNotMakeTheCallActive(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	ravi, meena := pair(t, pool, "ravi", "meena")
	c := answered(t, s, meena, ravi)
	s.MediaState(ctx, c.ID, ravi, MediaConnected)
	overdue(t, pool, c.ID)
	if got, _ := s.MediaState(ctx, c.ID, meena, MediaConnected); label(got) != "ended/failed" {
		t.Fatalf("want ended/failed, got %+v", got)
	}
}

func TestTheSweeperEndsEachWaitingStateForItsOwnReason(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	a1, a2 := pair(t, pool, "amy", "abe")
	b1, b2 := pair(t, pool, "bea", "ben")
	c1, c2 := pair(t, pool, "cat", "cal")
	d1, d2 := pair(t, pool, "dee", "dan")
	e1, e2 := pair(t, pool, "eva", "eli")
	ringing := start(t, s, a1, a2)
	connecting := answered(t, s, b1, b2)
	reconnecting := live(t, s, c1, c2)
	s.MediaState(ctx, reconnecting.ID, c1, MediaLost)
	active := live(t, s, d1, d2)
	notYet := start(t, s, e1, e2)
	for _, c := range []Call{ringing, connecting, reconnecting} {
		overdue(t, pool, c.ID)
	}

	ended, err := s.ExpireDue(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range ended {
		got[c.ID] = c.EndReason
		if c.CallerID == "" || c.CalleeID == "" {
			t.Errorf("the people to tell are missing: %+v", c)
		}
	}
	want := map[string]string{ringing.ID: "missed", connecting.ID: "failed", reconnecting.ID: "dropped"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if stored(t, pool, active.ID) != "active/" || stored(t, pool, notYet.ID) != "ringing/" {
		t.Fatal("calls that are not overdue must be left alone")
	}
	if again, err := s.ExpireDue(ctx); err != nil || len(again) != 0 {
		t.Fatalf("a second sweep must find nothing: %+v %v", again, err)
	}
	if free := start(t, s, a1, a2); free.State != StateRinging {
		t.Fatalf("an expired call must free its people: %+v", free)
	}
}

func TestStartingWithTheSameRequestIdReturnsTheSameCall(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	ravi, meena := pair(t, pool, "ravi", "meena")
	first, err := s.Start(ctx, "req-1", meena, ravi)
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.Start(ctx, "req-1", meena, ravi)
	if err != nil || again.ID != first.ID || again.State != StateRinging {
		t.Fatalf("a retry must return the same call, got %+v %v", again, err)
	}
	if n := countCalls(t, pool); n != 1 {
		t.Fatalf("want one call, got %d", n)
	}
	if _, err := s.Start(ctx, "req-2", meena, ravi); !errors.Is(err, ErrCallerBusy) {
		t.Fatalf("a different request while in a call is busy, got %v", err)
	}
	s.Cancel(ctx, first.ID, meena)
	if later, err := s.Start(ctx, "req-1", meena, ravi); err != nil || later.ID != first.ID || later.State != StateEnded {
		t.Fatalf("a late retry is told how the call really ended: %+v %v", later, err)
	}
	if _, err := s.Start(ctx, string(make([]byte, 65)), meena, ravi); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a request id over 64 characters must be refused, got %v", err)
	}
}

func TestTheSameRequestIdFromTwoPeopleOrTwiceAtOnceIsHandledSeparately(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	for i := range 20 {
		a, b := pair(t, pool, fmt.Sprintf("amy_%d", i), fmt.Sprintf("bob_%d", i))
		var c1, c2 Call
		var e1, e2 error
		together(
			func() { c1, e1 = s.Start(ctx, "same", a, b) },
			func() { c2, e2 = s.Start(ctx, "same", a, b) })
		if e1 != nil || e2 != nil || c1.ID == "" || c1.ID != c2.ID {
			t.Fatalf("round %d: two copies of one request must give one call: %+v %v / %+v %v", i, c1, e1, c2, e2)
		}
	}
	// The id belongs to the person who sent it.
	x, y := pair(t, pool, "xavier", "yara")
	z, w := pair(t, pool, "zane", "wren")
	cx, ex := s.Start(ctx, "shared", x, y)
	cz, ez := s.Start(ctx, "shared", z, w)
	if ex != nil || ez != nil || cx.ID == cz.ID {
		t.Fatalf("different people with the same id are different requests: %+v %v / %+v %v", cx, ex, cz, ez)
	}
}

func TestARetriedBusyAnswerIsTheSameBusyCall(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	ravi, meena := pair(t, pool, "ravi", "meena")
	john := newUser(t, pool, "john")
	connect(t, pool, john, ravi)
	start(t, s, meena, ravi)
	first, err := s.Start(ctx, "r1", john, ravi)
	if err != nil || label(first) != "ended/busy" {
		t.Fatalf("got %+v %v", first, err)
	}
	again, err := s.Start(ctx, "r1", john, ravi)
	if err != nil || again.ID != first.ID {
		t.Fatalf("the retry must return the same busy call: %+v %v", again, err)
	}
	if n := countCalls(t, pool); n != 2 {
		t.Fatalf("want the ringing call and one busy call, got %d", n)
	}
}

func TestOldRequestIdsAreForgotten(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	ravi, meena := pair(t, pool, "ravi", "meena")
	first, _ := s.Start(ctx, "old", meena, ravi)
	s.Cancel(ctx, first.ID, meena)
	if n, err := s.PurgeRequests(ctx); err != nil || n != 0 {
		t.Fatalf("a fresh request must be kept: %d %v", n, err)
	}
	if _, err := pool.Exec(ctx, "UPDATE start_requests SET created_at = now() - interval '25 hours'"); err != nil {
		t.Fatal(err)
	}
	if n, err := s.PurgeRequests(ctx); err != nil || n != 1 {
		t.Fatalf("an old request must go: %d %v", n, err)
	}
	if again, err := s.Start(ctx, "old", meena, ravi); err != nil || again.ID == first.ID {
		t.Fatalf("a forgotten id starts a new call: %+v %v", again, err)
	}
}

func TestOpenAndGetShowACallOnlyToItsPeople(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	ravi, meena := pair(t, pool, "ravi", "meena")
	john := newUser(t, pool, "john")
	if v, err := s.Open(ctx, meena); err != nil || v != nil {
		t.Fatalf("nobody is in a call yet: %+v %v", v, err)
	}
	c := start(t, s, meena, ravi)

	mine, err := s.Open(ctx, meena)
	if err != nil || mine == nil || mine.ID != c.ID || mine.Role != "caller" || mine.PeerID != ravi || mine.PeerName != "ravi" || mine.Deadline == nil {
		t.Fatalf("caller view: %+v %v", mine, err)
	}
	theirs, err := s.Open(ctx, ravi)
	if err != nil || theirs == nil || theirs.Role != "callee" || theirs.PeerID != meena || theirs.CallerID != meena || theirs.CalleeID != ravi {
		t.Fatalf("callee view: %+v %v", theirs, err)
	}
	for name, f := range map[string]func() error{
		"a stranger":   func() error { _, err := s.Get(ctx, c.ID, john); return err },
		"unknown id":   func() error { _, err := s.Get(ctx, nobody, ravi); return err },
		"not a number": func() error { _, err := s.Get(ctx, "x", ravi); return err },
	} {
		if err := f(); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: want ErrNotFound, got %v", name, err)
		}
	}

	overdue(t, pool, c.ID)
	if v, err := s.Open(ctx, ravi); err != nil || v != nil {
		t.Fatalf("an overdue call is not open, even before the sweeper runs: %+v %v", v, err)
	}
	if v, err := s.Get(ctx, c.ID, ravi); err != nil || label(v.Call) != "ended/missed" || v.Deadline != nil {
		t.Fatalf("Get must say how it ended: %+v %v", v, err)
	}
}

func TestAfterARestartARunningCallMustBeJoinedAgainOrItEnds(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	a, b := pair(t, pool, "ann", "ben")
	c, d := pair(t, pool, "cat", "dan")
	e, f := pair(t, pool, "eve", "fay")
	g, h := pair(t, pool, "gus", "hal")
	active := live(t, s, a, b)
	connecting := answered(t, s, c, d)
	ringing := start(t, s, e, f)
	waiting := live(t, s, g, h)
	if _, err := s.MediaState(ctx, waiting.ID, g, MediaLost); err != nil {
		t.Fatal(err)
	}
	overdue(t, pool, waiting.ID) // its time to come back ran out while the server was down

	n, err := s.RecoverAfterRestart(ctx)
	if err != nil || n != 3 {
		t.Fatalf("three calls had media: %d %v", n, err)
	}
	if ended, err := s.ExpireDue(ctx); err != nil || len(ended) != 0 {
		t.Fatalf("nobody had a chance to come back yet: %v %v", ended, err)
	}
	for call, want := range map[string]string{active.ID: "reconnecting/", waiting.ID: "reconnecting/", connecting.ID: "connecting/", ringing.ID: "ringing/"} {
		if got := stored(t, pool, call); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	after, err := s.Get(ctx, active.ID, a)
	if err != nil || after.MediaRoom == active.MediaRoom {
		t.Fatalf("a phone must see a new room, or it keeps its dead connection: %v %q", err, after.MediaRoom)
	}

	// One phone back is not enough: what both reported before the restart no longer counts.
	if got, err := s.MediaByRoom(ctx, after.MediaRoom, strings.ReplaceAll(a, "-", ""), true); err != nil || got.State != StateReconnecting {
		t.Fatalf("one of two: %+v %v", got, err)
	}
	if got, err := s.MediaByRoom(ctx, after.MediaRoom, strings.ReplaceAll(b, "-", ""), true); err != nil || got.State != StateActive {
		t.Fatalf("both back: %+v %v", got, err)
	}

	// The other calls never come back: no ghost call remains.
	overdue(t, pool, waiting.ID)
	overdue(t, pool, connecting.ID)
	if _, err := s.ExpireDue(ctx); err != nil {
		t.Fatal(err)
	}
	if got := stored(t, pool, waiting.ID); got != "ended/dropped" {
		t.Fatalf("got %s", got)
	}
	if got := stored(t, pool, connecting.ID); got != "ended/failed" {
		t.Fatalf("got %s", got)
	}
}
