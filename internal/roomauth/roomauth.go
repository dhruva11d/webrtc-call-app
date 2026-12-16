package roomauth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	RolePublish   = "pub"
	RoleSubscribe = "sub"
	RoleMetrics   = "metrics"
	MinSecretLen  = 16
)

type Auth struct {
	secret []byte
	now    func() time.Time
}

// New returns an Auth that checks tokens, or nil when secret is empty (open lab mode).
func New(secret string) (*Auth, error) {
	if secret == "" {
		return nil, nil
	}
	if len(secret) < MinSecretLen {
		return nil, fmt.Errorf("room secret must be at least %d characters", MinSecretLen)
	}
	return &Auth{secret: []byte(secret), now: time.Now}, nil
}

func (a *Auth) mac(role, room, user string, exp int64) string {
	m := hmac.New(sha256.New, a.secret)
	fmt.Fprintf(m, "%s|%s|%s|%d", role, room, user, exp)
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// Sign makes a token for a publisher (role pub, room, user) or a viewer (role sub, room, empty user).
func (a *Auth) Sign(role, room, user string, ttl time.Duration) string {
	exp := a.now().Add(ttl).Unix()
	return strconv.FormatInt(exp, 10) + "." + a.mac(role, room, user, exp)
}

var ErrDenied = errors.New("invalid or expired token")

// Verify accepts an ordinary token, or a call token made of two ordinary tokens joined by "~"
// (publisher token and viewer token), so one string lets a phone publish as itself and watch its room.
func (a *Auth) Verify(token, role, room, user string) error {
	if a == nil {
		return nil
	}
	parts := strings.Split(token, "~")
	if len(parts) > 2 {
		return ErrDenied
	}
	for _, p := range parts {
		if a.verifyOne(p, role, room, user) == nil {
			return nil
		}
	}
	return ErrDenied
}

// CallToken signs a token that publishes as user and views everyone in room.
func (a *Auth) CallToken(room, user string, ttl time.Duration) string {
	return a.Sign(RolePublish, room, user, ttl) + "~" + a.Sign(RoleSubscribe, room, "", ttl)
}

func (a *Auth) verifyOne(token, role, room, user string) error {
	expStr, sig, ok := strings.Cut(token, ".")
	if !ok {
		return ErrDenied
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || a.now().Unix() > exp {
		return ErrDenied
	}
	if !hmac.Equal([]byte(sig), []byte(a.mac(role, room, user, exp))) {
		return ErrDenied
	}
	return nil
}

// requestToken reads the token from the Authorization header, which the call flow uses so that no token
// is ever in a URL or a log. The lab pages still send ?token=, so that is the fallback when there is no
// header at all. A header that is present but wrong is not rescued by the query.
func requestToken(r *http.Request) string {
	if h := r.Header.Get("Authorization"); h != "" {
		return strings.TrimPrefix(h, "Bearer ")
	}
	return r.URL.Query().Get("token")
}

// Check writes 401 and returns false when the request's token does not fit.
func (a *Auth) Check(w http.ResponseWriter, r *http.Request, role, room, user string) bool {
	token := requestToken(r)
	if err := a.Verify(token, role, room, user); err != nil {
		// validate:allow M26 denyReason returns a short reason such as "expired"; the token itself is never in it
		log.Printf("auth denied: %s", a.denyReason(token, role, room, user))
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return false
	}
	return true
}

// denyReason says why a token failed without echoing it, so an operator can tell a restarted secret from a typo.
func (a *Auth) denyReason(token, role, room, user string) string {
	who := fmt.Sprintf("needs role=%s room=%s user=%q", role, room, user)
	if token == "" {
		return "no token sent, " + who
	}
	expired := false
	for _, p := range strings.Split(token, "~") {
		if e, _, ok := strings.Cut(p, "."); ok {
			if exp, err := strconv.ParseInt(e, 10, 64); err == nil && a.now().Unix() > exp {
				expired = true
			}
		}
	}
	if expired {
		return "token expired, " + who
	}
	return "token does not match the server secret, role, room or user (a restart with another secret, or a different name or case), " + who
}
