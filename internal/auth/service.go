package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	refreshTTL   = 30 * 24 * time.Hour
	maxAttempts  = 5
	lockDuration = 15 * time.Minute
	// Each verification holds 19 MiB, so a flood of logins must not run them all at once.
	maxHashing = 4
)

var (
	ErrInvalidUsername    = errors.New("username must be 3 to 24 of a-z, 0-9 and _")
	ErrInvalidDisplayName = errors.New("display name must be 1 to 50 characters")
	ErrUsernameTaken      = errors.New("that username is taken")
	ErrBadCredentials     = errors.New("wrong username or password")
	ErrInvalidRefresh     = errors.New("sign in again")
)

var usernamePattern = regexp.MustCompile(`^[a-z0-9_]{3,24}$`)

type User struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

type Session struct {
	AccessToken     string    `json:"access_token"`
	AccessExpiresAt time.Time `json:"access_expires_at"`
	RefreshToken    string    `json:"refresh_token"`
	User            User      `json:"user"`
}

// Identity is who a verified access token belongs to.
type Identity struct{ UserID, SessionID string }

type Service struct {
	pool    *pgxpool.Pool
	signer  *signer
	hashing chan struct{}
	// A real hash of a random password: unknown usernames cost the same time as wrong passwords.
	dummyHash string
	verify    func(encoded, password string) bool
}

func NewService(pool *pgxpool.Pool, signingKey []byte) (*Service, error) {
	s, err := newSigner(signingKey)
	if err != nil {
		return nil, err
	}
	return &Service{
		pool:      pool,
		signer:    s,
		hashing:   make(chan struct{}, maxHashing),
		dummyHash: HashPassword(randomToken()),
		verify:    VerifyPassword,
	}, nil
}

func (s *Service) slow(f func()) {
	s.hashing <- struct{}{}
	defer func() { <-s.hashing }()
	f()
}

func randomToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func (s *Service) Register(ctx context.Context, username, displayName, password string) (Session, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	displayName = strings.TrimSpace(displayName)
	if !usernamePattern.MatchString(username) {
		return Session{}, ErrInvalidUsername
	}
	if n := utf8.RuneCountInString(displayName); n < 1 || n > 50 {
		return Session{}, ErrInvalidDisplayName
	}
	if err := checkPasswordRules(password, username); err != nil {
		return Session{}, err
	}
	var hash string
	s.slow(func() { hash = HashPassword(password) })

	var out Session
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		user := User{Username: username, DisplayName: displayName}
		err := tx.QueryRow(ctx, "INSERT INTO users (username, display_name, password_hash) VALUES ($1, $2, $3) RETURNING id",
			username, displayName, hash).Scan(&user.ID)
		if err != nil {
			return err
		}
		out, err = s.newSession(ctx, tx, user, "")
		return err
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "users_username_key" {
		return Session{}, ErrUsernameTaken
	}
	return out, err
}

func (s *Service) Login(ctx context.Context, username, password string) (Session, error) {
	user, hash, err := s.checkPassword(ctx, username, password)
	if err != nil {
		return Session{}, err
	}
	var out Session
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Matching the hash again locks the row against a password change that is happening now:
		// the old password must not create a session after that change revoked them all.
		tag, err := tx.Exec(ctx, "UPDATE users SET failed_logins = 0, locked_until = NULL WHERE id = $1 AND password_hash = $2", user.ID, hash)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrBadCredentials
		}
		out, err = s.newSession(ctx, tx, user, "")
		return err
	})
	return out, err
}

// checkPassword counts the attempt before checking it. Counting afterwards would let any number of
// simultaneous guesses through before the first failure was recorded.
func (s *Service) checkPassword(ctx context.Context, username, password string) (User, string, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	if len(password) > maxPasswordBytes {
		return User{}, "", ErrBadCredentials
	}
	user := User{Username: username}
	var hash string
	err := s.pool.QueryRow(ctx, `
		UPDATE users SET
			failed_logins = CASE WHEN locked_until IS NULL THEN failed_logins + 1 ELSE 1 END,
			locked_until  = CASE WHEN locked_until IS NULL AND failed_logins + 1 >= $2
			                     THEN now() + $3 * interval '1 microsecond' END
		WHERE username = $1 AND deleted_at IS NULL AND (locked_until IS NULL OR locked_until <= now())
		RETURNING id, display_name, password_hash`,
		username, maxAttempts, lockDuration.Microseconds()).Scan(&user.ID, &user.DisplayName, &hash)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		// Unknown or locked: same message and same work as a wrong password.
		s.slow(func() { s.verify(s.dummyHash, password) })
		return User{}, "", ErrBadCredentials
	case err != nil:
		return User{}, "", err
	}
	var ok bool
	s.slow(func() { ok = s.verify(hash, password) })
	if !ok {
		return User{}, "", ErrBadCredentials
	}
	return user, hash, nil
}

// newSession stores a new refresh token and signs an access token. An empty family starts a new login.
func (s *Service) newSession(ctx context.Context, tx pgx.Tx, user User, family string) (Session, error) {
	refresh := randomToken()
	err := tx.QueryRow(ctx, `
		INSERT INTO sessions (user_id, family_id, refresh_hash, expires_at)
		VALUES ($1, coalesce(nullif($2, '')::uuid, gen_random_uuid()), $3, now() + $4 * interval '1 microsecond')
		RETURNING family_id`, user.ID, family, hashToken(refresh), refreshTTL.Microseconds()).Scan(&family)
	if err != nil {
		return Session{}, err
	}
	access, expires, err := s.signer.issue(user.ID, family)
	if err != nil {
		return Session{}, err
	}
	return Session{AccessToken: access, AccessExpiresAt: expires.UTC(), RefreshToken: refresh, User: user}, nil
}

// Refresh trades a refresh token for a new pair. Presenting one that was already traded means two
// parties hold it, so the whole login is revoked.
func (s *Service) Refresh(ctx context.Context, refresh string) (Session, error) {
	hash := hashToken(refresh)
	var out Session
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var user User
		var family string
		err := tx.QueryRow(ctx, `
			UPDATE sessions s SET rotated_at = now()
			FROM users u
			WHERE s.refresh_hash = $1 AND s.rotated_at IS NULL AND s.revoked_at IS NULL AND s.expires_at > now()
			  AND u.id = s.user_id AND u.deleted_at IS NULL
			  AND NOT EXISTS (SELECT 1 FROM sessions r WHERE r.family_id = s.family_id AND r.revoked_at IS NOT NULL)
			RETURNING u.id, u.username, u.display_name, s.family_id`, hash).
			Scan(&user.ID, &user.Username, &user.DisplayName, &family)
		if err != nil {
			return err
		}
		out, err = s.newSession(ctx, tx, user, family)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		if _, err := s.pool.Exec(ctx, `
			UPDATE sessions SET revoked_at = now()
			WHERE revoked_at IS NULL
			  AND family_id = (SELECT family_id FROM sessions WHERE refresh_hash = $1 AND rotated_at IS NOT NULL)`, hash); err != nil {
			return Session{}, err
		}
		return Session{}, ErrInvalidRefresh
	}
	return out, err
}

// Authenticate accepts an access token only if it verifies and its login has not been revoked.
func (s *Service) Authenticate(ctx context.Context, access string) (Identity, error) {
	userID, family, err := s.signer.parse(access)
	if err != nil {
		return Identity{}, err
	}
	alive, err := s.live(ctx, family, userID)
	if err != nil {
		return Identity{}, err
	}
	if !alive {
		return Identity{}, ErrUnauthorized
	}
	return Identity{UserID: userID, SessionID: family}, nil
}

// StillSignedIn reports whether a login is still valid, without looking at any token. A long-lived
// WebSocket uses it, since its access token expires after 15 minutes but the socket may not.
func (s *Service) StillSignedIn(ctx context.Context, id Identity) (bool, error) {
	return s.live(ctx, id.SessionID, id.UserID)
}

func (s *Service) live(ctx context.Context, family, userID string) (alive bool, err error) {
	err = s.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM sessions s JOIN users u ON u.id = s.user_id AND u.deleted_at IS NULL
		               WHERE s.family_id = $1 AND s.user_id = $2 AND s.rotated_at IS NULL AND s.expires_at > now())
		   AND NOT EXISTS (SELECT 1 FROM sessions WHERE family_id = $1 AND revoked_at IS NOT NULL)`,
		family, userID).Scan(&alive)
	return alive, err
}

// Logout ends this login and unregisters the user's phone for push. There is one device per user, and
// if the token stayed, the next person to sign in on that phone would be rung for this user's calls.
func (s *Service) Logout(ctx context.Context, id Identity) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "UPDATE sessions SET revoked_at = now() WHERE family_id = $1 AND revoked_at IS NULL", id.SessionID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "DELETE FROM devices WHERE user_id = $1", id.UserID)
		return err
	})
}

// ChangePassword revokes every login of the user and returns a fresh one for this phone.
func (s *Service) ChangePassword(ctx context.Context, id Identity, current, next string) (Session, error) {
	user := User{ID: id.UserID}
	var hash string
	if err := s.pool.QueryRow(ctx, "SELECT username, display_name FROM users WHERE id = $1", id.UserID).Scan(&user.Username, &user.DisplayName); err != nil {
		return Session{}, err
	}
	if err := checkPasswordRules(next, user.Username); err != nil {
		return Session{}, err
	}
	// The same check as login, so guesses made from a stolen phone hit the same lockout.
	if _, _, err := s.checkPassword(ctx, user.Username, current); err != nil {
		return Session{}, err
	}
	s.slow(func() { hash = HashPassword(next) })

	var out Session
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "UPDATE users SET password_hash = $2, failed_logins = 0, locked_until = NULL WHERE id = $1", user.ID, hash); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE sessions SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL", user.ID); err != nil {
			return err
		}
		var err error
		out, err = s.newSession(ctx, tx, user, "")
		return err
	})
	return out, err
}
