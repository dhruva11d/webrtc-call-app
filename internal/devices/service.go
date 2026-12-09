// Package devices keeps the one push token each user's phone registers, which is how the server will
// wake that phone for an incoming call.
package devices

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrInvalid = errors.New("push_token must be 1 to 4096 characters and app_version at most 32")

type Service struct{ pool *pgxpool.Pool }

func NewService(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

func (s *Service) Token(ctx context.Context, userID string) (string, error) {
	var token string
	err := s.pool.QueryRow(ctx, "SELECT push_token FROM devices WHERE user_id = $1", userID).Scan(&token)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return token, err
}

// Forget removes a device whose token Firebase says is dead, so nobody keeps pushing to it.
func (s *Service) Forget(ctx context.Context, token string) error {
	_, err := s.pool.Exec(ctx, "DELETE FROM devices WHERE push_token = $1", token)
	return err
}

// Register makes pushToken the user's one device. If the token was registered by someone else, such as
// the previous owner of the phone, it moves: a token must never ring two accounts.
func (s *Service) Register(ctx context.Context, userID, pushToken, appVersion string) error {
	pushToken = strings.TrimSpace(pushToken)
	if n := utf8.RuneCountInString(pushToken); n < 1 || n > 4096 || utf8.RuneCountInString(appVersion) > 32 {
		return ErrInvalid
	}
	// Two accounts registering one token at the same moment collide on the unique token: the loser retries.
	for range 3 {
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "DELETE FROM devices WHERE push_token = $1 AND user_id <> $2", pushToken, userID); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `
				INSERT INTO devices (user_id, push_token, app_version) VALUES ($1, $2, $3)
				ON CONFLICT (user_id) DO UPDATE SET push_token = $2, app_version = $3, last_seen_at = now()`,
				userID, pushToken, appVersion)
			return err
		})
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" {
			continue
		}
		return err
	}
	return errors.New("could not register the device: too many changes at once")
}
