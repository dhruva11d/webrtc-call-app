// Package invites lets one person give another a personal code. Redeeming it creates a mutual
// connection, and only connected people can call each other.
package invites

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrInvalidCode = errors.New("that code does not work")
	ErrOwnCode     = errors.New("that is your own code")
	ErrNotFound    = errors.New("no such connection")
)

// A code is 16 random bytes: 128 bits, far beyond guessing, so a fast hash is enough to store it.
const codeBytes = 16

var (
	codeEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)
	codePattern  = regexp.MustCompile(`^[A-Z2-7]{26}$`)
	uuidPattern  = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

type Person struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
}

type Service struct{ pool *pgxpool.Pool }

func NewService(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// Create makes the user a new code and cancels the old one. The code is returned once: only its
// hash is stored, so it cannot be shown again.
func (s *Service) Create(ctx context.Context, userID string) (string, error) {
	// Simultaneous requests from one user collide on the one-live-code index: a loser retries. Each
	// collision means another request succeeded, so five attempts cover five at once.
	for range 5 {
		raw := make([]byte, codeBytes)
		rand.Read(raw)
		code := codeEncoding.EncodeToString(raw)
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "UPDATE invites SET revoked_at = now() WHERE owner_id = $1 AND revoked_at IS NULL", userID); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "INSERT INTO invites (owner_id, code_hash) VALUES ($1, $2)", userID, hashCode(code))
			return err
		})
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "one_live_invite_per_user" {
			continue
		}
		if err != nil {
			return "", err
		}
		return group(code), nil
	}
	return "", errors.New("could not make an invite code: too many requests at once")
}

// Redeem connects the user to the owner of a live code. Redeeming a code of someone already connected
// changes nothing and says so, which makes a retry after a lost reply harmless.
func (s *Service) Redeem(ctx context.Context, userID, code string) (owner Person, already bool, err error) {
	code, ok := normalize(code)
	if !ok {
		return Person{}, false, ErrInvalidCode
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			SELECT u.id, u.display_name
			FROM invites i JOIN users u ON u.id = i.owner_id AND u.deleted_at IS NULL
			WHERE i.code_hash = $1 AND i.revoked_at IS NULL`, hashCode(code)).Scan(&owner.ID, &owner.DisplayName)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInvalidCode
		}
		if err != nil {
			return err
		}
		if owner.ID == userID {
			return ErrOwnCode
		}

		var removed *string
		err = tx.QueryRow(ctx, `
			SELECT removed_at::text FROM connections
			WHERE user_low = least($1::uuid, $2::uuid) AND user_high = greatest($1::uuid, $2::uuid) FOR UPDATE`,
			userID, owner.ID).Scan(&removed)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			// If the other person redeems our code at this very moment, theirs wins and ours is a no-op.
			tag, err := tx.Exec(ctx, `
				INSERT INTO connections (user_low, user_high)
				VALUES (least($1::uuid, $2::uuid), greatest($1::uuid, $2::uuid)) ON CONFLICT DO NOTHING`, userID, owner.ID)
			already = err == nil && tag.RowsAffected() == 0
			return err
		case err != nil:
			return err
		case removed == nil:
			already = true
			return nil
		}
		_, err = tx.Exec(ctx, `
			UPDATE connections SET removed_at = NULL, created_at = now()
			WHERE user_low = least($1::uuid, $2::uuid) AND user_high = greatest($1::uuid, $2::uuid)`, userID, owner.ID)
		return err
	})
	if err != nil {
		return Person{}, false, err
	}
	return owner, already, nil
}

// List returns the people the user can call: names only, never usernames.
func (s *Service) List(ctx context.Context, userID string) ([]Person, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT u.id, u.display_name
		FROM connections c
		JOIN users u ON u.id = CASE WHEN c.user_low = $1 THEN c.user_high ELSE c.user_low END AND u.deleted_at IS NULL
		WHERE (c.user_low = $1 OR c.user_high = $1) AND c.removed_at IS NULL
		ORDER BY lower(u.display_name), u.id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	people := []Person{}
	for rows.Next() {
		var p Person
		if err := rows.Scan(&p.ID, &p.DisplayName); err != nil {
			return nil, err
		}
		people = append(people, p)
	}
	return people, rows.Err()
}

// Remove ends the connection for both people. A call that is already ringing or running is not cut.
func (s *Service) Remove(ctx context.Context, userID, otherID string) error {
	otherID = strings.ToLower(otherID)
	if !uuidPattern.MatchString(otherID) {
		return ErrNotFound
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE connections SET removed_at = now()
		WHERE user_low = least($1::uuid, $2::uuid) AND user_high = greatest($1::uuid, $2::uuid) AND removed_at IS NULL`,
		userID, otherID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func hashCode(code string) []byte {
	sum := sha256.Sum256([]byte(code))
	return sum[:]
}

// normalize accepts what a person might type: any case, with or without spaces and hyphens.
func normalize(code string) (string, bool) {
	code = strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(code))
	return code, codePattern.MatchString(code)
}

// group splits a code into blocks of four, which is easier to read aloud and to copy.
func group(code string) string {
	var parts []string
	for len(code) > 4 {
		parts = append(parts, code[:4])
		code = code[4:]
	}
	return strings.Join(append(parts, code), "-")
}
