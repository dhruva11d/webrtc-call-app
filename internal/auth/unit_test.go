package auth

import (
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

var testKey = []byte("0123456789abcdef0123456789abcdef")

func TestThePasswordHashIsSaltedAndVerifies(t *testing.T) {
	a, b := HashPassword("correct horse battery"), HashPassword("correct horse battery")
	if a == b {
		t.Fatal("the same password must not give the same hash twice")
	}
	if !strings.HasPrefix(a, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("unexpected format: %.40s", a)
	}
	if !VerifyPassword(a, "correct horse battery") || VerifyPassword(a, "correct horse batterY") {
		t.Fatal("verification is wrong")
	}
	if VerifyPassword("not a hash", "x") {
		t.Fatal("garbage must not verify")
	}
}

func TestForgedAndStaleTokensAreRefused(t *testing.T) {
	s, err := newSigner(testKey)
	if err != nil {
		t.Fatal(err)
	}
	good, _, err := s.issue("user-1", "session-1")
	if err != nil {
		t.Fatal(err)
	}
	if u, sid, err := s.parse(good); err != nil || u != "user-1" || sid != "session-1" {
		t.Fatalf("the good token must pass: %q %q %v", u, sid, err)
	}

	valid := func() jwt.MapClaims {
		return jwt.MapClaims{"sub": "user-1", "sid": "session-1", "iss": issuer, "aud": audience, "exp": time.Now().Add(time.Minute).Unix()}
	}
	with := func(key string, value any) jwt.MapClaims {
		c := valid()
		if value == nil {
			delete(c, key)
		} else {
			c[key] = value
		}
		return c
	}
	sign := func(method jwt.SigningMethod, key any, c jwt.MapClaims) string {
		token, err := jwt.NewWithClaims(method, c).SignedString(key)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	parts := strings.Split(good, ".")
	otherUser := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"user-2","sid":"session-1","iss":"call-app","aud":"call-app-api","exp":9999999999}`))

	for name, token := range map[string]string{
		"no signature (alg none)": sign(jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, valid()),
		"another algorithm":       sign(jwt.SigningMethodHS512, testKey, valid()),
		"another key":             sign(jwt.SigningMethodHS256, []byte(strings.Repeat("x", 32)), valid()),
		"edited payload":          parts[0] + "." + otherUser + "." + parts[2],
		"expired":                 sign(jwt.SigningMethodHS256, testKey, with("exp", time.Now().Add(-time.Second).Unix())),
		"no expiry":               sign(jwt.SigningMethodHS256, testKey, with("exp", nil)),
		"wrong issuer":            sign(jwt.SigningMethodHS256, testKey, with("iss", "someone-else")),
		"wrong audience":          sign(jwt.SigningMethodHS256, testKey, with("aud", "another-api")),
		"no session id":           sign(jwt.SigningMethodHS256, testKey, with("sid", nil)),
		"garbage":                 "a.b.c",
	} {
		if _, _, err := s.parse(token); err == nil {
			t.Errorf("accepted a token with %s", name)
		}
	}
}

func TestAShortSigningKeyIsRefused(t *testing.T) {
	if _, err := newSigner([]byte("short")); err == nil {
		t.Fatal("want an error")
	}
}

// Compare with: go test -run XXX -bench . ./internal/auth/
func BenchmarkGuessWithFastHash(b *testing.B) {
	for b.Loop() {
		sha256.Sum256([]byte("correct horse battery"))
	}
}

func BenchmarkGuessWithArgon2id(b *testing.B) {
	hash := HashPassword("correct horse battery")
	for b.Loop() {
		VerifyPassword(hash, "a wrong guess")
	}
}
