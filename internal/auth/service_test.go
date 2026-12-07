package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"call-app/internal/db/dbtest"
	"call-app/internal/httpapi"
)

const pw = "correct horse battery"

func setup(t *testing.T) (*Service, *pgxpool.Pool) {
	t.Helper()
	pool := dbtest.Migrated(t)
	s, err := NewService(pool, testKey)
	if err != nil {
		t.Fatal(err)
	}
	return s, pool
}

func register(t *testing.T, s *Service, name string) Session {
	t.Helper()
	out, err := s.Register(context.Background(), name, "Test "+name, pw)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func signedIn(s *Service, session Session) bool {
	_, err := s.Authenticate(context.Background(), session.AccessToken)
	return err == nil
}

func TestRegisterThenLogin(t *testing.T) {
	s, _ := setup(t)
	ctx := context.Background()
	first := register(t, s, "ravi")
	if !signedIn(s, first) {
		t.Fatal("registering must sign you in")
	}
	if _, err := s.Login(ctx, "  RAVI ", pw); err != nil {
		t.Fatalf("usernames are case-insensitive: %v", err)
	}
	for want, call := range map[error]func() error{
		ErrUsernameTaken:   func() error { _, err := s.Register(ctx, "Ravi", "x", pw); return err },
		ErrWeakPassword:    func() error { _, err := s.Register(ctx, "meena", "x", "short"); return err },
		ErrInvalidUsername: func() error { _, err := s.Register(ctx, "no spaces", "x", pw); return err },
		ErrBadCredentials:  func() error { _, err := s.Login(ctx, "ravi", "wrong password!"); return err },
	} {
		if err := call(); !errors.Is(err, want) {
			t.Errorf("want %v, got %v", want, err)
		}
	}
	if _, err := s.Login(ctx, "nobody", pw); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("an unknown user must look like a wrong password, got %v", err)
	}
}

func TestNothingSecretIsStoredInTheClear(t *testing.T) {
	s, pool := setup(t)
	session := register(t, s, "ravi")
	var dump string
	err := pool.QueryRow(context.Background(),
		"SELECT (SELECT string_agg(u::text, ' ') FROM users u) || ' ' || (SELECT string_agg(s::text || encode(s.refresh_hash, 'escape'), ' ') FROM sessions s)").Scan(&dump)
	if err != nil {
		t.Fatal(err)
	}
	for what, secret := range map[string]string{"password": pw, "refresh token": session.RefreshToken, "access token": session.AccessToken} {
		if strings.Contains(dump, secret) {
			t.Errorf("the database holds the %s", what)
		}
	}
}

func TestFiveWrongPasswordsLockTheAccountForAWhile(t *testing.T) {
	s, pool := setup(t)
	ctx := context.Background()
	register(t, s, "ravi")
	for range maxAttempts {
		s.Login(ctx, "ravi", "wrong password!")
	}
	if _, err := s.Login(ctx, "ravi", pw); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("the right password must be refused while locked, got %v", err)
	}
	if _, err := pool.Exec(ctx, "UPDATE users SET locked_until = now() - interval '1 second'"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Login(ctx, "ravi", "wrong password!"); !errors.Is(err, ErrBadCredentials) {
		t.Fatal(err)
	}
	// One mistake after the lock ran out must not lock again at once.
	if _, err := s.Login(ctx, "ravi", pw); err != nil {
		t.Fatalf("want to be able to sign in again: %v", err)
	}
}

func TestSimultaneousGuessesCannotSlipPastTheLimit(t *testing.T) {
	s, _ := setup(t)
	register(t, s, "ravi")
	var checkedAgainstTheRealHash atomic.Int32
	s.verify = func(encoded, password string) bool {
		if encoded != s.dummyHash {
			checkedAgainstTheRealHash.Add(1)
		}
		return VerifyPassword(encoded, password)
	}
	var wg sync.WaitGroup
	for range 30 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.Login(context.Background(), "ravi", "wrong password!")
		}()
	}
	wg.Wait()
	if n := checkedAgainstTheRealHash.Load(); n != maxAttempts {
		t.Fatalf("30 guesses at once: %d reached the real password, want %d", n, maxAttempts)
	}
}

func TestLogoutStopsTheAccessTokenAtOnce(t *testing.T) {
	s, _ := setup(t)
	ctx := context.Background()
	session := register(t, s, "ravi")
	id, err := s.Authenticate(ctx, session.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Logout(ctx, id); err != nil {
		t.Fatal(err)
	}
	// The JWT itself is still correctly signed and not expired.
	if _, _, err := s.signer.parse(session.AccessToken); err != nil {
		t.Fatalf("the token should still verify on its own: %v", err)
	}
	if signedIn(s, session) {
		t.Fatal("a logged-out token still works")
	}
	if _, err := s.Refresh(ctx, session.RefreshToken); !errors.Is(err, ErrInvalidRefresh) {
		t.Fatalf("a logged-out refresh token still works: %v", err)
	}
}

func TestRefreshRotatesAndReusingAnOldTokenEndsTheLogin(t *testing.T) {
	s, _ := setup(t)
	ctx := context.Background()
	first := register(t, s, "ravi")
	other, err := s.Login(ctx, "ravi", pw)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Refresh(ctx, first.RefreshToken)
	if err != nil || second.RefreshToken == first.RefreshToken {
		t.Fatalf("want a new refresh token: %v", err)
	}
	if !signedIn(s, first) || !signedIn(s, second) {
		t.Fatal("rotation must not cut off a valid access token")
	}
	// Someone presents the already used token: the owner or a thief, we cannot know which.
	if _, err := s.Refresh(ctx, first.RefreshToken); !errors.Is(err, ErrInvalidRefresh) {
		t.Fatal(err)
	}
	if signedIn(s, second) {
		t.Fatal("reuse must end this login")
	}
	if _, err := s.Refresh(ctx, second.RefreshToken); !errors.Is(err, ErrInvalidRefresh) {
		t.Fatalf("reuse must end this login's refresh tokens too: %v", err)
	}
	if !signedIn(s, other) {
		t.Fatal("a separate login must not be affected")
	}
}

func TestChangingThePasswordSignsEveryOtherPhoneOut(t *testing.T) {
	s, _ := setup(t)
	ctx := context.Background()
	mine := register(t, s, "ravi")
	stolen, err := s.Login(ctx, "ravi", pw)
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.Authenticate(ctx, mine.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChangePassword(ctx, id, "wrong password!", "a brand new secret"); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("want the current password to be required: %v", err)
	}
	fresh, err := s.ChangePassword(ctx, id, pw, "a brand new secret")
	if err != nil {
		t.Fatal(err)
	}
	if signedIn(s, stolen) || signedIn(s, mine) || !signedIn(s, fresh) {
		t.Fatal("only the new session may work")
	}
	if _, err := s.Login(ctx, "ravi", pw); !errors.Is(err, ErrBadCredentials) {
		t.Fatal("the old password still works")
	}
}

func TestOverHTTP(t *testing.T) {
	s, _ := setup(t)
	server := httptest.NewServer(Handler(s))
	defer server.Close()

	do := func(method, path, token, body string) *http.Response {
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
		res.Body.Close()
		return res
	}
	want := func(what string, res *http.Response, status int) {
		t.Helper()
		if res.StatusCode != status {
			t.Errorf("%s: got %d, want %d", what, res.StatusCode, status)
		}
	}
	session := register(t, s, "ravi")

	want("register", do("POST", "/v1/register", "", `{"username":"meena","display_name":"Meena","password":"correct horse battery"}`), 201)
	want("taken", do("POST", "/v1/register", "", `{"username":"meena","display_name":"M","password":"correct horse battery"}`), 409)
	want("bad login", do("POST", "/v1/session", "", `{"username":"meena","password":"nope nope nope"}`), 401)
	want("not JSON", do("POST", "/v1/session", "", `hello`), 400)
	want("too large", do("POST", "/v1/session", "", `{"username":"`+strings.Repeat("a", httpapi.MaxBody)+`"}`), 400)
	want("no token", do("DELETE", "/v1/session", "", ""), 401)
	want("token in the URL", do("DELETE", "/v1/session?access_token="+session.AccessToken, "", ""), 401)
	want("logout", do("DELETE", "/v1/session", session.AccessToken, ""), 204)
	want("same token again", do("DELETE", "/v1/session", session.AccessToken, ""), 401)

	limited := false
	for range 30 {
		if do("POST", "/v1/session", "", `{"username":"x","password":"y"}`).StatusCode == 429 {
			limited = true
		}
	}
	if !limited {
		t.Error("30 quick logins from one address were never rate limited")
	}
}
