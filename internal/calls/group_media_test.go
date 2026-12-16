package calls

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// media is one person's media state and whether their loss clock runs.
func media(t *testing.T, pool *pgxpool.Pool, callID, userID string) (state string, lost bool) {
	t.Helper()
	if err := pool.QueryRow(context.Background(),
		"SELECT media_state, lost_at IS NOT NULL FROM call_participants WHERE call_id = $1 AND user_id = $2", callID, userID).Scan(&state, &lost); err != nil {
		t.Fatal(err)
	}
	return
}

func room(t *testing.T, pool *pgxpool.Pool, callID string) (r string) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), "SELECT media_room FROM calls WHERE id = $1", callID).Scan(&r); err != nil {
		t.Fatal(err)
	}
	return
}

func sfuName(userID string) string { return strings.ReplaceAll(userID, "-", "") }

func TestAJoinedPersonWhoNeverSendsIsDroppedOnlyWhenAMediaServerListens(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()

	without, quietHost, _ := accepted(t, s, pool, "quiet", 2, 1)
	if state, lost := media(t, pool, without.ID, quietHost); state != "idle" || lost {
		t.Errorf("without a media server nobody is on the clock: %s, %v", state, lost)
	}

	s.AwaitMedia = true
	g, host2, o := accepted(t, s, pool, "await", 2, 1)
	for who, u := range map[string]string{"host": host2, "guest": o[0]} {
		if state, lost := media(t, pool, g.ID, u); state != MediaConnecting || !lost {
			t.Errorf("%s: joined with %s, clock %v; want connecting and running", who, state, lost)
		}
	}
	if state, lost := media(t, pool, g.ID, o[1]); state != "idle" || lost {
		t.Errorf("an invited person has no media yet: %s, %v", state, lost)
	}
	// the host sends, the guest never does
	if _, err := s.GroupMediaByRoom(ctx, room(t, pool, g.ID), sfuName(host2), true); err != nil {
		t.Fatal(err)
	}
	lostAgo(t, pool, g.ID, o[0], 31)
	if _, err := s.ExpireGroups(ctx); err != nil {
		t.Fatal(err)
	}
	if st := rows(t, pool, g.ID)[o[0]].status; st != "dropped" {
		t.Errorf("the silent guest is %s, want dropped", st)
	}
	if st := rows(t, pool, g.ID)[host2].status; st != "joined" {
		t.Errorf("the host who sends is %s", st)
	}
}

func TestWhatTheMediaServerSeesMovesOnlyThatPersonAndRaisesTheVersionOnce(t *testing.T) {
	s, pool := setup(t)
	s.AwaitMedia = true
	ctx := context.Background()
	g, host, others := accepted(t, s, pool, "seen", 3, 2)
	r, guest := room(t, pool, g.ID), others[0]
	step := func(who string, up, wantChange bool, wantState string, wantLost bool) {
		t.Helper()
		before := version(t, pool, g.ID)
		got, err := s.GroupMediaByRoom(ctx, r, sfuName(who), up)
		if err != nil {
			t.Fatal(err)
		}
		state, lost := media(t, pool, g.ID, who)
		if got.Changed != wantChange || state != wantState || lost != wantLost {
			t.Fatalf("up=%v: changed %v, %s, clock %v; want %v, %s, %v", up, got.Changed, state, lost, wantChange, wantState, wantLost)
		}
		if raised := version(t, pool, g.ID) - before; raised != map[bool]int64{true: 1, false: 0}[wantChange] {
			t.Fatalf("version raised by %d", raised)
		}
		if got.State != StateActive {
			t.Fatalf("one person's media does not change the call: %s", got.State)
		}
	}
	step(guest, true, true, MediaConnected, false)
	step(guest, true, false, MediaConnected, false)
	step(guest, false, true, MediaLost, true)
	lostAgo(t, pool, g.ID, guest, 20)
	step(guest, false, false, MediaLost, true)
	var age float64
	if err := pool.QueryRow(ctx, "SELECT extract(epoch FROM now() - lost_at) FROM call_participants WHERE call_id = $1 AND user_id = $2", g.ID, guest).Scan(&age); err != nil || age < 19 {
		t.Fatalf("a second report must not restart the clock: %v s, %v", age, err)
	}
	step(guest, true, true, MediaConnected, false)
	if state, _ := media(t, pool, g.ID, host); state != MediaConnecting {
		t.Fatalf("the host was not reported: %s", state)
	}

	// joined, never sent, then reported gone: the clock that started at the join keeps running
	lostAgo(t, pool, g.ID, host, 20)
	step(host, false, true, MediaLost, true)
	if err := pool.QueryRow(ctx, "SELECT extract(epoch FROM now() - lost_at) FROM call_participants WHERE call_id = $1 AND user_id = $2", g.ID, host).Scan(&age); err != nil || age < 19 {
		t.Fatalf("the clock was restarted: %v s, %v", age, err)
	}

	if _, err := s.Leave(ctx, g.ID, others[1]); err != nil {
		t.Fatal(err)
	}
	for what, args := range map[string][2]string{
		"left":       {r, sfuName(others[1])},
		"invited":    {r, sfuName(others[2])},
		"stranger":   {r, "0123456789abcdef0123456789abcdef"},
		"wrong room": {"nowhere", sfuName(guest)},
	} {
		if _, err := s.GroupMediaByRoom(ctx, args[0], args[1], true); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v, want not found", what, err)
		}
	}
}

func TestUpgradingKeepsPeopleWhoAreSendingAndAOneToOneRoomIsNotAGroupRoom(t *testing.T) {
	s, pool := setup(t)
	s.AwaitMedia = true
	ctx := context.Background()
	a, b := pair(t, pool, "upa", "upb")
	third := newUser(t, pool, "upc")
	connect(t, pool, a, third)
	c := start(t, s, a, b)
	if _, err := s.Accept(ctx, c.ID, b); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{a, b} {
		if _, err := s.MediaState(ctx, c.ID, u, MediaConnected); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.GroupMediaByRoom(ctx, room(t, pool, c.ID), sfuName(a), false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a 1:1 room is not a group room: %v", err)
	}
	if _, _, err := s.Invite(ctx, c.ID, a, third); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{a, b} {
		if state, lost := media(t, pool, c.ID, u); state != MediaConnected || lost {
			t.Errorf("a person already sending must not be on the clock: %s, %v", state, lost)
		}
	}
}

// T-STORE-08
func TestAfterARestartAGroupCallWaitsForItsPeopleInANewRoom(t *testing.T) {
	s, pool := setup(t)
	s.AwaitMedia = true
	ctx := context.Background()
	g, host, others := accepted(t, s, pool, "boot", 3, 2)
	old := room(t, pool, g.ID)
	for _, u := range []string{host, others[0], others[1]} {
		if _, err := s.GroupMediaByRoom(ctx, old, sfuName(u), true); err != nil {
			t.Fatal(err)
		}
	}
	ringingHost, ringingOthers := crowd(t, pool, "ring", 2)
	ringing := startGroup(t, s, ringingHost, ringingOthers...)
	ringingRoom := room(t, pool, ringing.ID)
	endedHost, endedOthers := crowd(t, pool, "gone", 2)
	ended := startGroup(t, s, endedHost, endedOthers...)
	if _, err := s.Leave(ctx, ended.ID, endedHost); err != nil {
		t.Fatal(err)
	}
	endedRoom := room(t, pool, ended.ID)
	before := version(t, pool, g.ID)

	n, err := s.RecoverAfterRestart(ctx)
	if err != nil || n != 2 {
		t.Fatalf("recovered %d, %v; want the two running calls", n, err)
	}
	fresh := room(t, pool, g.ID)
	if fresh == old || room(t, pool, ringing.ID) == ringingRoom {
		t.Fatal("every running call needs a new room")
	}
	if room(t, pool, ended.ID) != endedRoom {
		t.Fatal("an ended call is not touched")
	}
	if version(t, pool, g.ID) != before+1 {
		t.Fatal("the version rises once")
	}
	var state string
	if err := pool.QueryRow(ctx, "SELECT state FROM calls WHERE id = $1", g.ID).Scan(&state); err != nil || state != StateActive {
		t.Fatalf("a group call keeps its state: %s %v", state, err)
	}
	for _, u := range []string{host, others[0], others[1]} {
		if st, lost := media(t, pool, g.ID, u); st != MediaLost || !lost {
			t.Errorf("after a restart: %s, clock %v", st, lost)
		}
	}
	if st, lost := media(t, pool, g.ID, others[2]); st != "idle" || lost {
		t.Errorf("a person still being rung is untouched: %s, %v", st, lost)
	}
	if _, err := s.GroupMediaByRoom(ctx, old, sfuName(host), true); !errors.Is(err, ErrNotFound) {
		t.Errorf("the old room is nobody's: %v", err)
	}

	// return path for the host, drop path for the two who stay away
	if _, err := s.GroupMediaByRoom(ctx, fresh, sfuName(host), true); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{others[0], others[1]} {
		lostAgo(t, pool, g.ID, u, 31)
	}
	lostAgo(t, pool, g.ID, others[0], 29) // not yet
	if _, err := s.ExpireGroups(ctx); err != nil {
		t.Fatal(err)
	}
	for u, want := range map[string]string{host: "joined", others[0]: "joined", others[1]: "dropped"} {
		if st := rows(t, pool, g.ID)[u].status; st != want {
			t.Errorf("status %s, want %s", st, want)
		}
	}
}
