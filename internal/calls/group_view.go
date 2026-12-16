package calls

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Participant is one open person of a group call as the snapshot shows them (docs/group-call/05 section 6).
type Participant struct {
	UserID, Name, Status, Media string
	Seat                        *int
	Muted, CameraOff            bool
	JoinedAt                    *time.Time
}

// Snapshot is the whole truth about who is in a group call. A phone applies it only if Version is higher than the one it
// has, so a lost or late message is repaired by the next one.
type Snapshot struct {
	CallID, Kind, State, HostID string
	Version                     int64
	Max                         int
	Participants                []Participant
	E2EE                        bool
	// MediaRoom is for the server only: it is not part of what phones are sent.
	MediaRoom string
}

// Snapshot returns a group call to a person who has a row in it, or ErrNotFound (a stranger, a 1:1 call, no such call).
func (s *Store) Snapshot(ctx context.Context, callID, userID string) (Snapshot, error) {
	callID, userID = strings.ToLower(callID), strings.ToLower(userID)
	if !uuidPattern.MatchString(callID) || !uuidPattern.MatchString(userID) {
		return Snapshot{}, ErrNotFound
	}
	var out Snapshot
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) (err error) {
		var in bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM call_participants WHERE call_id = $1 AND user_id = $2)", callID, userID).Scan(&in); err != nil || !in {
			if err == nil {
				err = ErrNotFound
			}
			return err
		}
		out, err = snapshotOf(ctx, tx, callID)
		return err
	})
	return out, err
}

func snapshotOf(ctx context.Context, tx pgx.Tx, callID string) (Snapshot, error) {
	out := Snapshot{CallID: callID}
	err := tx.QueryRow(ctx, "SELECT kind, state, host_id, participants_version, max_participants, media_room, e2ee FROM calls WHERE id = $1 AND kind = 'group'", callID).
		Scan(&out.Kind, &out.State, &out.HostID, &out.Version, &out.Max, &out.MediaRoom, &out.E2EE)
	if errors.Is(err, pgx.ErrNoRows) {
		return Snapshot{}, ErrNotFound
	}
	if err != nil {
		return Snapshot{}, err
	}
	rows, err := tx.Query(ctx, `
		SELECT p.user_id, u.display_name, p.status, p.media_state, p.seat, p.muted, p.camera_off, p.joined_at
		FROM call_participants p JOIN users u ON u.id = p.user_id
		WHERE p.call_id = $1 AND p.left_at IS NULL
		ORDER BY p.seat NULLS LAST, p.user_id`, callID)
	if err != nil {
		return Snapshot{}, err
	}
	out.Participants, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (p Participant, err error) {
		err = r.Scan(&p.UserID, &p.Name, &p.Status, &p.Media, &p.Seat, &p.Muted, &p.CameraOff, &p.JoinedAt)
		return
	})
	return out, err
}

// OpenGroup returns the group call a person is in right now, ringing or joined, or nil. It is what a phone is told when
// it connects again.
func (s *Store) OpenGroup(ctx context.Context, userID string) (*Snapshot, error) {
	var callID string
	err := s.pool.QueryRow(ctx, `
		SELECT p.call_id FROM call_participants p JOIN calls c ON c.id = p.call_id
		WHERE p.user_id = $1 AND p.left_at IS NULL AND c.kind = 'group'`, strings.ToLower(userID)).Scan(&callID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	snap, err := s.Snapshot(ctx, callID, userID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &snap, nil
}

// KindFor says whether a call is "direct" or "group" to a person who has a row in it. Everyone else gets ErrNotFound,
// the same answer as for a call that does not exist.
func (s *Store) KindFor(ctx context.Context, callID, userID string) (string, error) {
	callID, userID = strings.ToLower(callID), strings.ToLower(userID)
	if !uuidPattern.MatchString(callID) || !uuidPattern.MatchString(userID) {
		return "", ErrNotFound
	}
	var kind string
	err := s.pool.QueryRow(ctx, `
		SELECT c.kind FROM calls c JOIN call_participants p ON p.call_id = c.id AND p.user_id = $2 WHERE c.id = $1`, callID, userID).Scan(&kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return kind, err
}

// IncomingGroup is what a ringing phone shows: who is calling, how many others are in, and until when.
type IncomingGroup struct {
	CallID, HostID, HostName string
	OthersCount              int
	Deadline                 time.Time
}

// Incoming describes a group call to a person who is being rung for it. A closed invitation is ErrNotFound.
func (s *Store) Incoming(ctx context.Context, callID, userID string) (IncomingGroup, error) {
	callID, userID = strings.ToLower(callID), strings.ToLower(userID)
	if !uuidPattern.MatchString(callID) || !uuidPattern.MatchString(userID) {
		return IncomingGroup{}, ErrNotFound
	}
	in := IncomingGroup{CallID: callID}
	err := s.pool.QueryRow(ctx, `
		SELECT c.host_id, u.display_name, me.invite_deadline,
		       (SELECT count(*) FROM call_participants o WHERE o.call_id = c.id AND o.left_at IS NULL AND o.user_id <> me.user_id)
		FROM call_participants me JOIN calls c ON c.id = me.call_id AND c.kind = 'group' JOIN users u ON u.id = c.host_id
		WHERE me.call_id = $1 AND me.user_id = $2 AND me.status = 'invited' AND me.left_at IS NULL`, callID, userID).
		Scan(&in.HostID, &in.HostName, &in.Deadline, &in.OthersCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return IncomingGroup{}, ErrNotFound
	}
	return in, err
}

// EndAudience is everybody whose row was closed by the end of a call: the database closes them all in the transaction that
// ends it, so they share the end time. They are the people to tell that the call is over. A person who was still being
// rung is told "cancelled" (their phone stops ringing); everybody else is told the reason of the call.
func (s *Store) EndAudience(ctx context.Context, callID string) ([]Told, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT p.user_id, CASE WHEN p.status = 'cancelled' THEN 'cancelled' ELSE c.end_reason END
		FROM call_participants p JOIN calls c ON c.id = p.call_id
		WHERE p.call_id = $1 AND c.state = 'ended' AND p.left_at = c.ended_at ORDER BY p.user_id`, strings.ToLower(callID))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (t Told, err error) {
		err = r.Scan(&t.UserID, &t.Reason)
		return
	})
}

// IsConnected says whether two people are connections. Anything that is not an id is not.
func (s *Store) IsConnected(ctx context.Context, a, b string) (bool, error) {
	a, b = strings.ToLower(a), strings.ToLower(b)
	if !uuidPattern.MatchString(a) || !uuidPattern.MatchString(b) {
		return false, nil
	}
	var ok bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM connections
		               WHERE user_low = least($1::uuid, $2::uuid) AND user_high = greatest($1::uuid, $2::uuid) AND removed_at IS NULL)`, a, b).Scan(&ok)
	return ok, err
}

// AppVersion is the version the person's app registered, or "" if it never registered.
func (s *Store) AppVersion(ctx context.Context, userID string) (string, error) {
	var v string
	err := s.pool.QueryRow(ctx, "SELECT app_version FROM devices WHERE user_id = $1", strings.ToLower(userID)).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// GroupSnapshot is the snapshot without a viewer, for the server to send to the people of the call.
func (s *Store) GroupSnapshot(ctx context.Context, callID string) (Snapshot, error) {
	var out Snapshot
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) (err error) {
		out, err = snapshotOf(ctx, tx, strings.ToLower(callID))
		return err
	})
	return out, err
}

// MembersOf lists the people with an open row in a call of either kind, in id order.
func (s *Store) MembersOf(ctx context.Context, callID string) ([]string, error) {
	callID = strings.ToLower(callID)
	if !uuidPattern.MatchString(callID) {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, "SELECT user_id FROM call_participants WHERE call_id = $1 AND left_at IS NULL ORDER BY user_id", callID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
