package devices

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"call-app/internal/auth"
	"call-app/internal/db/dbtest"
)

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

func tokenOf(t *testing.T, pool *pgxpool.Pool, userID string) string {
	t.Helper()
	var tok string
	err := pool.QueryRow(context.Background(), "SELECT coalesce((SELECT push_token FROM devices WHERE user_id = $1), '')", userID).Scan(&tok)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestAUserHasOneDeviceAndRegisteringAgainReplacesIt(t *testing.T) {
	pool := dbtest.Migrated(t)
	s := NewService(pool)
	ctx := context.Background()
	ravi := newUser(t, pool, "ravi")
	for _, tok := range []string{"token-one", "token-two"} {
		if err := s.Register(ctx, ravi, tok, "1.0.0"); err != nil {
			t.Fatal(err)
		}
	}
	if got := tokenOf(t, pool, ravi); got != "token-two" {
		t.Fatalf("want the newest token, got %q", got)
	}
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM devices").Scan(&n); err != nil || n != 1 {
		t.Fatalf("want one device row, got %d %v", n, err)
	}
}

func TestATokenMovesToTheNewOwnerOfThePhone(t *testing.T) {
	pool := dbtest.Migrated(t)
	s := NewService(pool)
	ctx := context.Background()
	ravi, meena := newUser(t, pool, "ravi"), newUser(t, pool, "meena")
	if err := s.Register(ctx, ravi, "shared-phone", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Register(ctx, meena, "shared-phone", ""); err != nil {
		t.Fatal(err)
	}
	if tokenOf(t, pool, ravi) != "" || tokenOf(t, pool, meena) != "shared-phone" {
		t.Fatal("one token must ring one account only: it should now belong to meena alone")
	}
}

func TestTwoAccountsRegisteringOneTokenAtOnceEndWithOneOwner(t *testing.T) {
	pool := dbtest.Migrated(t)
	s := NewService(pool)
	ctx := context.Background()
	a, b := newUser(t, pool, "amy"), newUser(t, pool, "bob")
	for range 15 {
		var wg sync.WaitGroup
		errs := make(chan error, 2)
		gun := make(chan struct{})
		for _, who := range []string{a, b} {
			wg.Go(func() {
				<-gun
				errs <- s.Register(ctx, who, "contested", "")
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
		owners := 0
		for _, who := range []string{a, b} {
			if tokenOf(t, pool, who) == "contested" {
				owners++
			}
		}
		if owners != 1 {
			t.Fatalf("want exactly one owner, got %d", owners)
		}
	}
}

func TestBadInputIsRefused(t *testing.T) {
	pool := dbtest.Migrated(t)
	s := NewService(pool)
	ravi := newUser(t, pool, "ravi")
	for name, in := range map[string][2]string{
		"empty token":      {"", "1.0"},
		"blank token":      {"   ", "1.0"},
		"huge token":       {strings.Repeat("x", 4097), "1.0"},
		"long app version": {"ok", strings.Repeat("1", 33)},
	} {
		if err := s.Register(context.Background(), ravi, in[0], in[1]); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestOverHTTPAndLogoutUnregistersThePhone(t *testing.T) {
	pool := dbtest.Migrated(t)
	accounts, err := auth.NewService(pool, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	auth.Routes(mux, accounts)
	Routes(mux, NewService(pool), accounts.Require)
	server := httptest.NewServer(mux)
	defer server.Close()
	call := func(method, path, token, body string) (int, string) {
		req, _ := http.NewRequest(method, server.URL+path, strings.NewReader(body))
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

	ravi, err := accounts.Register(context.Background(), "ravi", "Ravi", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if st, body := call("PUT", "/v1/devices/current", "", `{"push_token":"abc"}`); st != 401 || !strings.Contains(body, "unauthorized") {
		t.Errorf("no token: got %d %q", st, body)
	}
	if st, body := call("PUT", "/v1/devices/current", ravi.AccessToken, `{"push_token":""}`); st != 400 || !strings.Contains(body, "invalid_device") {
		t.Errorf("empty token: got %d %q", st, body)
	}
	st, body := call("PUT", "/v1/devices/current", ravi.AccessToken, `{"push_token":"fcm-token-1","app_version":"1.0.0"}`)
	if st != 204 || body != "" {
		t.Fatalf("register: got %d %q", st, body)
	}
	if tokenOf(t, pool, ravi.User.ID) != "fcm-token-1" {
		t.Fatal("the token was not stored")
	}
	if st, _ := call("DELETE", "/v1/session", ravi.AccessToken, ""); st != 204 {
		t.Fatalf("logout: got %d", st)
	}
	if tokenOf(t, pool, ravi.User.ID) != "" {
		t.Fatal("after logout the phone must not stay registered for this account")
	}
}

func TestTokenFindsTheUsersPhoneAndForgetRemovesADeadOne(t *testing.T) {
	pool := dbtest.Migrated(t)
	s := NewService(pool)
	ctx := context.Background()
	ravi, meena := newUser(t, pool, "ravi"), newUser(t, pool, "meena")
	if tok, err := s.Token(ctx, ravi); err != nil || tok != "" {
		t.Fatalf("no phone registered: want empty, got %q %v", tok, err)
	}
	if err := s.Register(ctx, ravi, "ravi-token", "1.0.0"); err != nil {
		t.Fatal(err)
	}
	if err := s.Register(ctx, meena, "meena-token", "1.0.0"); err != nil {
		t.Fatal(err)
	}
	if tok, _ := s.Token(ctx, ravi); tok != "ravi-token" {
		t.Fatalf("got %q", tok)
	}
	if err := s.Forget(ctx, "ravi-token"); err != nil {
		t.Fatal(err)
	}
	if tok, _ := s.Token(ctx, ravi); tok != "" {
		t.Fatalf("a forgotten token must be gone, got %q", tok)
	}
	if tok, _ := s.Token(ctx, meena); tok != "meena-token" {
		t.Fatal("forgetting one phone must not touch another")
	}
}
