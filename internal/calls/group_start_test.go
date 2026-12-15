package calls

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// crowd makes a host and n people who are all connected to the host.
func crowd(t *testing.T, pool *pgxpool.Pool, prefix string, n int) (host string, others []string) {
	t.Helper()
	host = newUser(t, pool, prefix+"host")
	for i := 0; i < n; i++ {
		u := newUser(t, pool, fmt.Sprintf("%s%d", prefix, i))
		connect(t, pool, host, u)
		others = append(others, u)
	}
	return host, others
}

func sorted(ids []string) []string {
	out := slices.Clone(ids)
	slices.Sort(out)
	return out
}

type partRow struct {
	role, status string
	seat         *int
	joined       bool
	deadline     bool
	invitedBy    string
}

func rows(t *testing.T, pool *pgxpool.Pool, callID string) map[string]partRow {
	t.Helper()
	r, err := pool.Query(context.Background(), `
		SELECT user_id, role, status, seat, joined_at IS NOT NULL, invite_deadline IS NOT NULL, coalesce(invited_by::text, '')
		FROM call_participants WHERE call_id = $1`, callID)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	out := map[string]partRow{}
	for r.Next() {
		var id string
		var p partRow
		if err := r.Scan(&id, &p.role, &p.status, &p.seat, &p.joined, &p.deadline, &p.invitedBy); err != nil {
			t.Fatal(err)
		}
		out[id] = p
	}
	return out
}

func startGroup(t *testing.T, s *Store, host string, invitees ...string) GroupCall {
	t.Helper()
	g, err := s.StartGroup(context.Background(), "", host, invitees)
	if err != nil {
		t.Fatalf("StartGroup: %v", err)
	}
	return g
}

// T-STORE-01 (start): the host is in at once, every invitee is an open ringing row, and the call is a group call.
func TestStartingAGroupCallSeatsTheHostAndRingsEveryone(t *testing.T) {
	s, pool := setup(t)
	host, others := crowd(t, pool, "grp", 3)
	g := startGroup(t, s, host, others...)

	if g.State != StateRinging || g.HostID != host || g.Version != 1 || !g.Changed || g.MediaRoom == "" {
		t.Fatalf("answer: %+v", g)
	}
	if !slices.Equal(g.Invited, sorted(others)) || len(g.Busy) != 0 {
		t.Fatalf("invited %v busy %v, want %v and none", g.Invited, g.Busy, sorted(others))
	}

	var kind, hostID string
	var max int
	var version int64
	var left time.Duration
	err := pool.QueryRow(context.Background(), `
		SELECT kind, host_id, max_participants, participants_version, state_deadline - now() FROM calls WHERE id = $1`, g.ID).Scan(&kind, &hostID, &max, &version, &left)
	if err != nil {
		t.Fatal(err)
	}
	if kind != "group" || hostID != host || max != 10 || version != 1 {
		t.Fatalf("call row: %s %s %d %d", kind, hostID, max, version)
	}
	if left < 40*time.Second || left > 46*time.Second {
		t.Fatalf("ringing deadline in %v, want about 45 s", left)
	}

	got := rows(t, pool, g.ID)
	if len(got) != 4 {
		t.Fatalf("%d participant rows, want 4", len(got))
	}
	h := got[host]
	if h.role != "host" || h.status != "joined" || h.seat == nil || *h.seat != 0 || !h.joined || h.deadline {
		t.Fatalf("host row: %+v", h)
	}
	for _, o := range others {
		p := got[o]
		if p.role != "member" || p.status != "invited" || p.seat != nil || p.joined || !p.deadline || p.invitedBy != host {
			t.Fatalf("invitee row: %+v (an invited person has no seat and no join time, a deadline and an inviter)", p)
		}
	}
	for _, who := range append(others, host) {
		if busy, _ := s.hasOpenCall(context.Background(), who); !busy {
			t.Fatalf("%s must be busy while the call rings", who)
		}
	}
}

// T-SEC-05: a person who is not a connection is refused the same way whether they exist, are busy or are made up,
// and that is decided before anything about busy is looked at.
func TestAStrangerInTheListRefusesTheWholeCallWithoutRevealingAnything(t *testing.T) {
	s, pool := setup(t)
	host, others := crowd(t, pool, "grp", 2)
	free := newUser(t, pool, "stranger")
	busyStranger, other := pair(t, pool, "bsy", "bop")
	_ = other
	if _, err := s.Start(context.Background(), "", busyStranger, other); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for name, who := range map[string]string{"free stranger": free, "busy stranger": busyStranger, "made up": nobody, "not an id": "x"} {
		_, err := s.StartGroup(ctx, "", host, []string{others[0], others[1], who})
		if !errors.Is(err, ErrNotConnected) {
			t.Fatalf("%s: %v, want ErrNotConnected", name, err)
		}
	}
	// the call that was started for the busy stranger's own 1:1 is the only one
	if n := countCalls(t, pool); n != 1 {
		t.Fatalf("%d calls exist, a refused request must create none", n)
	}
	// a connection that was removed is a stranger too
	disconnect(t, pool, host, others[0])
	if _, err := s.StartGroup(ctx, "", host, others); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("removed connection: %v", err)
	}
}

// T-STORE-03 (start): a busy invitee is not rung and is reported; the call goes on with the rest.
func TestABusyInviteeIsReportedAndNotRung(t *testing.T) {
	s, pool := setup(t)
	host, others := crowd(t, pool, "grp", 3)
	z := newUser(t, pool, "zed")
	connect(t, pool, others[0], z)
	elsewhere := start(t, s, z, others[0]) // others[0] is being rung by someone else

	g := startGroup(t, s, host, others...)
	if !slices.Equal(g.Invited, sorted(others[1:])) || !slices.Equal(g.Busy, []string{others[0]}) {
		t.Fatalf("invited %v busy %v", g.Invited, g.Busy)
	}
	if _, in := rows(t, pool, g.ID)[others[0]]; in {
		t.Fatal("a busy person must have no row in the group call")
	}
	if v, err := s.Get(context.Background(), elsewhere.ID, others[0]); err != nil || v.State != StateRinging {
		t.Fatalf("the other call must be untouched: %+v %v", v, err)
	}
	var events int
	pool.QueryRow(context.Background(), `SELECT count(*) FROM call_events WHERE call_id = $1 AND kind = $3 AND actor_id = $2`, g.ID, others[0], EventInviteeBusy).Scan(&events)
	if events != 1 {
		t.Fatalf("busy events for the busy person: %d, want 1", events)
	}
}

func TestIfEveryoneIsBusyTheCallEndsAsBusyAndTheHostIsFree(t *testing.T) {
	s, pool := setup(t)
	host, others := crowd(t, pool, "grp", 2)
	for i, o := range others {
		z := newUser(t, pool, fmt.Sprintf("zed%d", i))
		connect(t, pool, o, z)
		start(t, s, z, o)
	}
	g := startGroup(t, s, host, others...)
	if g.State != StateEnded || g.EndReason != ReasonBusy || len(g.Invited) != 0 || !slices.Equal(g.Busy, sorted(others)) {
		t.Fatalf("%+v", g)
	}
	if busy, _ := s.hasOpenCall(context.Background(), host); busy {
		t.Fatal("the host must be free after an all-busy call")
	}
	// and can start again at once
	if _, err := s.StartGroup(context.Background(), "", host, []string{others[0], others[1]}); err != nil {
		t.Fatalf("second start: %v", err)
	}
}

func TestAHostWhoIsBusyCannotStartAGroupCall(t *testing.T) {
	s, pool := setup(t)
	host, others := crowd(t, pool, "grp", 3)
	start(t, s, host, others[0])
	before := countCalls(t, pool)
	_, err := s.StartGroup(context.Background(), "", host, others[1:])
	if !errors.Is(err, ErrCallerBusy) {
		t.Fatalf("%v, want ErrCallerBusy", err)
	}
	if countCalls(t, pool) != before {
		t.Fatal("a refused start must leave nothing behind")
	}
}

func TestTheListMustHaveTwoToNineDifferentOtherPeople(t *testing.T) {
	s, pool := setup(t)
	host, others := crowd(t, pool, "grp", 10)
	ctx := context.Background()
	cases := map[string]struct {
		list []string
		want error
	}{
		"none":     {nil, ErrInvalid},
		"one":      {others[:1], ErrInvalid},
		"ten":      {others[:10], ErrInvalid},
		"a repeat": {[]string{others[0], others[1], others[0]}, ErrInvalid},
		"the host": {[]string{others[0], host}, ErrSelfCall},
	}
	for name, c := range cases {
		if _, err := s.StartGroup(ctx, "", host, c.list); !errors.Is(err, c.want) {
			t.Fatalf("%s: %v, want %v", name, err, c.want)
		}
	}
	nine := startGroup(t, s, host, others[:9]...) // 9 is allowed: with the host that is the 10
	if len(nine.Invited) != 9 {
		t.Fatalf("nine invitees: %+v", nine)
	}
}

func TestTheSameRequestIdGivesTheSameGroupCallEvenWhenSentTwiceAtOnce(t *testing.T) {
	s, pool := setup(t)
	host, others := crowd(t, pool, "grp", 3)
	ctx := context.Background()
	var wg sync.WaitGroup
	got := make([]GroupCall, 2)
	errs := make([]error, 2)
	for i := range got {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i], errs[i] = s.StartGroup(ctx, "req-1", host, others)
		}()
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil || got[0].ID != got[1].ID {
		t.Fatalf("%+v %v / %+v %v", got[0], errs[0], got[1], errs[1])
	}
	if got[0].Changed == got[1].Changed {
		t.Fatalf("exactly one of the two may report Changed: %v %v", got[0].Changed, got[1].Changed)
	}
	if n := countCalls(t, pool); n != 1 {
		t.Fatalf("%d calls", n)
	}
	again, err := s.StartGroup(ctx, "req-1", host, others)
	if err != nil || again.ID != got[0].ID || again.Changed || !slices.Equal(again.Invited, got[0].Invited) {
		t.Fatalf("a later repeat: %+v %v", again, err)
	}
}

// Two hosts want the same person at the same moment: that person rings once, the other host is told they are busy,
// and nobody deadlocks even when the two lists are in opposite orders.
func TestTwoHostsRacingForTheSamePersonRingItOnce(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	for round := 0; round < 15; round++ {
		h1, o1 := crowd(t, pool, fmt.Sprintf("a%d_", round), 3)
		h2, o2 := crowd(t, pool, fmt.Sprintf("b%d_", round), 3)
		shared := []string{newUser(t, pool, fmt.Sprintf("s%dx", round)), newUser(t, pool, fmt.Sprintf("s%dy", round))}
		for _, u := range shared {
			connect(t, pool, h1, u)
			connect(t, pool, h2, u)
		}
		l1 := append([]string{shared[0], shared[1]}, o1...)
		l2 := append([]string{shared[1], shared[0]}, o2...)
		var wg sync.WaitGroup
		var g1, g2 GroupCall
		var e1, e2 error
		start := make(chan struct{})
		wg.Add(2)
		go func() { defer wg.Done(); <-start; g1, e1 = s.StartGroup(ctx, "", h1, l1) }()
		go func() { defer wg.Done(); <-start; g2, e2 = s.StartGroup(ctx, "", h2, l2) }()
		close(start)
		wg.Wait()
		if e1 != nil || e2 != nil {
			t.Fatalf("round %d: %v / %v", round, e1, e2)
		}
		for _, who := range shared {
			rung := 0
			for _, g := range []GroupCall{g1, g2} {
				if slices.Contains(g.Invited, who) {
					rung++
				}
			}
			var open int
			pool.QueryRow(ctx, `SELECT count(*) FROM call_participants WHERE user_id = $1 AND left_at IS NULL`, who).Scan(&open)
			busy := slices.Contains(g1.Busy, who) != slices.Contains(g2.Busy, who) // told busy to exactly one host
			if rung != 1 || open != 1 || !busy {
				t.Fatalf("round %d: %s rung by %d calls, %d open rows, busy told once: %v (g1 %+v g2 %+v)", round, who, rung, open, busy, g1, g2)
			}
		}
	}
}

// The 1:1 sweeper joins on a caller and a callee. A group call has neither, so without a guard it would end a group call
// at its first deadline and tell nobody. Group calls get their own sweeper rules in G1 item 8.
func TestTheOneToOneSweeperAndRestartLeaveGroupCallsAlone(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	host, others := crowd(t, pool, "grp", 2)
	g := startGroup(t, s, host, others...)
	overdue(t, pool, g.ID)
	ended, err := s.ExpireDue(ctx)
	if err != nil || len(ended) != 0 {
		t.Fatalf("ExpireDue touched %v %v", ended, err)
	}
	var state string
	pool.QueryRow(ctx, `SELECT state FROM calls WHERE id = $1`, g.ID).Scan(&state)
	if state != StateRinging {
		t.Fatalf("the group call is now %q, the 1:1 sweeper must not end it", state)
	}

	pool.Exec(ctx, `UPDATE calls SET state = 'active', state_deadline = NULL WHERE id = $1`, g.ID)
	var room string
	pool.QueryRow(ctx, `SELECT media_room FROM calls WHERE id = $1`, g.ID).Scan(&room)
	if _, err := s.RecoverAfterRestart(ctx); err != nil {
		t.Fatal(err)
	}
	var state2, room2 string
	pool.QueryRow(ctx, `SELECT state, media_room FROM calls WHERE id = $1`, g.ID).Scan(&state2, &room2)
	if state2 != StateActive || room2 != room {
		t.Fatalf("after a restart the group call is %q in room %q (was active in %q): group recovery is G2", state2, room2, room)
	}
}

// The 1:1 requests do not understand group calls. Whatever they are asked, a group call stays as it was.
func TestTheOneToOneRequestsCannotChangeAGroupCall(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	host, others := crowd(t, pool, "grp", 2)
	g := startGroup(t, s, host, others...)
	for name, f := range map[string]func() error{
		"accept":  func() error { _, err := s.Accept(ctx, g.ID, others[0]); return err },
		"decline": func() error { _, err := s.Decline(ctx, g.ID, others[0]); return err },
		"cancel":  func() error { _, err := s.Cancel(ctx, g.ID, host); return err },
		"end":     func() error { _, err := s.End(ctx, g.ID, host); return err },
		"media":   func() error { _, err := s.MediaState(ctx, g.ID, host, MediaConnected); return err },
	} {
		_ = f() // an error is fine, a change is not
		var state, reason string
		var open int
		pool.QueryRow(ctx, `SELECT state, coalesce(end_reason, '') FROM calls WHERE id = $1`, g.ID).Scan(&state, &reason)
		pool.QueryRow(ctx, `SELECT count(*) FROM call_participants WHERE call_id = $1 AND left_at IS NULL`, g.ID).Scan(&open)
		if state != StateRinging || open != 3 {
			t.Fatalf("after 1:1 %s the group call is %q/%q with %d open people", name, state, reason, open)
		}
	}
}

func TestIdsAreCaseInsensitiveAndAnswersAreLowerCase(t *testing.T) {
	s, pool := setup(t)
	host, others := crowd(t, pool, "grp", 2)
	g, err := s.StartGroup(context.Background(), "", strings.ToUpper(host), []string{strings.ToUpper(others[0]), others[1]})
	if err != nil || g.HostID != host || !slices.Equal(g.Invited, sorted(others)) {
		t.Fatalf("%+v %v", g, err)
	}
}

// A host starting a group that includes X, while X calls the host one to one at the same moment. The 1:1 code takes the
// two people in id order; the group code must take them in the same order or the two requests deadlock (SQLSTATE 40P01).
// Either request may lose with "busy", but neither may fail with an error.
func TestAGroupStartAndACrossingOneToOneCallNeverDeadlock(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	for round := 0; round < 20; round++ {
		host, others := crowd(t, pool, fmt.Sprintf("x%02d_", round), 2)
		// the person who calls the host must have the id that sorts on the other side of the host, so both orders are tried
		x := others[round%2]
		var gErr, cErr error
		var wg sync.WaitGroup
		begin := make(chan struct{})
		wg.Add(2)
		go func() { defer wg.Done(); <-begin; _, gErr = s.StartGroup(ctx, "", host, others) }()
		go func() { defer wg.Done(); <-begin; _, cErr = s.Start(ctx, "", x, host) }()
		close(begin)
		wg.Wait()
		for _, err := range []error{gErr, cErr} {
			if err != nil && !errors.Is(err, ErrCallerBusy) {
				t.Fatalf("round %d: group start: %v / one to one: %v", round, gErr, cErr)
			}
		}
		// whatever happened, nobody is in two calls and nobody is left stuck
		var twice int
		pool.QueryRow(ctx, `SELECT count(*) FROM (SELECT user_id FROM call_participants WHERE left_at IS NULL GROUP BY user_id HAVING count(*) > 1) d`).Scan(&twice)
		if twice != 0 {
			t.Fatalf("round %d: %d people are in two calls", round, twice)
		}
		pool.Exec(ctx, `UPDATE calls SET state='ended', end_reason='cancelled', ended_at=now() WHERE state <> 'ended'`)
	}
}
