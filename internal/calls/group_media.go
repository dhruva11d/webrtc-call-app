package calls

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

// GroupMediaByRoom records what the media server saw of one person in a group call: sending, or gone. The call itself
// does not change state: a person's trouble is theirs alone, and the sweeper drops whoever stays lost. A room of no
// running group call, or a name that is not joined in it, is ErrNotFound.
func (s *Store) GroupMediaByRoom(ctx context.Context, room, name string, up bool) (GroupCall, error) {
	var callID, userID string
	err := s.pool.QueryRow(ctx, `
		SELECT c.id, p.user_id FROM calls c JOIN call_participants p ON p.call_id = c.id
		WHERE c.media_room = $1 AND c.kind = 'group' AND c.state <> 'ended'
		  AND replace(p.user_id::text, '-', '') = $2 AND p.status = 'joined' AND p.left_at IS NULL`,
		room, strings.ToLower(name)).Scan(&callID, &userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return GroupCall{}, ErrNotFound
	}
	if err != nil {
		return GroupCall{}, err
	}
	media := MediaLost
	if up {
		media = MediaConnected
	}
	var out GroupCall
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var state string
		if err := tx.QueryRow(ctx, "SELECT state FROM calls WHERE id = $1 FOR UPDATE", callID).Scan(&state); err != nil {
			return err
		}
		changed := false
		if state != StateEnded {
			// lost_at keeps the first moment of a loss: a second report of it must not restart the clock.
			tag, err := tx.Exec(ctx, `
				UPDATE call_participants
				SET media_state = $3, lost_at = CASE WHEN $3 = 'connected' THEN NULL ELSE coalesce(lost_at, now()) END
				WHERE call_id = $1 AND user_id = $2 AND status = 'joined' AND left_at IS NULL
				  AND (media_state <> $3 OR ($3 = 'connected' AND lost_at IS NOT NULL))`, callID, userID, media)
			if err != nil {
				return err
			}
			if changed = tag.RowsAffected() == 1; changed {
				if _, err := tx.Exec(ctx, "UPDATE calls SET participants_version = participants_version + 1 WHERE id = $1", callID); err != nil {
					return err
				}
			}
		}
		out, err = loadGroup(ctx, tx, callID, userID)
		out.Changed = changed
		return err
	})
	if err != nil {
		return GroupCall{}, err
	}
	return out, nil
}

// JoinedByRoom is the running group call of a media room and the people in it.
func (s *Store) JoinedByRoom(ctx context.Context, room string) (callID string, userIDs []string, err error) {
	rows, err := s.pool.Query(ctx, `
		SELECT c.id, p.user_id FROM calls c JOIN call_participants p ON p.call_id = c.id
		WHERE c.media_room = $1 AND c.kind = 'group' AND c.state <> 'ended' AND p.status = 'joined' AND p.left_at IS NULL`, room)
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var user string
		if err := rows.Scan(&callID, &user); err != nil {
			return "", nil, err
		}
		userIDs = append(userIDs, user)
	}
	if err := rows.Err(); err != nil {
		return "", nil, err
	}
	if callID == "" {
		return "", nil, ErrNotFound
	}
	return callID, userIDs, nil
}

// SetGroupPeerState records what a joined person switched off, so that everyone's snapshot shows it. changed is false
// when it was already so, or the person is not in such a call.
func (s *Store) SetGroupPeerState(ctx context.Context, callID, userID string, muted, cameraOff bool) (changed bool, err error) {
	callID, userID = strings.ToLower(callID), strings.ToLower(userID)
	if !uuidPattern.MatchString(callID) || !uuidPattern.MatchString(userID) {
		return false, nil
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var state string
		err := tx.QueryRow(ctx, "SELECT state FROM calls WHERE id = $1 AND kind = 'group' FOR UPDATE", callID).Scan(&state)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && state == StateEnded {
			return nil
		}
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `
			UPDATE call_participants SET muted = $3, camera_off = $4
			WHERE call_id = $1 AND user_id = $2 AND status = 'joined' AND left_at IS NULL AND (muted <> $3 OR camera_off <> $4)`,
			callID, userID, muted, cameraOff)
		if err != nil {
			return err
		}
		if changed = tag.RowsAffected() == 1; !changed {
			return nil
		}
		_, err = tx.Exec(ctx, "UPDATE calls SET participants_version = participants_version + 1 WHERE id = $1", callID)
		return err
	})
	return changed, err
}
