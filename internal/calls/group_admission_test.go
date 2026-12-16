package calls

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
)

func openPeople(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	if err := s.pool.QueryRow(context.Background(), "SELECT count(*) FROM call_participants WHERE left_at IS NULL").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// T-STORE-09 (ADR 21): the server-wide cap counts joined and ringing people of every call, direct calls as 2.
func TestTheCapRefusesAStartThatWouldPassItAndLeavesNothingBehind(t *testing.T) {
	s, pool := setup(t)
	s.MaxPeople = 5
	ctx := context.Background()
	h1, o1 := crowd(t, pool, "cap", 3)
	startGroup(t, s, h1, o1...) // 4 people
	h2, o2 := crowd(t, pool, "cbp", 2)
	calls := countCalls(t, pool)
	if _, err := s.StartGroup(ctx, "", h2, o2); !errors.Is(err, ErrServerBusy) { // 4 + 3 = 7 > 5
		t.Fatalf("%v, want ErrServerBusy", err)
	}
	if countCalls(t, pool) != calls || openPeople(t, s) != 4 {
		t.Fatal("a refused start left rows behind")
	}
	// a 1:1 call is 2 people: 4 + 2 > 5 is refused, and the refused caller is not left busy
	x, y := pair(t, pool, "xxx", "yyy")
	if _, err := s.Start(ctx, "", x, y); !errors.Is(err, ErrServerBusy) {
		t.Fatalf("1:1: %v", err)
	}
	if busy, _ := s.hasOpenCall(ctx, x); busy {
		t.Fatal("a refused caller must be free")
	}
	// exactly at the cap is allowed: 4 + 1 would be fine, 4 + 2 is not, and a group of 2 invitees after one leaves is 3 + 3 > 5
	s.MaxPeople = 6
	if _, err := s.Start(ctx, "", x, y); err != nil {
		t.Fatalf("exactly at the cap: %v", err)
	}
}

func TestPeopleWhoAreBusyElsewhereAreNotCountedAgainstTheCap(t *testing.T) {
	s, pool := setup(t)
	s.MaxPeople = 3
	host, others := crowd(t, pool, "bsc", 3)
	z := friend(t, pool, others[0], "zed")
	start(t, s, z, others[0]) // 2 people in the server (the cap is 3)
	s.MaxPeople = 5
	// host + 2 rung (one invitee is busy) = 3 added, 2 + 3 = 5
	if g, err := s.StartGroup(context.Background(), "", host, others); err != nil || len(g.Invited) != 2 || len(g.Busy) != 1 {
		t.Fatalf("%+v %v", g, err)
	}
}

func TestTheCapAppliesToInvitesAndAnUpgradeIsNotLeftHalfDone(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	anna, ben := pair(t, pool, "anna", "benn")
	c := live(t, s, anna, ben)
	s.MaxPeople = 2
	sam := friend(t, pool, anna, "sam")
	if _, _, err := s.Invite(ctx, c.ID, anna, sam); !errors.Is(err, ErrServerBusy) {
		t.Fatalf("%v", err)
	}
	var kind string
	pool.QueryRow(ctx, "SELECT kind FROM calls WHERE id = $1", c.ID).Scan(&kind)
	if kind != "direct" || version(t, pool, c.ID) != 0 || openPeople(t, s) != 2 {
		t.Fatalf("the refused invite changed things: %s", kind)
	}
	s.MaxPeople = 3
	if _, out := invite(t, s, c.ID, anna, sam); out != Invited {
		t.Fatalf("%v", out)
	}
}

func TestAnAcceptNeverMeetsTheCapBecauseRingingPeopleAreAlreadyCounted(t *testing.T) {
	s, pool := setup(t)
	s.MaxPeople = 4
	host, others := crowd(t, pool, "acp", 3)
	g := startGroup(t, s, host, others...)
	for _, o := range others {
		if got, err := s.AcceptGroup(context.Background(), g.ID, o); err != nil || got.MyStatus != "joined" {
			t.Fatalf("%+v %v", got, err)
		}
	}
}

func TestACapOfZeroMeansNoCapAndLeavingFreesRoom(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	host, others := crowd(t, pool, "zer", 3)
	g := startGroup(t, s, host, others...) // no cap
	s.MaxPeople = 4
	h2, o2 := crowd(t, pool, "zes", 2)
	if _, err := s.StartGroup(ctx, "", h2, o2); !errors.Is(err, ErrServerBusy) {
		t.Fatalf("%v", err)
	}
	s.DeclineGroup(ctx, g.ID, others[0])
	s.DeclineGroup(ctx, g.ID, others[1])
	s.MaxPeople = 5 // 2 now + 3 = 5
	if _, err := s.StartGroup(ctx, "", h2, o2); err != nil {
		t.Fatalf("after two declined: %v", err)
	}
}

// Many hosts start at the same moment: the cap holds exactly, never one person over, and nobody deadlocks.
func TestManyStartsAtOnceNeverPassTheCap(t *testing.T) {
	s, pool := setup(t)
	s.MaxPeople = 10
	ctx := context.Background()
	for round := 0; round < 5; round++ {
		type team struct {
			host   string
			others []string
		}
		var teams []team
		for i := 0; i < 8; i++ {
			h, o := crowd(t, pool, fmt.Sprintf("m%d%c", round, 'a'+i), 2)
			teams = append(teams, team{h, o})
		}
		before := openPeople(t, s)
		var wg sync.WaitGroup
		errs := make([]error, len(teams))
		begin := make(chan struct{})
		for i, tm := range teams {
			wg.Add(1)
			go func() { defer wg.Done(); <-begin; _, errs[i] = s.StartGroup(ctx, "", tm.host, tm.others) }()
		}
		close(begin)
		wg.Wait()
		ok := 0
		for _, err := range errs {
			switch {
			case err == nil:
				ok++
			case !errors.Is(err, ErrServerBusy):
				t.Fatalf("round %d: %v", round, err)
			}
		}
		if openPeople(t, s) > 10 {
			t.Fatalf("round %d: %d people, the cap is 10", round, openPeople(t, s))
		}
		// each call is 3 people: whatever was open before plus the new ones fits, and it was filled as far as it could be
		if want := (10 - before) / 3; ok != want {
			t.Fatalf("round %d: %d starts allowed, want %d (open before %d)", round, ok, want, before)
		}
		pool.Exec(ctx, "UPDATE calls SET state = 'ended', end_reason = 'cancelled', ended_at = now(), state_deadline = NULL WHERE state <> 'ended'")
	}
}
