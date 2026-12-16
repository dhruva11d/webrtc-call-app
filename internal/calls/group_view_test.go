package calls

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTheSnapshotShowsOpenPeopleWithSeatsAndTheVersion(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	g, host, others := accepted(t, s, pool, "snp", 3, 1)
	s.DeclineGroup(ctx, g.ID, others[2])

	snap, err := s.Snapshot(ctx, g.ID, others[0])
	if err != nil || snap.CallID != g.ID || snap.Kind != "group" || snap.State != StateActive || snap.HostID != host || snap.Max != 10 || snap.Version != version(t, pool, g.ID) {
		t.Fatalf("%+v %v", snap, err)
	}
	if len(snap.Participants) != 3 {
		t.Fatalf("the declined person is not shown: %+v", snap.Participants)
	}
	by := map[string]Participant{}
	for _, p := range snap.Participants {
		by[p.UserID] = p
	}
	h, a, b := by[host], by[others[0]], by[others[1]]
	if h.Seat == nil || *h.Seat != 0 || h.Status != "joined" || h.Name == "" || h.JoinedAt == nil || a.Seat == nil || *a.Seat != 1 {
		t.Fatalf("%+v %+v", h, a)
	}
	if b.Status != "invited" || b.Seat != nil || b.JoinedAt != nil || b.Media != "idle" {
		t.Fatalf("an invited person has no seat and no join time: %+v", b)
	}
	// seats first in order, people without a seat last
	if snap.Participants[0].UserID != host || snap.Participants[2].UserID != others[1] {
		t.Fatalf("order: %+v", snap.Participants)
	}
}

func TestOnlyPeopleOfTheCallSeeItsSnapshotAndAOneToOneCallHasNone(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	g, _, _ := accepted(t, s, pool, "sn2", 2, 0)
	if _, err := s.Snapshot(ctx, g.ID, newUser(t, pool, "outsider")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("%v", err)
	}
	if _, err := s.Snapshot(ctx, "x", g.HostID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("%v", err)
	}
	anna, ben := pair(t, pool, "anna", "benn")
	c := live(t, s, anna, ben)
	if _, err := s.Snapshot(ctx, c.ID, anna); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a 1:1 call has no group snapshot: %v", err)
	}
}

func TestOpenGroupIsTheCallAPersonIsInNow(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	g, host, others := accepted(t, s, pool, "opn", 2, 1)
	for _, who := range []string{host, others[0], others[1]} { // joined, joined, ringing
		got, err := s.OpenGroup(ctx, who)
		if err != nil || got == nil || got.CallID != g.ID {
			t.Fatalf("%s: %+v %v", who, got, err)
		}
	}
	s.Leave(ctx, g.ID, others[0])
	if got, err := s.OpenGroup(ctx, others[0]); err != nil || got != nil {
		t.Fatalf("after leaving: %+v %v", got, err)
	}
	anna, ben := pair(t, pool, "anna", "benn")
	live(t, s, anna, ben)
	if got, err := s.OpenGroup(ctx, anna); err != nil || got != nil {
		t.Fatalf("a 1:1 call is not a group call: %+v %v", got, err)
	}
}

func TestKindForTellsGroupFromDirectAndStrangersGetNotFound(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	g, host, _ := accepted(t, s, pool, "knd", 2, 0)
	anna, ben := pair(t, pool, "anna", "benn")
	c := start(t, s, anna, ben)
	if k, err := s.KindFor(ctx, g.ID, host); err != nil || k != "group" {
		t.Fatalf("%q %v", k, err)
	}
	if k, err := s.KindFor(ctx, c.ID, ben); err != nil || k != "direct" {
		t.Fatalf("%q %v", k, err)
	}
	for _, f := range []func() error{
		func() error { _, err := s.KindFor(ctx, g.ID, anna); return err },
		func() error { _, err := s.KindFor(ctx, nobody, host); return err },
		func() error { _, err := s.KindFor(ctx, "x", host); return err },
	} {
		if err := f(); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%v", err)
		}
	}
}

func TestIncomingTellsAnInviteeWhoIsCallingAndHowManyOthersAreIn(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	g, host, others := accepted(t, s, pool, "inc", 3, 0)
	in, err := s.Incoming(ctx, g.ID, others[0])
	if err != nil || in.HostID != host || in.HostName == "" || in.OthersCount != 3 || !in.Deadline.After(time.Now().Add(30*time.Second)) {
		t.Fatalf("%+v %v", in, err)
	}
	if _, err := s.Incoming(ctx, g.ID, newUser(t, pool, "outsider")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("%v", err)
	}
	s.DeclineGroup(ctx, g.ID, others[0])
	if _, err := s.Incoming(ctx, g.ID, others[0]); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a closed invite is not ringing: %v", err)
	}
}

func TestEndAudienceIsEveryoneWhoseRowClosedWhenTheCallEnded(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	g, host, others := accepted(t, s, pool, "aud", 3, 1)
	s.DeclineGroup(ctx, g.ID, others[2]) // closed earlier: not part of the audience
	end, err := s.Leave(ctx, g.ID, others[0])
	if err != nil || end.State != StateActive {
		t.Fatal(err)
	}
	last, err := s.Leave(ctx, g.ID, host)
	if err != nil || last.State != StateEnded {
		t.Fatalf("%+v %v", last, err)
	}
	got, err := s.EndAudience(ctx, g.ID)
	want := []Told{{host, ReasonCompleted}, {others[1], "cancelled"}} // the host who left last, and the ring that was cancelled
	slices.SortFunc(want, func(a, b Told) int { return strings.Compare(a.UserID, b.UserID) })
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("%v %v, want %v", got, err, want)
	}
}

func TestIsConnectedAndAppVersion(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	a, b := pair(t, pool, "aaaa", "bbbb")
	c := newUser(t, pool, "cccc")
	if ok, err := s.IsConnected(ctx, a, b); err != nil || !ok {
		t.Fatalf("%v %v", ok, err)
	}
	if ok, err := s.IsConnected(ctx, a, c); err != nil || ok {
		t.Fatalf("%v %v", ok, err)
	}
	if ok, _ := s.IsConnected(ctx, a, "x"); ok {
		t.Fatal("not an id")
	}
	if v, err := s.AppVersion(ctx, a); err != nil || v != "" {
		t.Fatalf("no device yet: %q %v", v, err)
	}
	pool.Exec(ctx, "INSERT INTO devices (user_id, push_token, app_version) VALUES ($1, 'tok', '1.4.2+7')", a)
	if v, err := s.AppVersion(ctx, a); err != nil || v != "1.4.2+7" {
		t.Fatalf("%q %v", v, err)
	}
}
