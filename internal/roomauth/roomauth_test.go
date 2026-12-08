package roomauth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const secret = "0123456789abcdef-test-secret"

func newAuth(t *testing.T) *Auth {
	t.Helper()
	a, err := New(secret)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestEmptySecretMeansOpenAndShortSecretIsRefused(t *testing.T) {
	a, err := New("")
	if a != nil || err != nil {
		t.Fatal("empty secret must give a nil, open Auth")
	}
	if err := a.Verify("anything", RolePublish, "r", "u"); err != nil {
		t.Fatal("a nil Auth must allow every request")
	}
	if _, err := New("short"); err == nil {
		t.Fatal("a short secret must be refused")
	}
}

func TestTokenIsBoundToRoleRoomAndUser(t *testing.T) {
	a := newAuth(t)
	tok := a.Sign(RolePublish, "demo", "alice", time.Hour)
	if err := a.Verify(tok, RolePublish, "demo", "alice"); err != nil {
		t.Fatalf("the exact token must verify: %v", err)
	}
	for name, args := range map[string][3]string{
		"other role": {RoleSubscribe, "demo", "alice"},
		"other room": {RolePublish, "other", "alice"},
		"other user": {RolePublish, "demo", "bob"},
	} {
		if a.Verify(tok, args[0], args[1], args[2]) == nil {
			t.Errorf("%s must not verify", name)
		}
	}
}

func TestExpiredTamperedAndMalformedTokensAreDenied(t *testing.T) {
	a := newAuth(t)
	tok := a.Sign(RoleSubscribe, "demo", "", time.Hour)
	a.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if a.Verify(tok, RoleSubscribe, "demo", "") == nil {
		t.Fatal("an expired token must be denied")
	}
	a.now = time.Now
	other := newAuth(t)
	other.secret = []byte("a-different-secret-entirely")
	if a.Verify(other.Sign(RoleSubscribe, "demo", "", time.Hour), RoleSubscribe, "demo", "") == nil {
		t.Fatal("a token signed with another secret must be denied")
	}
	for _, bad := range []string{"", "x", "123.", ".abc", "abc.def", "99999999999.AAAA"} {
		if a.Verify(bad, RoleSubscribe, "demo", "") == nil {
			t.Errorf("malformed token %q must be denied", bad)
		}
	}
}

func TestSubscriberTokenCannotBeUsedAsPublisherToken(t *testing.T) {
	a := newAuth(t)
	tok := a.Sign(RoleSubscribe, "demo", "", time.Hour)
	if a.Verify(tok, RolePublish, "demo", "") == nil {
		t.Fatal("a viewer token must not let anyone publish")
	}
}

func TestCheckWrites401(t *testing.T) {
	a := newAuth(t)
	w := httptest.NewRecorder()
	if a.Check(w, httptest.NewRequest(http.MethodGet, "/x?token=bad", nil), RolePublish, "r", "u") || w.Code != http.StatusUnauthorized {
		t.Fatalf("want false and 401, got code %d", w.Code)
	}
	ok := httptest.NewRecorder()
	url := "/x?token=" + a.Sign(RolePublish, "r", "u", time.Hour)
	if !a.Check(ok, httptest.NewRequest(http.MethodGet, url, nil), RolePublish, "r", "u") {
		t.Fatal("a valid token must pass")
	}
}

func TestCallTokenPublishesAsItsUserAndViewsItsRoomOnly(t *testing.T) {
	a := newAuth(t)
	tok := a.CallToken("demo", "alice", time.Hour)
	for _, c := range []struct {
		role, room, user string
		ok               bool
	}{
		{RolePublish, "demo", "alice", true},
		{RoleSubscribe, "demo", "", true},
		{RolePublish, "demo", "bob", false},
		{RolePublish, "other", "alice", false},
		{RoleSubscribe, "other", "", false},
		{RoleMetrics, "*", "", false},
	} {
		if err := a.Verify(tok, c.role, c.room, c.user); (err == nil) != c.ok {
			t.Errorf("%+v: ok=%v err=%v", c, c.ok, err)
		}
	}
}

func TestCallTokenCannotBeStretchedOrForged(t *testing.T) {
	a := newAuth(t)
	pub := a.Sign(RolePublish, "demo", "alice", time.Hour)
	for name, tok := range map[string]string{
		"three parts":       pub + "~" + pub + "~" + pub,
		"empty second part": pub + "~",
		"forged second":     pub + "~" + "9999999999.AAAA",
		"expired viewer":    pub + "~" + a.Sign(RoleSubscribe, "demo", "", -time.Hour),
	} {
		if err := a.Verify(tok, RoleSubscribe, "demo", ""); err == nil {
			t.Errorf("%s must not view the room", name)
		}
	}
}

func TestDenyReasonNamesTheCauseButNeverTheToken(t *testing.T) {
	a := newAuth(t)
	good := a.Sign(RolePublish, "demo", "alice", time.Hour)
	expired := a.Sign(RolePublish, "demo", "alice", -time.Hour)
	other, _ := New("another-secret-0123456789")
	foreign := other.Sign(RolePublish, "demo", "alice", time.Hour)
	for name, c := range map[string]struct{ token, want string }{
		"empty":   {"", "no token"},
		"expired": {expired, "expired"},
		"foreign": {foreign, "does not match"},
		"name":    {good, "does not match"},
	} {
		user := "alice"
		if name == "name" {
			user = "Alice"
		}
		got := a.denyReason(c.token, RolePublish, "demo", user)
		if !strings.Contains(got, c.want) {
			t.Errorf("%s: %q should mention %q", name, got, c.want)
		}
		if c.token != "" && strings.Contains(got, c.token) {
			t.Errorf("%s: the reason must not contain the token", name)
		}
	}
}

func TestTheTokenMayComeInTheAuthorizationHeaderAndTheHeaderWins(t *testing.T) {
	a := newAuth(t)
	good := a.Sign(RolePublish, "demo", "alice", time.Hour)
	bad := a.Sign(RolePublish, "demo", "mallory", time.Hour)
	try := func(header, query string) int {
		req := httptest.NewRequest("POST", "/x?token="+query, nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		w := httptest.NewRecorder()
		if a.Check(w, req, RolePublish, "demo", "alice") {
			return 200
		}
		return w.Code
	}
	if got := try("Bearer "+good, ""); got != 200 {
		t.Fatalf("a header token must work, got %d", got)
	}
	if got := try("", good); got != 200 {
		t.Fatalf("the query token of the lab pages must still work, got %d", got)
	}
	if got := try("Bearer "+bad, good); got != 401 {
		t.Fatalf("a wrong header must not be rescued by a right query token, got %d", got)
	}
	if got := try("Bearer", ""); got != 401 {
		t.Fatalf("an empty bearer must be denied, got %d", got)
	}
}
