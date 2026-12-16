package auth

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"call-app/internal/calls"
)

func count(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func connectUsers(t *testing.T, pool *pgxpool.Pool, a, b string) {
	t.Helper()
	_, err := pool.Exec(context.Background(),
		"INSERT INTO connections (user_low, user_high) VALUES (least($1::uuid, $2::uuid), greatest($1::uuid, $2::uuid))", a, b)
	if err != nil {
		t.Fatal(err)
	}
}

func endCall(t *testing.T, pool *pgxpool.Pool, callID string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), "UPDATE calls SET state='ended', end_reason='completed', ended_at=now() WHERE id=$1", callID); err != nil {
		t.Fatal(err)
	}
}

func TestDeletingAnAccountNeedsThePasswordAndRemovesEverythingTheyOwn(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	ravi, meena := register(t, s, "ravi"), register(t, s, "meena")
	rid := ravi.User.ID
	connectUsers(t, pool, rid, meena.User.ID)
	for _, q := range []string{
		"INSERT INTO devices (user_id, push_token) VALUES ($1, 'token-one')",
		"INSERT INTO invites (owner_id, code_hash) VALUES ($1, '\\x01')",
	} {
		if _, err := pool.Exec(ctx, q, rid); err != nil {
			t.Fatal(err)
		}
	}
	// One call each way, both finished: history that belongs to both people.
	store := calls.NewStore(pool)
	for _, pair := range [][2]string{{rid, meena.User.ID}, {meena.User.ID, rid}} {
		c, err := store.Start(ctx, "", pair[0], pair[1])
		if err != nil {
			t.Fatal(err)
		}
		endCall(t, pool, c.ID)
	}

	owned := map[string]string{
		"sessions":     "SELECT count(*) FROM sessions WHERE user_id = $1",
		"invites":      "SELECT count(*) FROM invites WHERE owner_id = $1",
		"devices":      "SELECT count(*) FROM devices WHERE user_id = $1",
		"connections":  "SELECT count(*) FROM connections WHERE user_low = $1 OR user_high = $1",
		"participants": "SELECT count(*) FROM call_participants WHERE user_id = $1",
		"calls":        "SELECT count(*) FROM calls WHERE initiator_id = $1",
	}
	for name, q := range owned {
		if count(t, pool, q, rid) == 0 {
			t.Fatalf("the test set-up gave ravi no %s, so it would prove nothing", name)
		}
	}

	id, err := s.Authenticate(ctx, ravi.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAccount(ctx, id, "wrong password!"); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("a wrong password must be refused, got %v", err)
	}
	if count(t, pool, "SELECT count(*) FROM users WHERE id = $1", rid) != 1 {
		t.Fatal("the account was deleted without the right password")
	}
	if err := s.DeleteAccount(ctx, id, pw); err != nil {
		t.Fatal(err)
	}

	if count(t, pool, "SELECT count(*) FROM users WHERE id = $1", rid) != 0 {
		t.Fatal("the user is still there")
	}
	for name, q := range owned {
		if n := count(t, pool, q, rid); n != 0 {
			t.Errorf("%d %s left behind", n, name)
		}
	}
	if !signedIn(s, meena) {
		t.Fatal("the other person must be untouched")
	}
	if n := count(t, pool, "SELECT count(*) FROM calls"); n != 1 {
		t.Fatalf("only the call meena started should remain, got %d calls", n)
	}
	if signedIn(s, ravi) {
		t.Fatal("the deleted user's token still works")
	}
	if _, err := s.Login(ctx, "ravi", pw); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("the deleted user can still sign in: %v", err)
	}
	if _, err := s.Register(ctx, "ravi", "New Ravi", pw); err != nil {
		t.Fatalf("the name must be free again: %v", err)
	}
}

func TestAnAccountInACallCannotBeDeletedUntilTheCallEnds(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	ravi, meena := register(t, s, "ravi"), register(t, s, "meena")
	connectUsers(t, pool, ravi.User.ID, meena.User.ID)
	c, err := calls.NewStore(pool).Start(ctx, "", meena.User.ID, ravi.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	id := Identity{UserID: ravi.User.ID}
	for range 3 {
		if err := s.DeleteAccount(ctx, id, pw); !errors.Is(err, ErrInCall) {
			t.Fatalf("want ErrInCall, got %v", err)
		}
	}
	if count(t, pool, "SELECT failed_logins FROM users WHERE id = $1", ravi.User.ID) != 0 {
		t.Fatal("refusing for an open call must not count as wrong passwords")
	}
	endCall(t, pool, c.ID)
	if err := s.DeleteAccount(ctx, id, pw); err != nil {
		t.Fatalf("after the call ended: %v", err)
	}
}

// T-STORE-11: a group call is a call too. A person who is ringing, joined or the host cannot delete the account, and
// can as soon as they have left or declined.
func TestAnAccountInAGroupCallCannotBeDeletedUntilThePersonIsOut(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	host := register(t, s, "hosty")
	var guests []Session
	for _, n := range []string{"inviteda", "joinedbb", "decliner"} {
		g := register(t, s, n)
		connectUsers(t, pool, host.User.ID, g.User.ID)
		guests = append(guests, g)
	}
	store := calls.NewStore(pool)
	g, err := store.StartGroup(ctx, "", host.User.ID, []string{guests[0].User.ID, guests[1].User.ID, guests[2].User.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AcceptGroup(ctx, g.ID, guests[1].User.ID); err != nil {
		t.Fatal(err)
	}
	for name, who := range map[string]string{"host": host.User.ID, "ringing": guests[0].User.ID, "joined": guests[1].User.ID} {
		if err := s.DeleteAccount(ctx, Identity{UserID: who}, pw); !errors.Is(err, ErrInCall) {
			t.Fatalf("%s: want ErrInCall, got %v", name, err)
		}
	}
	if _, err := store.DeclineGroup(ctx, g.ID, guests[2].User.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAccount(ctx, Identity{UserID: guests[2].User.ID}, pw); err != nil {
		t.Fatalf("after declining: %v", err)
	}
	if _, err := store.Leave(ctx, g.ID, guests[1].User.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAccount(ctx, Identity{UserID: guests[1].User.ID}, pw); err != nil {
		t.Fatalf("after leaving: %v", err)
	}
}

func TestOperatorResetEndsEveryLoginClearsTheLockAndSetsTheNewPassword(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	first := register(t, s, "ravi")
	second, err := s.Login(ctx, "ravi", pw)
	if err != nil {
		t.Fatal(err)
	}
	for range maxAttempts {
		s.Login(ctx, "ravi", "wrong password!")
	}

	if err := ResetPassword(ctx, pool, " RAVI ", "a brand new secret"); err != nil {
		t.Fatal(err)
	}
	if signedIn(s, first) || signedIn(s, second) {
		t.Fatal("a login from before the reset still works")
	}
	if _, err := s.Login(ctx, "ravi", pw); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("the old password still works: %v", err)
	}
	if _, err := s.Login(ctx, "ravi", "a brand new secret"); err != nil {
		t.Fatalf("the new password must work and the lock must be gone: %v", err)
	}
}

func TestOperatorResetRefusesWeakPasswordsAndUnknownUsers(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	session := register(t, s, "ravi")
	if err := ResetPassword(ctx, pool, "ravi", "short"); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("want ErrWeakPassword, got %v", err)
	}
	if !signedIn(s, session) {
		t.Fatal("a refused reset must change nothing")
	}
	if _, err := s.Login(ctx, "ravi", pw); err != nil {
		t.Fatalf("the old password must still work: %v", err)
	}
	if err := ResetPassword(ctx, pool, "nobody", "a brand new secret"); !errors.Is(err, ErrNoSuchUser) {
		t.Fatalf("want ErrNoSuchUser, got %v", err)
	}
}

// Timing is measured by what dominates it: one slow password check. If an unknown name skipped it, an
// attacker could list real usernames by comparing response times.
func TestUnknownLockedAndWrongPasswordsCostTheSameWork(t *testing.T) {
	s, _ := setup(t)
	ctx := context.Background()
	register(t, s, "ravi")
	register(t, s, "locked")
	var checks atomic.Int32
	s.verify = func(encoded, password string) bool {
		checks.Add(1)
		return VerifyPassword(encoded, password)
	}
	for range maxAttempts {
		s.Login(ctx, "locked", "wrong password!")
	}
	for name, c := range map[string]struct{ user, password string }{
		"wrong password":         {"ravi", "wrong password!"},
		"unknown user":           {"nobody", "wrong password!"},
		"locked, right password": {"locked", pw},
	} {
		checks.Store(0)
		if _, err := s.Login(ctx, c.user, c.password); !errors.Is(err, ErrBadCredentials) {
			t.Errorf("%s: got %v", name, err)
		}
		if n := checks.Load(); n != 1 {
			t.Errorf("%s: %d slow password checks, want exactly 1", name, n)
		}
	}
}

func TestDeletingAnAccountOverHTTP(t *testing.T) {
	s, _ := setup(t)
	server := httptest.NewServer(Handler(s))
	defer server.Close()
	session := register(t, s, "ravi")

	do := func(method, path, token, body string) (int, string) {
		req, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(out)
	}
	expect := func(what string, status int, body string, wantStatus int, wantInBody string) {
		t.Helper()
		if status != wantStatus || !strings.Contains(body, wantInBody) {
			t.Errorf("%s: got %d %q, want %d containing %q", what, status, body, wantStatus, wantInBody)
		}
	}

	st, body := do("DELETE", "/v1/me", "", `{"password":"`+pw+`"}`)
	expect("no token", st, body, 401, "unauthorized")
	st, body = do("DELETE", "/v1/me", session.AccessToken, "")
	expect("no body", st, body, 400, "bad_request")
	st, body = do("DELETE", "/v1/me", session.AccessToken, `{"password":"wrong password!"}`)
	expect("wrong password", st, body, 401, "bad_credentials")
	st, body = do("DELETE", "/v1/me", session.AccessToken, `{"password":"`+pw+`"}`)
	expect("delete", st, body, 204, "")
	st, body = do("DELETE", "/v1/me", session.AccessToken, `{"password":"`+pw+`"}`)
	expect("the token is dead afterwards", st, body, 401, "unauthorized")
	st, body = do("POST", "/v1/session", "", `{"username":"ravi","password":"`+pw+`"}`)
	expect("signing in again", st, body, 401, "bad_credentials")
}
