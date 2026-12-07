package auth

import (
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	AccessTTL = 15 * time.Minute

	issuer      = "call-app"
	audience    = "call-app-api"
	minKeyBytes = 32
)

var ErrUnauthorized = errors.New("not signed in")

type claims struct {
	SessionID string `json:"sid"`
	jwt.RegisteredClaims
}

type signer struct {
	key []byte
	now func() time.Time
}

func newSigner(key []byte) (*signer, error) {
	if len(key) < minKeyBytes {
		return nil, errors.New("the token signing key must be at least 32 bytes")
	}
	return &signer{key: key, now: time.Now}, nil
}

func (s *signer) issue(userID, sessionID string) (string, time.Time, error) {
	now := s.now()
	expires := now.Add(AccessTTL)
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims{
		SessionID: sessionID,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    issuer,
			Audience:  jwt.ClaimStrings{audience},
			Subject:   userID,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(expires),
		},
	}).SignedString(s.key)
	return token, expires, err
}

// parse checks algorithm, signature, expiry, issuer and audience. It does not know about logout:
// the caller must still ask the database whether the session is alive.
func (s *signer) parse(token string) (userID, sessionID string, err error) {
	var c claims
	_, err = jwt.ParseWithClaims(token, &c,
		func(*jwt.Token) (any, error) { return s.key, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(issuer),
		jwt.WithAudience(audience),
		jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(s.now))
	if err != nil || c.Subject == "" || c.SessionID == "" {
		return "", "", ErrUnauthorized
	}
	return c.Subject, c.SessionID, nil
}
