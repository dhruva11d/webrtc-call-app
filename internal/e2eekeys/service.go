// Package e2eekeys keeps the public halves of each device's end-to-end encryption keys and hands them to the people who
// may call each other (docs/group-call/16). Private keys and call keys never reach the server.
package e2eekeys

import (
	"context"
	"crypto/ecdh"
	"errors"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Keep is how many devices of one person are remembered; the oldest are forgotten.
const Keep = 5

var (
	ErrInvalid  = errors.New("a device id and two P-256 public keys are needed")
	ErrTaken    = errors.New("this device id belongs to somebody else")
	ErrNotFound = errors.New("no such person")
)

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Key is one device's public keys, as uncompressed P-256 points (base64 in JSON).
type Key struct {
	DeviceID string `json:"device_id"`
	ECDH     []byte `json:"ecdh_public"`
	Sign     []byte `json:"sign_public"`
}

type Service struct{ pool *pgxpool.Pool }

func NewService(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// ECDSA and ECDH P-256 public keys are both points on the same curve.
func point(b []byte) bool {
	_, err := ecdh.P256().NewPublicKey(b)
	return err == nil
}

// Register saves or replaces the public keys of one of the person's devices.
func (s *Service) Register(ctx context.Context, userID string, k Key) error {
	k.DeviceID = strings.ToLower(k.DeviceID)
	if !uuidPattern.MatchString(k.DeviceID) || !point(k.ECDH) || !point(k.Sign) {
		return ErrInvalid
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			INSERT INTO device_keys (device_id, user_id, ecdh_public, sign_public) VALUES ($1, $2, $3, $4)
			ON CONFLICT (device_id) DO UPDATE SET ecdh_public = $3, sign_public = $4, created_at = now()
			WHERE device_keys.user_id = $2`, k.DeviceID, userID, k.ECDH, k.Sign)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrTaken
		}
		_, err = tx.Exec(ctx, `
			DELETE FROM device_keys WHERE user_id = $1 AND device_id NOT IN
				(SELECT device_id FROM device_keys WHERE user_id = $1 ORDER BY created_at DESC LIMIT $2)`, userID, Keep)
		return err
	})
}

// For returns the public keys of a person's devices to themself, to a connection of theirs and to somebody in the same
// call. Everybody else gets ErrNotFound, the same answer as for an id that does not exist.
func (s *Service) For(ctx context.Context, viewerID, userID string) ([]Key, error) {
	userID = strings.ToLower(userID)
	if !uuidPattern.MatchString(userID) {
		return nil, ErrNotFound
	}
	var allowed bool
	if err := s.pool.QueryRow(ctx, `
		SELECT $1::uuid = $2::uuid
		    OR EXISTS (SELECT 1 FROM connections
		               WHERE user_low = least($1::uuid, $2::uuid) AND user_high = greatest($1::uuid, $2::uuid) AND removed_at IS NULL)
		    OR EXISTS (SELECT 1 FROM call_participants a JOIN call_participants b ON b.call_id = a.call_id
		               WHERE a.user_id = $1::uuid AND b.user_id = $2::uuid AND a.left_at IS NULL AND b.left_at IS NULL)`,
		viewerID, userID).Scan(&allowed); err != nil {
		return nil, err
	}
	if !allowed {
		return nil, ErrNotFound
	}
	rows, err := s.pool.Query(ctx, "SELECT device_id, ecdh_public, sign_public FROM device_keys WHERE user_id = $1 ORDER BY created_at DESC", userID)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (k Key, err error) {
		err = r.Scan(&k.DeviceID, &k.ECDH, &k.Sign)
		return
	})
	if out == nil {
		out = []Key{}
	}
	return out, err
}
