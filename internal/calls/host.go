package calls

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

var (
	ErrNotHost     = errors.New("only the host can do that")
	ErrRemoved     = errors.New("the host removed this person from the call")
	ErrLinkInvalid = errors.New("the link does not work")
)

// NewLinkKey derives the key of join links from the login secret, so that there is no new secret to keep (ADR 18).
func NewLinkKey(secret []byte) []byte { return mac(secret, "call-link-v1")[:] }

// LinkToken is the secret part of a call's join link. A reset raises the version, which makes the old one useless.
func LinkToken(key []byte, callID string, version int) string {
	sum := mac(key, "call-link|"+strings.ToLower(callID)+"|"+strconv.Itoa(version))
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:16])
}

func mac(key []byte, text string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(text))
	return h.Sum(nil)
}

type lockedCall struct {
	kind, state, host string
	before            int64
}

// lockForMember locks a group call for a person who has a row in it. open says they are still in it.
func lockForMember(ctx context.Context, tx pgx.Tx, callID, userID string) (c lockedCall, open bool, err error) {
	err = tx.QueryRow(ctx, "SELECT kind, state, coalesce(host_id::text, ''), participants_version FROM calls WHERE id = $1 FOR UPDATE", callID).
		Scan(&c.kind, &c.state, &c.host, &c.before)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, false, ErrNotFound
	}
	if err != nil {
		return c, false, err
	}
	err = tx.QueryRow(ctx, "SELECT left_at IS NULL AND status = 'joined' FROM call_participants WHERE call_id = $1 AND user_id = $2", callID, userID).Scan(&open)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, false, ErrNotFound
	}
	if err == nil && c.kind != "group" {
		err = ErrWrongKind
	}
	return c, open, err
}

func validIDs(ids ...string) bool {
	for _, id := range ids {
		if !uuidPattern.MatchString(id) {
			return false
		}
	}
	return true
}

// Remove puts a person out of a group call and keeps them out: they cannot come back by link or by a member's invite.
// was is the person's status before ("joined" or "invited"), or "" if they were not in the call any more.
func (s *Store) Remove(ctx context.Context, callID, hostID, userID string) (out GroupCall, was string, err error) {
	callID, hostID, userID = strings.ToLower(callID), strings.ToLower(hostID), strings.ToLower(userID)
	if !validIDs(callID, hostID, userID) {
		return GroupCall{}, "", ErrNotFound
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		was = ""
		c, in, err := lockForMember(ctx, tx, callID, hostID)
		if err != nil {
			return err
		}
		if c.state != StateEnded {
			if c.host != hostID || !in {
				return ErrNotHost
			}
			if userID == hostID {
				return ErrInvalid
			}
			var status string
			var open bool
			err := tx.QueryRow(ctx, "SELECT status, left_at IS NULL FROM call_participants WHERE call_id = $1 AND user_id = $2", callID, userID).Scan(&status, &open)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "INSERT INTO call_blocks (call_id, user_id, blocked_by) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING", callID, userID, hostID); err != nil {
				return err
			}
			if open {
				was = status
				if _, err := tx.Exec(ctx, "UPDATE call_participants SET status = 'removed', left_at = now() WHERE call_id = $1 AND user_id = $2", callID, userID); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, "UPDATE calls SET participants_version = participants_version + 1 WHERE id = $1", callID); err != nil {
					return err
				}
				if err := addEvent(ctx, tx, callID, "removed", userID); err != nil {
					return err
				}
				if err := settleAlone(ctx, tx, callID); err != nil {
					return err
				}
			}
		}
		if out, err = loadGroup(ctx, tx, callID, hostID); err != nil {
			return err
		}
		out.Changed = out.Version != c.before
		return nil
	})
	if err != nil {
		return GroupCall{}, "", err
	}
	return out, was, nil
}

// EndAll ends a group call for everyone. A repeat on an ended call changes nothing.
func (s *Store) EndAll(ctx context.Context, callID, hostID string) (out GroupCall, err error) {
	callID, hostID = strings.ToLower(callID), strings.ToLower(hostID)
	if !validIDs(callID, hostID) {
		return GroupCall{}, ErrNotFound
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		c, in, err := lockForMember(ctx, tx, callID, hostID)
		if err != nil {
			return err
		}
		if c.state != StateEnded {
			if c.host != hostID || !in {
				return ErrNotHost
			}
			if _, err := tx.Exec(ctx, "UPDATE calls SET participants_version = participants_version + 1 WHERE id = $1", callID); err != nil {
				return err
			}
			if err := endGroup(ctx, tx, callID, ReasonHostEnded, hostID); err != nil {
				return err
			}
		}
		if out, err = loadGroup(ctx, tx, callID, hostID); err != nil {
			return err
		}
		out.Changed = out.Version != c.before
		return nil
	})
	if err != nil {
		return GroupCall{}, err
	}
	return out, nil
}

// Link reads or changes a call's join link: "get", "on", "off" or "reset" (which also turns it on).
func (s *Store) Link(ctx context.Context, callID, hostID, action string) (enabled bool, version int, err error) {
	callID, hostID = strings.ToLower(callID), strings.ToLower(hostID)
	if !validIDs(callID, hostID) {
		return false, 0, ErrNotFound
	}
	change, known := map[string]string{
		"get":   "link_enabled = link_enabled",
		"on":    "link_enabled = true",
		"off":   "link_enabled = false",
		"reset": "link_enabled = true, link_version = link_version + 1",
	}[action]
	if !known {
		return false, 0, ErrInvalid
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		c, in, err := lockForMember(ctx, tx, callID, hostID)
		if err != nil {
			return err
		}
		if c.state == StateEnded {
			return ErrLinkInvalid
		}
		if c.host != hostID || !in {
			return ErrNotHost
		}
		return tx.QueryRow(ctx, "UPDATE calls SET "+change+" WHERE id = $1 RETURNING link_enabled, link_version", callID).Scan(&enabled, &version)
	})
	return enabled, version, err
}

// JoinByLink lets a signed-in person who has the link into the call. tokenOK checks their token against the link's
// version. A wrong, old or switched-off link and an ended call give the same answer.
//
// Order: the link, then removed, then room, and only then busy.
func (s *Store) JoinByLink(ctx context.Context, callID, userID string, tokenOK func(version int) bool, opts ...JoinOption) (out GroupCall, err error) {
	callID, userID = strings.ToLower(callID), strings.ToLower(userID)
	if !validIDs(callID, userID) {
		return GroupCall{}, ErrLinkInvalid
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.lockAdmission(ctx, tx); err != nil {
			return err
		}
		var kind, state string
		var enabled, encrypted bool
		var version int
		var before int64
		err := tx.QueryRow(ctx, "SELECT kind, state, link_enabled, link_version, participants_version, e2ee FROM calls WHERE id = $1 FOR UPDATE", callID).
			Scan(&kind, &state, &enabled, &version, &before, &encrypted)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrLinkInvalid
		}
		if err != nil {
			return err
		}
		if kind != "group" || state == StateEnded || !enabled || !tokenOK(version) {
			return ErrLinkInvalid
		}
		var blocked bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM call_blocks WHERE call_id = $1 AND user_id = $2)", callID, userID).Scan(&blocked); err != nil {
			return err
		}
		if blocked {
			return ErrRemoved
		}
		// Asked only now, so a wrong link learns nothing about the call.
		if encrypted && cannotEncrypt(opts) {
			return ErrE2EERequired
		}
		var status string
		var open bool
		err = tx.QueryRow(ctx, "SELECT status, left_at IS NULL FROM call_participants WHERE call_id = $1 AND user_id = $2", callID, userID).Scan(&status, &open)
		known := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if !open {
			var places int
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM call_participants WHERE call_id = $1 AND left_at IS NULL", callID).Scan(&places); err != nil {
				return err
			}
			if places >= GroupMax {
				return ErrCallFull
			}
			added, err := addInvitee(ctx, tx, s.AwaitMedia, s.Timers.Ring.Microseconds(), callID, kind, userID, userID, known)
			if err != nil {
				return err
			}
			if !added {
				return ErrCallerBusy
			}
			if err := s.checkAdmission(ctx, tx); err != nil {
				return err
			}
			status = "invited"
		}
		if status == "invited" {
			if err := s.seatPerson(ctx, tx, callID, userID); err != nil {
				return err
			}
		}
		if out, err = loadGroup(ctx, tx, callID, userID); err != nil {
			return err
		}
		out.Changed = out.Version != before
		return nil
	})
	if isCallFull(err) {
		err = ErrCallFull
	}
	if err != nil {
		return GroupCall{}, err
	}
	return out, nil
}

// HostName is the name a push about this call carries.
func (s *Store) HostName(ctx context.Context, callID string) (string, error) {
	var name string
	err := s.pool.QueryRow(ctx, "SELECT u.display_name FROM calls c JOIN users u ON u.id = c.host_id WHERE c.id = $1", strings.ToLower(callID)).Scan(&name)
	return name, err
}
