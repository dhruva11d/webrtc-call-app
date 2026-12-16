package calls

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// ErrE2EERequired is an app that cannot encrypt asking to be in an encrypted call.
var ErrE2EERequired = errors.New("this call needs an app that can encrypt it")

// StartOption sets something about a new call that cannot change afterwards.
type StartOption func(*startOptions)

type startOptions struct{ e2ee bool }

// Encrypted says whether the new call is end-to-end encrypted.
func Encrypted(on bool) StartOption { return func(o *startOptions) { o.e2ee = on } }

func options(opts []StartOption) (o startOptions) {
	for _, f := range opts {
		f(&o)
	}
	return o
}

// JoinOption says something about the app that asks to join by link.
type JoinOption int

// WithoutEncryption is an app that cannot encrypt: an encrypted call refuses it.
const WithoutEncryption JoinOption = 1

func cannotEncrypt(opts []JoinOption) bool { return slices.Contains(opts, WithoutEncryption) }

// IsEncrypted says whether a call the person has a row in is encrypted; for anyone else it is false.
func (s *Store) IsEncrypted(ctx context.Context, callID, userID string) (bool, error) {
	callID, userID = strings.ToLower(callID), strings.ToLower(userID)
	if !validIDs(callID, userID) {
		return false, nil
	}
	var on bool
	err := s.pool.QueryRow(ctx, `
		SELECT c.e2ee FROM calls c JOIN call_participants p ON p.call_id = c.id AND p.user_id = $2 WHERE c.id = $1`, callID, userID).Scan(&on)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return on, err
}

// HasDeviceKey says whether the person has ever registered an app that can encrypt.
func (s *Store) HasDeviceKey(ctx context.Context, userID string) (bool, error) {
	userID = strings.ToLower(userID)
	if !uuidPattern.MatchString(userID) {
		return false, nil
	}
	var ok bool
	err := s.pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM device_keys WHERE user_id = $1)", userID).Scan(&ok)
	return ok, err
}

// OwnsDevice says whether this device id has keys registered by this person.
func (s *Store) OwnsDevice(ctx context.Context, userID, deviceID string) (bool, error) {
	userID, deviceID = strings.ToLower(userID), strings.ToLower(deviceID)
	if !validIDs(userID, deviceID) {
		return false, nil
	}
	var ok bool
	err := s.pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM device_keys WHERE user_id = $1 AND device_id = $2)", userID, deviceID).Scan(&ok)
	return ok, err
}

// KeyCall is what the server needs to pass a call key on: who is in the encrypted call and who makes its keys.
type KeyCall struct {
	Leader string
	Joined []string
}

// KeyCall returns it to a person who is in the call now; anyone else, an unencrypted call and a call that is over get
// ErrNotFound. In a 1:1 call nobody is in until it is answered.
func (s *Store) KeyCall(ctx context.Context, callID, userID string) (KeyCall, error) {
	callID, userID = strings.ToLower(callID), strings.ToLower(userID)
	if !validIDs(callID, userID) {
		return KeyCall{}, ErrNotFound
	}
	rows, err := s.pool.Query(ctx, `
		SELECT coalesce(c.host_id, c.initiator_id), p.user_id
		FROM calls c JOIN call_participants p ON p.call_id = c.id
		WHERE c.id = $1 AND c.e2ee AND c.state <> 'ended' AND p.left_at IS NULL
		  AND CASE WHEN c.kind = 'group' THEN p.status = 'joined' ELSE c.state NOT IN ('created', 'ringing') END
		ORDER BY p.user_id`, callID)
	if err != nil {
		return KeyCall{}, err
	}
	var out KeyCall
	var leader, user string
	if _, err := pgx.ForEachRow(rows, []any{&leader, &user}, func() error {
		out.Leader = leader
		out.Joined = append(out.Joined, user)
		return nil
	}); err != nil {
		return KeyCall{}, err
	}
	if !slices.Contains(out.Joined, userID) {
		return KeyCall{}, ErrNotFound
	}
	return out, nil
}

// RecordKeyRelay notes that an envelope was passed on. Never its content.
func (s *Store) RecordKeyRelay(ctx context.Context, callID, fromUser, detail string) error {
	_, err := s.pool.Exec(ctx, "INSERT INTO call_events (call_id, kind, actor_id, detail) VALUES ($1, 'key_relayed', $2, $3)",
		strings.ToLower(callID), fromUser, detail)
	return err
}
