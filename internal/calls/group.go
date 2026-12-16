package calls

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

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

// ErrWrongKind is a request for the other kind of call (protocol: wrong_kind), such as leaving a 1:1 call.
var ErrWrongKind = errors.New("wrong kind of call for this request")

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
func (s *Store) StartGroup(ctx context.Context, requestID, hostID string, inviteeIDs []string, opts ...StartOption) (GroupCall, error) {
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
		if err := s.lockAdmission(ctx, tx); err != nil {
			return err
		}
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
			INSERT INTO calls (initiator_id, host_id, kind, max_participants, state, state_deadline, participants_version, e2ee)
			VALUES ($1, $1, 'group', $2, 'ringing', now() + $3 * interval '1 microsecond', 1, $4)
			RETURNING id`, hostID, GroupMax, s.Timers.Ring.Microseconds(), options(opts).e2ee).Scan(&callID); err != nil {
			return err
		}

		// User-id order, host included, as the 1:1 Start does: another order deadlocks with a crossing call (P80).
		everyone := slices.Sorted(slices.Values(append(slices.Clone(invitees), hostID)))
		var busy []string
		rung := 0
		for _, id := range everyone {
			if id == hostID {
				_, err := tx.Exec(ctx, `
					INSERT INTO call_participants (call_id, user_id, role, status, seat, joined_at, media_state, lost_at)
					VALUES ($1, $2, 'host', 'joined', 0, now(), CASE WHEN $3 THEN 'connecting' ELSE 'idle' END, CASE WHEN $3 THEN now() END)`, callID, id, s.AwaitMedia)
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
		if rung > 0 {
			if err := s.checkAdmission(ctx, tx); err != nil {
				return err
			}
			if err := settleAlone(ctx, tx, callID); err != nil {
				return err
			}
		}
		if rung == 0 {
			if err := endGroup(ctx, tx, callID, ReasonBusy, hostID); err != nil {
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
	if userID != "" {
		err = tx.QueryRow(ctx, `
			SELECT status, CASE WHEN left_at IS NULL THEN coalesce(seat, -1) ELSE -1 END
			FROM call_participants WHERE call_id = $1 AND user_id = $2`, callID, userID).Scan(&g.MyStatus, &g.MySeat)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return GroupCall{}, err
		}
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
		return s.seatPerson(ctx, tx, callID, userID)
	})
}

// seatPerson puts an invited person in the call: the lowest free seat, joined now, and the call is active.
func (s *Store) seatPerson(ctx context.Context, tx pgx.Tx, callID, userID string) error {
	seatNo, err := lowestFreeSeat(ctx, tx, callID)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE call_participants SET status = 'joined', seat = $3, joined_at = now(), invite_deadline = NULL,
		       media_state = CASE WHEN $4 THEN 'connecting' ELSE media_state END, lost_at = CASE WHEN $4 THEN now() END
		WHERE call_id = $1 AND user_id = $2`, callID, userID, seatNo, s.AwaitMedia); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE calls SET participants_version = participants_version + 1, answered_at = coalesce(answered_at, now()),
		                 state = 'active', state_deadline = NULL
		WHERE id = $1`, callID); err != nil {
		return err
	}
	if err := settleAlone(ctx, tx, callID); err != nil {
		return err
	}
	return addEvent(ctx, tx, callID, "accepted", userID)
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
		// Same order everywhere: the admission lock first, then the call.
		if err := s.lockAdmission(ctx, tx); err != nil {
			return err
		}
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
		if err := liftBlock(ctx, tx, callID, inviterID, inviteeID); err != nil {
			return err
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
		rung, err := addInvitee(ctx, sp, s.AwaitMedia, s.Timers.Ring.Microseconds(), callID, kind, inviterID, inviteeID, known)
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
			if err := s.checkAdmission(ctx, tx); err != nil {
				return err
			}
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

// liftBlock: a person the host removed can only be brought back by the host adding them.
func liftBlock(ctx context.Context, tx pgx.Tx, callID, inviterID, inviteeID string) error {
	var blocked, host bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM call_blocks WHERE call_id = $1 AND user_id = $2), coalesce(host_id = $3, false)
		FROM calls WHERE id = $1`, callID, inviteeID, inviterID).Scan(&blocked, &host); err != nil || !blocked {
		return err
	}
	if !host {
		return ErrRemoved
	}
	_, err := tx.Exec(ctx, "DELETE FROM call_blocks WHERE call_id = $1 AND user_id = $2", callID, inviteeID)
	return err
}

// addInvitee does the writes of an invite and reports whether the person was rung (false: they are busy elsewhere).
func addInvitee(ctx context.Context, tx pgx.Tx, awaitMedia bool, ringMicros int64, callID, kind, inviterID, inviteeID string, hadRow bool) (bool, error) {
	if kind == "direct" {
		if _, err := tx.Exec(ctx, "UPDATE calls SET kind = 'group', max_participants = $2 WHERE id = $1", callID, GroupMax); err != nil {
			return false, err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE call_participants SET status = 'joined', seat = CASE role WHEN 'caller' THEN 0 ELSE 1 END, joined_at = coalesce(joined_at, now()),
			       lost_at = CASE WHEN $2 AND media_state <> 'connected' THEN now() END
			WHERE call_id = $1`, callID, awaitMedia); err != nil {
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

// Leave takes a joined person out of a group call. Host handover and the end of an empty call happen in the same
// transaction.
func (s *Store) Leave(ctx context.Context, callID, userID string) (GroupCall, error) {
	return s.closeJoined(ctx, callID, userID, "left", false)
}

// DropIfLost drops a joined person whose media has been lost for longer than the reconnect time. The sweeper calls it,
// and it looks again under the call lock: a person who came back in the meantime is not dropped.
func (s *Store) DropIfLost(ctx context.Context, callID, userID string) (GroupCall, error) {
	return s.closeJoined(ctx, callID, userID, "dropped", true)
}

func (s *Store) closeJoined(ctx context.Context, callID, userID, status string, onlyIfLost bool) (GroupCall, error) {
	callID, userID = strings.ToLower(callID), strings.ToLower(userID)
	if !uuidPattern.MatchString(callID) || !uuidPattern.MatchString(userID) {
		return GroupCall{}, ErrNotFound
	}
	var out GroupCall
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var kind, state, host string
		var before int64
		err := tx.QueryRow(ctx, "SELECT kind, state, host_id, participants_version FROM calls WHERE id = $1 FOR UPDATE", callID).Scan(&kind, &state, &host, &before)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var me string
		var open, lost bool
		err = tx.QueryRow(ctx, `
			SELECT status, left_at IS NULL, coalesce(lost_at <= now() - $3 * interval '1 microsecond', false)
			FROM call_participants WHERE call_id = $1 AND user_id = $2`, callID, userID, s.Timers.Reconnect.Microseconds()).Scan(&me, &open, &lost)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if kind == "direct" {
			return ErrWrongKind
		}
		if state != StateEnded && me == "joined" && open && (lost || !onlyIfLost) {
			if err := leaveGroup(ctx, tx, callID, userID, host, state, status); err != nil {
				return err
			}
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

// leaveGroup closes one joined person's row and settles the call: a new host if they were host, or the end of the call
// if nobody is joined any more. The version rises once, before the call can end (an ended call cannot change).
func leaveGroup(ctx context.Context, tx pgx.Tx, callID, userID, host, state, status string) error {
	if _, err := tx.Exec(ctx, "UPDATE call_participants SET status = $3, left_at = now() WHERE call_id = $1 AND user_id = $2", callID, userID, status); err != nil {
		return err
	}
	if err := addEvent(ctx, tx, callID, status, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "UPDATE calls SET participants_version = participants_version + 1 WHERE id = $1", callID); err != nil {
		return err
	}
	var next string
	err := tx.QueryRow(ctx, `
		SELECT user_id FROM call_participants
		WHERE call_id = $1 AND status = 'joined' AND left_at IS NULL
		ORDER BY joined_at, seat LIMIT 1`, callID).Scan(&next)
	if errors.Is(err, pgx.ErrNoRows) {
		reason := ReasonCompleted
		switch {
		case state == StateRinging:
			reason = ReasonCancelled
		case status == "dropped":
			reason = ReasonDropped
		}
		return endGroup(ctx, tx, callID, reason, "")
	}
	if err != nil {
		return err
	}
	if host == userID {
		if _, err := tx.Exec(ctx, "UPDATE calls SET host_id = $2 WHERE id = $1", callID, next); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE call_participants SET role = 'host' WHERE call_id = $1 AND user_id = $2", callID, next); err != nil {
			return err
		}
		if err := addEvent(ctx, tx, callID, "host_changed", next); err != nil {
			return err
		}
	}
	return settleAlone(ctx, tx, callID)
}

// endGroup ends a group call. The database closes every open row when the call ends, but only this helper gives them an
// honest status first: a ring still out is cancelled, a person inside has left. Every way a group call ends uses it.
func endGroup(ctx context.Context, tx pgx.Tx, callID, reason, actor string) error {
	// validate:allow M27 every caller raises participants_version first: an ended call row cannot be changed afterwards
	if _, err := tx.Exec(ctx, `
		UPDATE call_participants SET status = CASE status WHEN 'invited' THEN 'cancelled' ELSE 'left' END
		WHERE call_id = $1 AND left_at IS NULL AND status IN ('invited', 'joined')`, callID); err != nil {
		return err
	}
	return endCall(ctx, tx, callID, reason, actor)
}

// lowestFreeSeat is the one place a seat number is chosen (I3, I10). The caller holds the call's lock, so two people
// cannot be given the same number; the unique index seat_in_call is the second line of defence.
func lowestFreeSeat(ctx context.Context, tx pgx.Tx, callID string) (int, error) {
	var seat int
	err := tx.QueryRow(ctx, `
		SELECT n FROM generate_series(0, (SELECT max_participants FROM calls WHERE id = $1) - 1) n
		WHERE NOT EXISTS (SELECT 1 FROM call_participants WHERE call_id = $1 AND seat = n AND left_at IS NULL)
		ORDER BY n LIMIT 1`, callID).Scan(&seat)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrCallFull
	}
	return seat, err
}

// admissionLockKey serialises every transaction that adds people, so the count below is exact.
const admissionLockKey = 7351

func (s *Store) lockAdmission(ctx context.Context, tx pgx.Tx) error {
	if s.MaxPeople <= 0 {
		return nil
	}
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", admissionLockKey)
	return err
}

// checkAdmission runs after the rows are added, under the admission lock: people_now + people_added is simply the number
// of open rows, so it is exact, and returning the error rolls the whole request back (ADR 21).
func (s *Store) checkAdmission(ctx context.Context, tx pgx.Tx) error {
	if s.MaxPeople <= 0 {
		return nil
	}
	var n int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM call_participants WHERE left_at IS NULL").Scan(&n); err != nil {
		return err
	}
	if n > s.MaxPeople {
		return ErrServerBusy
	}
	return nil
}

const (
	// AloneFirst is how long the host may be alone before anyone has joined, AloneAfter how long anyone may be alone
	// once somebody has (docs/group-call/07 section 8). CallMax is the longest a call may run.
	AloneFirst = 30 * time.Second
	AloneAfter = 60 * time.Second
	CallMax    = 8 * time.Hour
)

// settleAlone starts the alone timer when exactly one person is joined and stops it otherwise. Every transaction that
// changes who is joined calls it before it can end the call.
func settleAlone(ctx context.Context, tx pgx.Tx, callID string) error {
	_, err := tx.Exec(ctx, `
		UPDATE calls SET alone_since = CASE WHEN (SELECT count(*) FROM call_participants
		                                           WHERE call_id = $1 AND status = 'joined' AND left_at IS NULL) = 1
		                                    THEN coalesce(alone_since, now()) END
		WHERE id = $1`, callID)
	return err
}

// lockRunningGroup locks a group call that has not ended. ok is false for anything else.
func lockRunningGroup(ctx context.Context, tx pgx.Tx, callID string) (state string, ok bool, err error) {
	if !uuidPattern.MatchString(callID) {
		return "", false, nil
	}
	err = tx.QueryRow(ctx, "SELECT state FROM calls WHERE id = $1 AND kind = 'group' AND state <> 'ended' FOR UPDATE", callID).Scan(&state)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return state, err == nil, err
}

// MissInvite closes one invitation whose own deadline has passed and says whether it did. It looks again under the call lock.
func (s *Store) MissInvite(ctx context.Context, callID, userID string) (bool, error) {
	if !uuidPattern.MatchString(userID) {
		return false, nil
	}
	done := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, ok, err := lockRunningGroup(ctx, tx, callID); err != nil || !ok {
			return err
		}
		var due bool
		err := tx.QueryRow(ctx, `
			SELECT true FROM call_participants
			WHERE call_id = $1 AND user_id = $2 AND status = 'invited' AND left_at IS NULL AND invite_deadline <= now()`, callID, userID).Scan(&due)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		done = true
		return closeInvite(ctx, tx, callID, userID, "missed")
	})
	return done && err == nil, err
}

// EndIfAlone ends a call whose alone timer has run out and that has no invitation still out.
func (s *Store) EndIfAlone(ctx context.Context, callID string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		state, ok, err := lockRunningGroup(ctx, tx, callID)
		if err != nil || !ok {
			return err
		}
		limit, reason := AloneAfter, ReasonCompleted
		if state == StateRinging {
			limit, reason = AloneFirst, ReasonMissed
		}
		var due bool
		err = tx.QueryRow(ctx, `
			SELECT alone_since <= now() - $2 * interval '1 microsecond'
			       AND NOT EXISTS (SELECT 1 FROM call_participants WHERE call_id = $1 AND status = 'invited' AND left_at IS NULL)
			FROM calls WHERE id = $1 AND alone_since IS NOT NULL`, callID, limit.Microseconds()).Scan(&due)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !due) {
			return nil
		}
		if err != nil {
			return err
		}
		return endRunning(ctx, tx, callID, reason)
	})
}

// EndIfTooOld ends a call that has run longer than CallMax.
func (s *Store) EndIfTooOld(ctx context.Context, callID string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, ok, err := lockRunningGroup(ctx, tx, callID); err != nil || !ok {
			return err
		}
		var due bool
		if err := tx.QueryRow(ctx, "SELECT created_at <= now() - $2 * interval '1 microsecond' FROM calls WHERE id = $1", callID, CallMax.Microseconds()).Scan(&due); err != nil || !due {
			return err
		}
		return endRunning(ctx, tx, callID, ReasonCompleted)
	})
}

// endRunning ends a locked group call as one change: the version rises first, because an ended call cannot change.
func endRunning(ctx context.Context, tx pgx.Tx, callID, reason string) error {
	if _, err := tx.Exec(ctx, "UPDATE calls SET participants_version = participants_version + 1 WHERE id = $1", callID); err != nil {
		return err
	}
	return endGroup(ctx, tx, callID, reason, "")
}

// GroupChange is a call a sweep changed, as it is afterwards, and the people to tell personally that they are out of it:
// a ring that ran out, a person dropped for lost media, and everybody when the call ended. The people still inside get
// the snapshot instead.
type GroupChange struct {
	GroupCall
	Told []Told
}

// Told is a person to tell personally, and why they are out: "missed", "dropped", or the end reason of the whole call.
type Told struct{ UserID, Reason string }

// ExpireGroups applies every time rule to group calls and returns the calls it changed, so the people in them can be
// told. Each change is its own transaction that re-checks its rule under the call lock, so several sweepers can run at
// once and a late request that already settled something is not undone.
func (s *Store) ExpireGroups(ctx context.Context) ([]GroupChange, error) {
	was, err := s.runningVersions(ctx)
	if err != nil {
		return nil, err
	}
	touched := map[string]bool{}
	gone := map[string][]Told{}
	run := func(sql string, reason string, each func(call, user string) (bool, error), args ...any) error {
		rows, err := s.pool.Query(ctx, sql, args...)
		if err != nil {
			return err
		}
		type pair struct{ call, user string }
		var due []pair
		for rows.Next() {
			var p pair
			if err := rows.Scan(&p.call, &p.user); err != nil {
				rows.Close()
				return err
			}
			due = append(due, p)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, p := range due {
			out, err := each(p.call, p.user)
			if err != nil {
				return err
			}
			touched[p.call] = true
			if out && p.user != "" {
				gone[p.call] = append(gone[p.call], Told{p.user, reason})
			}
		}
		return nil
	}
	steps := []struct {
		sql, reason string
		each        func(call, user string) (bool, error)
		args        []any
	}{
		{`SELECT p.call_id, p.user_id FROM call_participants p JOIN calls c ON c.id = p.call_id
		  WHERE c.kind = 'group' AND c.state <> 'ended' AND p.status = 'invited' AND p.left_at IS NULL AND p.invite_deadline <= now()`, "missed",
			func(call, user string) (bool, error) { return s.MissInvite(ctx, call, user) }, nil},
		{`SELECT p.call_id, p.user_id FROM call_participants p JOIN calls c ON c.id = p.call_id
		  WHERE c.kind = 'group' AND c.state <> 'ended' AND p.status = 'joined' AND p.left_at IS NULL AND p.lost_at <= now() - $1 * interval '1 microsecond'`, "dropped",
			func(call, user string) (bool, error) {
				g, err := s.DropIfLost(ctx, call, user)
				return g.Changed, err
			}, []any{s.Timers.Reconnect.Microseconds()}},
		{`SELECT id, '' FROM calls WHERE kind = 'group' AND state <> 'ended' AND alone_since IS NOT NULL
		    AND alone_since <= now() - $1 * interval '1 microsecond'`, "",
			func(call, _ string) (bool, error) { return false, s.EndIfAlone(ctx, call) }, []any{AloneFirst.Microseconds()}},
		{`SELECT id, '' FROM calls WHERE kind = 'group' AND state <> 'ended' AND created_at <= now() - $1 * interval '1 microsecond'`, "",
			func(call, _ string) (bool, error) { return false, s.EndIfTooOld(ctx, call) }, []any{CallMax.Microseconds()}},
	}
	for _, st := range steps {
		if err := run(st.sql, st.reason, st.each, st.args...); err != nil {
			return nil, err
		}
	}
	changed, err := s.changedGroups(ctx, touched, was)
	if err != nil {
		return nil, err
	}
	out := make([]GroupChange, 0, len(changed))
	for _, g := range changed {
		told := gone[g.ID]
		if g.State == StateEnded {
			audience, err := s.EndAudience(ctx, g.ID)
			if err != nil {
				return nil, err
			}
			// told once, with the reason of the whole call
			told = slices.DeleteFunc(told, func(t Told) bool {
				return slices.ContainsFunc(audience, func(a Told) bool { return a.UserID == t.UserID })
			})
			told = append(told, audience...)
		}
		slices.SortFunc(told, func(a, b Told) int { return strings.Compare(a.UserID, b.UserID) })
		out = append(out, GroupChange{GroupCall: g, Told: told})
	}
	return out, nil
}

// changedGroups loads the calls a sweep examined, in id order, and keeps those whose version moved since `was`: a call is
// reported once however many changes it had, and a request that settled the rule first leaves nothing to report.
func (s *Store) changedGroups(ctx context.Context, touched map[string]bool, was map[string]int64) ([]GroupCall, error) {
	ids := make([]string, 0, len(touched))
	for id := range touched {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var out []GroupCall
	for _, id := range ids {
		var g GroupCall
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) (err error) {
			g, err = loadGroup(ctx, tx, id, "")
			return err
		})
		if err != nil {
			return nil, err
		}
		if g.Version != was[id] {
			out = append(out, g)
		}
	}
	return out, nil
}

func (s *Store) runningVersions(ctx context.Context) (map[string]int64, error) {
	rows, err := s.pool.Query(ctx, "SELECT id, participants_version FROM calls WHERE kind = 'group' AND state <> 'ended'")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var v int64
		if err := rows.Scan(&id, &v); err != nil {
			return nil, err
		}
		out[id] = v
	}
	return out, rows.Err()
}
