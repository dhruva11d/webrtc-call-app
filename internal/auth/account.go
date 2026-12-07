package auth

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrInCall     = errors.New("end your call before deleting your account")
	ErrNoSuchUser = errors.New("no such user")
)

// DeleteAccount removes the user and, through the foreign keys, everything they own: logins, invite
// codes, device, connections and call history. It needs the password again, so a stolen phone with a
// valid token cannot erase the account.
func (s *Service) DeleteAccount(ctx context.Context, id Identity, password string) error {
	var username string
	err := s.pool.QueryRow(ctx, "SELECT username FROM users WHERE id = $1", id.UserID).Scan(&username)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUnauthorized
	}
	if err != nil {
		return err
	}
	_, hash, err := s.checkPassword(ctx, username, password)
	if err != nil {
		return err
	}
	// A right password ends the run of failures counted by checkPassword even if the delete is refused below.
	tag, err := s.pool.Exec(ctx, "UPDATE users SET failed_logins = 0, locked_until = NULL WHERE id = $1 AND password_hash = $2", id.UserID, hash)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrBadCredentials
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var inCall bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM call_participants WHERE user_id = $1 AND left_at IS NULL)", id.UserID).Scan(&inCall); err != nil {
			return err
		}
		if inCall {
			return ErrInCall
		}
		_, err := tx.Exec(ctx, "DELETE FROM users WHERE id = $1", id.UserID)
		return err
	})
}

// ResetPassword is the operator's way back in for someone who forgot the password: there is no email.
// It also ends every login of that user, because whoever had one may be the reason for the reset.
func ResetPassword(ctx context.Context, pool *pgxpool.Pool, username, newPassword string) error {
	username = strings.ToLower(strings.TrimSpace(username))
	if err := checkPasswordRules(newPassword, username); err != nil {
		return err
	}
	hash := HashPassword(newPassword)
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var id string
		err := tx.QueryRow(ctx, `
			UPDATE users SET password_hash = $2, failed_logins = 0, locked_until = NULL
			WHERE username = $1 AND deleted_at IS NULL RETURNING id`, username, hash).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoSuchUser
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE sessions SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL", id)
		return err
	})
}
