package invites

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"call-app/internal/db/dbtest"
)

func setup(t *testing.T) (*Service, *pgxpool.Pool) {
	t.Helper()
	pool := dbtest.Migrated(t)
	return NewService(pool), pool
}

func newUser(t *testing.T, pool *pgxpool.Pool, name string) string {
	t.Helper()
	var id string
	err := pool.QueryRow(context.Background(),
		"INSERT INTO users (username, display_name, password_hash) VALUES ($1, initcap($1), 'x') RETURNING id", name).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func create(t *testing.T, s *Service, owner string) string {
	t.Helper()
	code, err := s.Create(context.Background(), owner)
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func names(people []Person) string {
	var out []string
	for _, p := range people {
		out = append(out, p.DisplayName)
	}
	return strings.Join(out, ",")
}

func list(t *testing.T, s *Service, id string) []Person {
	t.Helper()
	people, err := s.List(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return people
}

func TestACodeIsReadableAndOnlyItsHashIsStored(t *testing.T) {
	s, pool := setup(t)
	code := create(t, s, newUser(t, pool, "ravi"))
	if !regexp.MustCompile(`^([A-Z2-7]{4}-){6}[A-Z2-7]{2}$`).MatchString(code) {
		t.Fatalf("unexpected code format: %s", code)
	}
	var dump string
	if err := pool.QueryRow(context.Background(), "SELECT string_agg(i::text, ' ') FROM invites i").Scan(&dump); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToUpper(dump), strings.ReplaceAll(code, "-", "")) {
		t.Fatal("the database holds the code itself")
	}
	if other := create(t, s, newUser(t, pool, "meena")); other == code {
		t.Fatal("two people got the same code")
	}
}

func TestRedeemingConnectsBothPeopleAndTheListShowsNamesOnly(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	ravi, meena := newUser(t, pool, "ravi"), newUser(t, pool, "meena")
	code := create(t, s, ravi)

	// What a person might type: lower case, no hyphens, stray spaces.
	typed := " " + strings.ToLower(strings.ReplaceAll(code, "-", "")) + " "
	owner, already, err := s.Redeem(ctx, meena, typed)
	if err != nil || already || owner.ID != ravi || owner.DisplayName != "Ravi" {
		t.Fatalf("got %+v already=%v err=%v", owner, already, err)
	}
	if got := names(list(t, s, meena)); got != "Ravi" {
		t.Fatalf("meena sees %q", got)
	}
	if got := names(list(t, s, ravi)); got != "Meena" {
		t.Fatalf("the connection must be mutual: ravi sees %q", got)
	}
}

func TestRedeemingAgainChangesNothingAndSaysSo(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	ravi, meena := newUser(t, pool, "ravi"), newUser(t, pool, "meena")
	code := create(t, s, ravi)
	if _, _, err := s.Redeem(ctx, meena, code); err != nil {
		t.Fatal(err)
	}
	// The other direction counts as the same connection.
	_, already, err := s.Redeem(ctx, ravi, create(t, s, meena))
	if err != nil || !already {
		t.Fatalf("want already connected, got already=%v err=%v", already, err)
	}
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM connections").Scan(&n); err != nil || n != 1 {
		t.Fatalf("want one connection row, got %d %v", n, err)
	}
}

func TestOwnStaleAndInvalidCodesAreRefused(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	ravi, meena := newUser(t, pool, "ravi"), newUser(t, pool, "meena")
	old := create(t, s, ravi)
	if _, _, err := s.Redeem(ctx, ravi, old); !errors.Is(err, ErrOwnCode) {
		t.Fatalf("own code: got %v", err)
	}
	fresh := create(t, s, ravi)
	for name, code := range map[string]string{
		"replaced code":        old,
		"empty":                "",
		"too short":            "ABCD-EFGH",
		"characters not used":  strings.Repeat("0189", 7)[:26],
		"well formed, unknown": "AAAA-AAAA-AAAA-AAAA-AAAA-AAAA-AA",
	} {
		if _, _, err := s.Redeem(ctx, meena, code); !errors.Is(err, ErrInvalidCode) {
			t.Errorf("%s: got %v, want ErrInvalidCode", name, err)
		}
	}
	if _, _, err := s.Redeem(ctx, meena, fresh); err != nil {
		t.Fatalf("the new code must work: %v", err)
	}
}

func TestMakingANewCodeKeepsExistingConnections(t *testing.T) {
	s, pool := setup(t)
	ravi, meena := newUser(t, pool, "ravi"), newUser(t, pool, "meena")
	if _, _, err := s.Redeem(context.Background(), meena, create(t, s, ravi)); err != nil {
		t.Fatal(err)
	}
	create(t, s, ravi)
	if got := names(list(t, s, meena)); got != "Ravi" {
		t.Fatalf("meena lost the connection: %q", got)
	}
}

func TestRemovingCutsBothWaysOnlyForThatPairAndCanBeUndone(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	ravi, meena, john := newUser(t, pool, "ravi"), newUser(t, pool, "meena"), newUser(t, pool, "john")
	code := create(t, s, ravi)
	for _, who := range []string{meena, john} {
		if _, _, err := s.Redeem(ctx, who, code); err != nil {
			t.Fatal(err)
		}
	}
	// Someone outside the pair cannot remove it, and nonsense is just "not found".
	for _, id := range []string{"not-a-uuid", "", strings.ToUpper(meena)[:8]} {
		if err := s.Remove(ctx, john, id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("remove %q: got %v", id, err)
		}
	}
	if err := s.Remove(ctx, john, meena); !errors.Is(err, ErrNotFound) {
		t.Fatalf("john is not connected to meena: got %v", err)
	}

	if err := s.Remove(ctx, meena, ravi); err != nil {
		t.Fatal(err)
	}
	if got := names(list(t, s, meena)); got != "" {
		t.Fatalf("meena still sees %q", got)
	}
	if got := names(list(t, s, ravi)); got != "John" {
		t.Fatalf("ravi must keep john only, sees %q", got)
	}
	if err := s.Remove(ctx, meena, ravi); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second removal: got %v", err)
	}

	_, already, err := s.Redeem(ctx, meena, code)
	if err != nil || already {
		t.Fatalf("connecting again: already=%v err=%v", already, err)
	}
	if got := names(list(t, s, ravi)); got != "John,Meena" {
		t.Fatalf("ravi sees %q after reconnecting", got)
	}
}

func TestTwoPeopleRedeemingEachOthersCodesAtOnceMakeOneConnection(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	for i := range 20 {
		a, b := newUser(t, pool, fmt.Sprintf("amy_%d", i)), newUser(t, pool, fmt.Sprintf("bob_%d", i))
		codeA, codeB := create(t, s, a), create(t, s, b)
		var wg sync.WaitGroup
		errs := make(chan error, 2)
		gun := make(chan struct{})
		for _, r := range []struct{ who, code string }{{a, codeB}, {b, codeA}} {
			wg.Go(func() {
				<-gun
				_, _, err := s.Redeem(ctx, r.who, r.code)
				errs <- err
			})
		}
		close(gun)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("round %d: %v", i, err)
			}
		}
		var n int
		err := pool.QueryRow(ctx, "SELECT count(*) FROM connections WHERE removed_at IS NULL AND user_low IN ($1, $2) AND user_high IN ($1, $2)", a, b).Scan(&n)
		if err != nil || n != 1 {
			t.Fatalf("round %d: want one live connection, got %d %v", i, n, err)
		}
	}
}

func TestSimultaneousCodeRequestsLeaveExactlyOneLiveCode(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	ravi := newUser(t, pool, "ravi")
	errs := make(chan error, 4)
	var wg sync.WaitGroup
	gun := make(chan struct{})
	for range 4 {
		wg.Go(func() {
			<-gun
			_, err := s.Create(ctx, ravi)
			errs <- err
		})
	}
	close(gun)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var live, all int
	if err := pool.QueryRow(ctx, "SELECT count(*) FILTER (WHERE revoked_at IS NULL), count(*) FROM invites").Scan(&live, &all); err != nil {
		t.Fatal(err)
	}
	if live != 1 || all != 4 {
		t.Fatalf("want 1 live of 4 codes, got %d of %d", live, all)
	}
}
