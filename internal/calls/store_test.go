package calls

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"call-app/internal/db/dbtest"
)

const ring = 45 * time.Second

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

func start(t *testing.T, s *Store, from, to string) Call {
	t.Helper()
	c, err := s.Start(context.Background(), from, to, ring)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func overdue(t *testing.T, pool *pgxpool.Pool, callID string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), "UPDATE calls SET state_deadline = now() - interval '200 milliseconds' WHERE id = $1", callID); err != nil {
		t.Fatal(err)
	}
}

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
			func() { c1, e1 = s.Start(ctx, meena, ravi, ring) },
			func() { c2, e2 = s.Start(ctx, john, ravi, ring) })
		if e1 != nil || e2 != nil {
			t.Fatalf("round %d: %v / %v", i, e1, e2)
		}
		got := map[string]int{c1.State + c1.EndReason: 1}
		got[c2.State+c2.EndReason]++
		if got["ringing"] != 1 || got["endedbusy"] != 1 {
			t.Fatalf("round %d: want one ringing and one busy, got %v", i, got)
		}
	}
}

func TestTwoUsersCallingEachOtherAtOnceGiveOneCallAndNoDeadlock(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	for i := range 20 {
		a := newUser(t, pool, fmt.Sprintf("a_%d", i))
		b := newUser(t, pool, fmt.Sprintf("b_%d", i))
		connect(t, pool, a, b)
		var c1, c2 Call
		var e1, e2 error
		together(
			func() { c1, e1 = s.Start(ctx, a, b, ring) },
			func() { c2, e2 = s.Start(ctx, b, a, ring) })
		oneRang := (e1 == nil && c1.State == StateRinging && errors.Is(e2, ErrCallerBusy)) ||
			(e2 == nil && c2.State == StateRinging && errors.Is(e1, ErrCallerBusy))
		if !oneRang {
			t.Fatalf("round %d: %+v %v / %+v %v", i, c1, e1, c2, e2)
		}
	}
}

func TestAUserBeingRungCannotStartACall(t *testing.T) {
	s, pool := setup(t)
	ravi, meena, asha := newUser(t, pool, "ravi"), newUser(t, pool, "meena"), newUser(t, pool, "asha")
	connect(t, pool, meena, ravi)
	connect(t, pool, ravi, asha)
	start(t, s, meena, ravi)
	if _, err := s.Start(context.Background(), ravi, asha, ring); !errors.Is(err, ErrCallerBusy) {
		t.Fatalf("want ErrCallerBusy, got %v", err)
	}
}

func TestEndingACallFreesBothUsersEvenIfTheCodeForgets(t *testing.T) {
	s, pool := setup(t)
	ravi, meena := newUser(t, pool, "ravi"), newUser(t, pool, "meena")
	connect(t, pool, meena, ravi)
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
	ravi, meena := newUser(t, pool, "ravi"), newUser(t, pool, "meena")
	connect(t, pool, meena, ravi)
	c := start(t, s, meena, ravi)
	overdue(t, pool, c.ID)
	if _, err := s.ExpireRinging(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, err := pool.Exec(context.Background(), "UPDATE calls SET state='ringing', end_reason=NULL, ended_at=NULL WHERE id=$1", c.ID)
	if err == nil {
		t.Fatal("the database let an ended call ring again")
	}
}

func TestAcceptInTimeConnectsAndARepeatIsHarmless(t *testing.T) {
	s, pool := setup(t)
	ravi, meena := newUser(t, pool, "ravi"), newUser(t, pool, "meena")
	connect(t, pool, meena, ravi)
	c := start(t, s, meena, ravi)
	for range 2 {
		got, err := s.Accept(context.Background(), c.ID, ravi, 20*time.Second)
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
	ravi, meena := newUser(t, pool, "ravi"), newUser(t, pool, "meena")
	connect(t, pool, meena, ravi)
	c := start(t, s, meena, ravi)
	overdue(t, pool, c.ID)
	got, err := s.Accept(context.Background(), c.ID, ravi, 20*time.Second)
	if err != nil || got.State != StateEnded || got.EndReason != ReasonMissed {
		t.Fatalf("want ended/missed, got %+v %v", got, err)
	}
	if countEvents(t, pool, c.ID, "accepted") != 0 || countEvents(t, pool, c.ID, "missed") != 1 {
		t.Fatal("want no accepted event and exactly one missed event")
	}
}

func TestOnlyTheCalleeCanAccept(t *testing.T) {
	s, pool := setup(t)
	ravi, meena, john := newUser(t, pool, "ravi"), newUser(t, pool, "meena"), newUser(t, pool, "john")
	connect(t, pool, meena, ravi)
	c := start(t, s, meena, ravi)
	for _, who := range []string{meena, john} {
		if _, err := s.Accept(context.Background(), c.ID, who, time.Second); !errors.Is(err, ErrNotFound) {
			t.Fatalf("want ErrNotFound, got %v", err)
		}
	}
	if countEvents(t, pool, c.ID, "accepted") != 0 {
		t.Fatal("someone other than the callee changed the call")
	}
}

// A restarted server has no memory: a new Store must decide everything from the saved deadlines.
func TestAfterARestartOverdueCallsEndAndOthersKeepTheirDeadline(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	amy, bob, cat, dan := newUser(t, pool, "amy"), newUser(t, pool, "bob"), newUser(t, pool, "cat"), newUser(t, pool, "dan")
	connect(t, pool, amy, bob)
	connect(t, pool, cat, dan)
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

	n, err := NewStore(pool).ExpireRinging(ctx)
	if err != nil || n != 1 {
		t.Fatalf("want exactly the overdue call to end, got %d %v", n, err)
	}
	if !deadline().Equal(before) {
		t.Fatal("a restart must not move a deadline")
	}
}

func TestOnlyConnectedPeopleCanCallEachOther(t *testing.T) {
	s, pool := setup(t)
	ravi, meena := newUser(t, pool, "ravi"), newUser(t, pool, "meena")
	if _, err := s.Start(context.Background(), meena, ravi, ring); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("want ErrNotConnected, got %v", err)
	}
	if n := countCalls(t, pool); n != 0 {
		t.Fatalf("a refused call must leave nothing behind, found %d call rows", n)
	}
}

func TestAStrangerCannotLearnThatSomeoneIsBusy(t *testing.T) {
	s, pool := setup(t)
	ravi, meena, john := newUser(t, pool, "ravi"), newUser(t, pool, "meena"), newUser(t, pool, "john")
	connect(t, pool, meena, ravi)
	start(t, s, meena, ravi)
	before := countCalls(t, pool)
	// Ravi is busy. A connected person is told so; a stranger must get the same answer as for anyone else.
	if _, err := s.Start(context.Background(), john, ravi, ring); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("want ErrNotConnected, got %v", err)
	}
	if countCalls(t, pool) != before {
		t.Fatal("a stranger's attempt created a call row")
	}
}

func TestRemovingAConnectionBlocksCallsBothWaysAndAddingItAgainRestoresThem(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	ravi, meena := newUser(t, pool, "ravi"), newUser(t, pool, "meena")
	connect(t, pool, meena, ravi)
	first := start(t, s, meena, ravi)
	if _, err := s.Accept(ctx, first.ID, ravi, time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE calls SET state='ended', end_reason='completed', ended_at=now() WHERE id=$1", first.ID); err != nil {
		t.Fatal(err)
	}

	disconnect(t, pool, ravi, meena)
	for _, pair := range [][2]string{{meena, ravi}, {ravi, meena}} {
		if _, err := s.Start(ctx, pair[0], pair[1], ring); !errors.Is(err, ErrNotConnected) {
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
