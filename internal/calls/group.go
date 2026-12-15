package calls

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	// One invitee is a direct call (to_user_id); nine and the host fill the ten places.
	MinInvitees = 2
	MaxInvitees = 9
	GroupMax    = 10

	ReasonHostEnded = "host_ended"

	// Not "busy": that kind is how a whole call ends, with the host as actor (P79).
	EventInviteeBusy = "invitee_busy"
)

// ErrCallFull is a call with no free place: every open row, ringing ones included, holds one.
var ErrCallFull = errors.New("the call is full")

// InviteOutcome says what an invite did to the invitee.
type InviteOutcome string

const (
	Invited    InviteOutcome = "invited"
	InviteBusy InviteOutcome = "busy"
	// AlreadyIn is a person who is ringing or joined in this call already: nothing changes, so a repeat is harmless.
	AlreadyIn InviteOutcome = "already_in"
)

// GroupCall is what a group request answers with.
type GroupCall struct {
	ID, Kind, HostID, State, EndReason string
	MediaRoom                          string
	Version                            int64
	// Busy are invitees who were not rung because they are in another call. Both lists are sorted, so a repeat is identical.
	Invited, Busy []string
	Changed       bool
	// MyStatus and MySeat are the asking person's row after the request (MySeat is -1 without a seat).
	MyStatus string
	MySeat   int
}

// StartGroup starts a group call: the host is in at once (seat 0), free invitees are rung, busy ones are listed in Busy
// and the call goes on without them. If nobody could be rung it ends as busy. The same requestID returns the same call.
//
// Connections are checked before anything about busy (T-SEC-05): a stranger, a made-up id and a busy stranger all get
// ErrNotConnected, so a request cannot be used to learn about a person.
func (s *Store) StartGroup(ctx context.Context, requestID, hostID string, inviteeIDs []string) (GroupCall, error) {
	hostID = strings.ToLower(hostID)
	invitees := make([]string, len(inviteeIDs))
	for i, id := range inviteeIDs {
		invitees[i] = strings.ToLower(id)
	}
	slices.Sort(invitees)
	switch {
	case len(requestID) > 64, len(invitees) < MinInvitees, len(invitees) > MaxInvitees:
		return GroupCall{}, ErrInvalid
	case slices.Contains(invitees, hostID):
		return GroupCall{}, ErrSelfCall
	case len(slices.Compact(slices.Clone(invitees))) != len(invitees):
		return GroupCall{}, ErrInvalid
	}
	for _, id := range invitees {
		if !uuidPattern.MatchString(id) {
			return GroupCall{}, ErrNotConnected
		}
	}

	var out GroupCall
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if requestID != "" {
			if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", hostID+":"+requestID); err != nil {
				return err
			}
			var id string
			err := tx.QueryRow(ctx, "SELECT call_id FROM start_requests WHERE user_id = $1 AND request_id = $2", hostID, requestID).Scan(&id)
			if err == nil {
				out, err = loadGroup(ctx, tx, id, hostID)
				if err == nil && out.Kind != "group" {
					err = ErrInvalid // the request id was used for a direct call
				}
				return err
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}

		// The share lock holds off a removal until the call is saved.
		for _, id := range invitees {
			var connected bool
			if err := tx.QueryRow(ctx, `
				SELECT EXISTS (SELECT 1 FROM connections
				               WHERE user_low = least($1::uuid, $2::uuid) AND user_high = greatest($1::uuid, $2::uuid)
				                 AND removed_at IS NULL FOR SHARE)`, hostID, id).Scan(&connected); err != nil {
				return err
			}
			if !connected {
				return ErrNotConnected
			}
		}

		var callID string
		if err := tx.QueryRow(ctx, `
			INSERT INTO calls (initiator_id, host_id, kind, max_participants, state, state_deadline, participants_version)
			VALUES ($1, $1, 'group', $2, 'ringing', now() + $3 * interval '1 microsecond', 1)
			RETURNING id`, hostID, GroupMax, s.Timers.Ring.Microseconds()).Scan(&callID); err != nil {
			return err
		}

		// User-id order, host included, as the 1:1 Start does: another order deadlocks with a crossing call (P80).
		everyone := slices.Sorted(slices.Values(append(slices.Clone(invitees), hostID)))
		var busy []string
		rung := 0
		for _, id := range everyone {
			if id == hostID {
				_, err := tx.Exec(ctx, `
					INSERT INTO call_participants (call_id, user_id, role, status, seat, joined_at)
					VALUES ($1, $2, 'host', 'joined', 0, now())`, callID, id)
				if isOpenCallConflict(err) {
					return ErrCallerBusy
				}
				if err != nil {
					return err
				}
				continue
			}
			// A conflict on the busy-rule index means the person is in another call, possibly one still being made.
			tag, err := tx.Exec(ctx, `
				INSERT INTO call_participants (call_id, user_id, role, status, invited_by, invite_deadline)
				VALUES ($1, $2, 'member', 'invited', $3, now() + $4 * interval '1 microsecond')
				ON CONFLICT DO NOTHING`, callID, id, hostID, s.Timers.Ring.Microseconds())
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				busy = append(busy, id)
			} else {
				rung++
			}
		}

		if err := addEvent(ctx, tx, callID, "group_started", hostID); err != nil {
			return err
		}
		for _, id := range busy {
			if err := addEvent(ctx, tx, callID, EventInviteeBusy, id); err != nil {
				return err
			}
		}
		if rung == 0 {
			if err := endCall(ctx, tx, callID, ReasonBusy, hostID); err != nil {
				return err
			}
		}
		if requestID != "" {
			if _, err := tx.Exec(ctx, "INSERT INTO start_requests (user_id, request_id, call_id) VALUES ($1, $2, $3)", hostID, requestID, callID); err != nil {
				return err
			}
		}
		var err error
		out, err = loadGroup(ctx, tx, callID, hostID)
		out.Changed = true
		return err
	})
	if err != nil {
		return GroupCall{}, err
	}
	return out, nil
}

func loadGroup(ctx context.Context, tx pgx.Tx, callID, userID string) (GroupCall, error) {
	g := GroupCall{ID: callID, MySeat: -1}
	err := tx.QueryRow(ctx, `
		SELECT kind, state, coalesce(end_reason, ''), host_id, media_room, participants_version
		FROM calls WHERE id = $1`, callID).Scan(&g.Kind, &g.State, &g.EndReason, &g.HostID, &g.MediaRoom, &g.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return GroupCall{}, ErrNotFound
	}
	if err != nil {
		return GroupCall{}, err
	}
	if g.Invited, err = userIDs(ctx, tx, `
		SELECT user_id FROM call_participants WHERE call_id = $1 AND status = 'invited' AND left_at IS NULL ORDER BY user_id`, callID); err != nil {
		return GroupCall{}, err
	}
	err = tx.QueryRow(ctx, `
		SELECT status, CASE WHEN left_at IS NULL THEN coalesce(seat, -1) ELSE -1 END
		FROM call_participants WHERE call_id = $1 AND user_id = $2`, callID, userID).Scan(&g.MyStatus, &g.MySeat)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return GroupCall{}, err
	}
	g.Busy, err = userIDs(ctx, tx, `SELECT actor_id FROM call_events WHERE call_id = $1 AND kind = $2 ORDER BY actor_id`, callID, EventInviteeBusy)
	return g, err
}

func userIDs(ctx context.Context, tx pgx.Tx, sql string, args ...any) ([]string, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// groupMember is what a request is told about the asking person's row.
type groupMember struct {
	status string
	open   bool
	late   bool
}

// groupTransition is the group twin of transition: it locks the call, finds the person's row, lets apply change it and
// returns the call as it then is. A call that is not a group call, and a person who is not in it, are both ErrNotFound.
func (s *Store) groupTransition(ctx context.Context, callID, userID string, apply func(tx pgx.Tx, callID, state string, me groupMember) error) (GroupCall, error) {
	callID, userID = strings.ToLower(callID), strings.ToLower(userID)
	if !uuidPattern.MatchString(callID) || !uuidPattern.MatchString(userID) {
		return GroupCall{}, ErrNotFound
	}
	var out GroupCall
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var state string
		var before int64
		err := tx.QueryRow(ctx, "SELECT state, participants_version FROM calls WHERE id = $1 AND kind = 'group' FOR UPDATE", callID).Scan(&state, &before)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var me groupMember
		err = tx.QueryRow(ctx, `
			SELECT status, left_at IS NULL, coalesce(invite_deadline <= now(), false)
			FROM call_participants WHERE call_id = $1 AND user_id = $2`, callID, userID).Scan(&me.status, &me.open, &me.late)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := apply(tx, callID, state, me); err != nil {
			return err
		}
		if out, err = loadGroup(ctx, tx, callID, userID); err != nil {
			return err
		}
		out.Changed = out.Version != before
		return nil
	})
	if err != nil {
		return GroupCall{}, err
	}
	return out, nil
}

// AcceptGroup answers an invite: the lowest free seat, joined now, and the second person in makes the call active.
// After the person's own deadline the answer is "missed" instead, whether or not a sweeper has run. Anything else
// (already joined, declined, a call that ended, the host) changes nothing.
func (s *Store) AcceptGroup(ctx context.Context, callID, userID string) (GroupCall, error) {
	return s.groupTransition(ctx, callID, userID, func(tx pgx.Tx, callID, state string, me groupMember) error {
		callID, userID := strings.ToLower(callID), strings.ToLower(userID)
		if state == StateEnded || me.status != "invited" || !me.open {
			return nil
		}
		if me.late {
			return closeInvite(ctx, tx, callID, userID, "missed")
		}
		var seatNo int
		err := tx.QueryRow(ctx, `
			SELECT n FROM generate_series(0, (SELECT max_participants FROM calls WHERE id = $1) - 1) n
			WHERE NOT EXISTS (SELECT 1 FROM call_participants WHERE call_id = $1 AND seat = n AND left_at IS NULL)
			ORDER BY n LIMIT 1`, callID).Scan(&seatNo)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE call_participants SET status = 'joined', seat = $3, joined_at = now(), invite_deadline = NULL
			WHERE call_id = $1 AND user_id = $2`, callID, userID, seatNo); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE calls SET participants_version = participants_version + 1, answered_at = coalesce(answered_at, now()),
			                 state = 'active', state_deadline = NULL
			WHERE id = $1`, callID); err != nil {
			return err
		}
		return addEvent(ctx, tx, callID, "accepted", userID)
	})
}

// DeclineGroup answers an invite with no. It frees the person; the call goes on for the others.
func (s *Store) DeclineGroup(ctx context.Context, callID, userID string) (GroupCall, error) {
	return s.groupTransition(ctx, callID, userID, func(tx pgx.Tx, callID, state string, me groupMember) error {
		callID, userID := strings.ToLower(callID), strings.ToLower(userID)
		if state == StateEnded || me.status != "invited" || !me.open {
			return nil
		}
		if me.late {
			return closeInvite(ctx, tx, callID, userID, "missed")
		}
		return closeInvite(ctx, tx, callID, userID, "declined")
	})
}

// closeInvite ends one person's invitation. The event kind is the new status.
func closeInvite(ctx context.Context, tx pgx.Tx, callID, userID, status string) error {
	if _, err := tx.Exec(ctx, "UPDATE call_participants SET status = $3, left_at = now() WHERE call_id = $1 AND user_id = $2", callID, userID, status); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "UPDATE calls SET participants_version = participants_version + 1 WHERE id = $1", callID); err != nil {
		return err
	}
	return addEvent(ctx, tx, callID, status, userID)
}

// isCallFull recognises the database's own refusal (trigger participant_capacity), the second line of defence.
func isCallFull(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "P0001" && pe.Message == "call_full"
}

// Invite rings one more person into a running call. Anyone joined may invite one of their own connections. On a
// running 1:1 call it makes the call a group call, in the same transaction and only if the person is really rung, so a
// busy answer leaves a 1:1 call exactly as it was.
//
// Order: the inviter is in the call, the invitee is the inviter's connection (T-SEC-05: before full and busy), the call
// is running, the invitee is not in it already, there is room, and only then busy.
func (s *Store) Invite(ctx context.Context, callID, inviterID, inviteeID string) (GroupCall, InviteOutcome, error) {
	callID, inviterID, inviteeID = strings.ToLower(callID), strings.ToLower(inviterID), strings.ToLower(inviteeID)
	if !uuidPattern.MatchString(callID) || !uuidPattern.MatchString(inviterID) {
		return GroupCall{}, "", ErrNotFound
	}
	var out GroupCall
	var outcome InviteOutcome
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var kind, state string
		var before int64
		err := tx.QueryRow(ctx, "SELECT kind, state, participants_version FROM calls WHERE id = $1 FOR UPDATE", callID).Scan(&kind, &state, &before)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var status string
		var open bool
		err = tx.QueryRow(ctx, "SELECT status, left_at IS NULL FROM call_participants WHERE call_id = $1 AND user_id = $2", callID, inviterID).Scan(&status, &open)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !(open && (kind == "direct" || status == "joined"))) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if inviteeID == inviterID {
			return ErrSelfCall
		}
		if !uuidPattern.MatchString(inviteeID) {
			return ErrNotConnected
		}
		var connected bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM connections
			               WHERE user_low = least($1::uuid, $2::uuid) AND user_high = greatest($1::uuid, $2::uuid)
			                 AND removed_at IS NULL FOR SHARE)`, inviterID, inviteeID).Scan(&connected); err != nil {
			return err
		}
		if !connected {
			return ErrNotConnected
		}
		if kind == "direct" && state != StateActive {
			return ErrInvalid
		}

		var theirs string
		var theirOpen bool
		err = tx.QueryRow(ctx, "SELECT status, left_at IS NULL FROM call_participants WHERE call_id = $1 AND user_id = $2", callID, inviteeID).Scan(&theirs, &theirOpen)
		known := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if known && theirOpen {
			outcome = AlreadyIn
			out, err = loadGroup(ctx, tx, callID, inviterID)
			return err
		}
		var places int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM call_participants WHERE call_id = $1 AND left_at IS NULL", callID).Scan(&places); err != nil {
			return err
		}
		if places >= GroupMax {
			return ErrCallFull
		}

		// The savepoint lets a busy answer undo the upgrade without ending the transaction.
		sp, err := tx.Begin(ctx)
		if err != nil {
			return err
		}
		rung, err := addInvitee(ctx, sp, s.Timers.Ring.Microseconds(), callID, kind, inviterID, inviteeID, known)
		if err != nil || !rung {
			sp.Rollback(ctx)
			if err != nil {
				return err
			}
			outcome = InviteBusy
			if err := addEvent(ctx, tx, callID, EventInviteeBusy, inviteeID); err != nil {
				return err
			}
		} else {
			if err := sp.Commit(ctx); err != nil {
				return err
			}
			outcome = Invited
		}
		out, err = loadGroup(ctx, tx, callID, inviterID)
		out.Changed = out.Version != before
		return err
	})
	if isCallFull(err) {
		err = ErrCallFull
	}
	if err != nil {
		return GroupCall{}, "", err
	}
	return out, outcome, nil
}

// addInvitee does the writes of an invite and reports whether the person was rung (false: they are busy elsewhere).
func addInvitee(ctx context.Context, tx pgx.Tx, ringMicros int64, callID, kind, inviterID, inviteeID string, hadRow bool) (bool, error) {
	if kind == "direct" {
		if _, err := tx.Exec(ctx, "UPDATE calls SET kind = 'group', max_participants = $2 WHERE id = $1", callID, GroupMax); err != nil {
			return false, err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE call_participants SET status = 'joined', seat = CASE role WHEN 'caller' THEN 0 ELSE 1 END, joined_at = coalesce(joined_at, now())
			WHERE call_id = $1`, callID); err != nil {
			return false, err
		}
	}
	if hadRow {
		// Reopen the old row: the key allows one row per person per call. The reopen trigger checks the limit.
		_, err := tx.Exec(ctx, `
			UPDATE call_participants SET role = 'member', status = 'invited', left_at = NULL, seat = NULL, joined_at = NULL, lost_at = NULL,
			       media_state = 'idle', muted = false, camera_off = false, invited_by = $3, invite_deadline = now() + $4 * interval '1 microsecond'
			WHERE call_id = $1 AND user_id = $2`, callID, inviteeID, inviterID, ringMicros)
		if isOpenCallConflict(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	} else {
		// The conflict target names the busy-rule index, so a clash on the primary key stays an error.
		tag, err := tx.Exec(ctx, `
			INSERT INTO call_participants (call_id, user_id, role, status, invited_by, invite_deadline)
			VALUES ($1, $2, 'member', 'invited', $3, now() + $4 * interval '1 microsecond')
			ON CONFLICT (user_id) WHERE left_at IS NULL DO NOTHING`, callID, inviteeID, inviterID, ringMicros)
		if err != nil {
			return false, err
		}
		if tag.RowsAffected() == 0 {
			return false, nil
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE calls SET participants_version = participants_version + 1,
		                 state_deadline = CASE WHEN state = 'ringing' THEN now() + $2 * interval '1 microsecond' ELSE state_deadline END
		WHERE id = $1`, callID, ringMicros); err != nil {
		return false, err
	}
	if kind == "direct" {
		if err := addEvent(ctx, tx, callID, "group_upgraded", inviterID); err != nil {
			return false, err
		}
	}
	return true, addEvent(ctx, tx, callID, "invited", inviterID)
}
