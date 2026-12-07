// Package calls owns the call state machine. Postgres holds the truth: every transition is one
// statement or transaction that changes a call only if it is still in the expected state.
//
// Only start, accept and ring expiry exist so far. Not here yet: push, decline, cancel, end and the
// later states (P2).
package calls

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	StateRinging    = "ringing"
	StateConnecting = "connecting"
	StateEnded      = "ended"

	ReasonBusy   = "busy"
	ReasonMissed = "missed"
)

var (
	ErrCallerBusy = errors.New("you are already in a call")
	ErrSelfCall   = errors.New("you cannot call yourself")
	ErrNotFound   = errors.New("no such call for this user")
	// ErrNotConnected is also what a stranger gets for someone who does not exist or is busy, so a
	// call attempt can never be used to learn anything about a person.
	ErrNotConnected = errors.New("you are not connected to that person")
)

type Call struct {
	ID        string
	State     string
	EndReason string
}

type Store struct{ pool *pgxpool.Pool }

func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// Start rings the callee. A busy callee gives a call that is already ended with reason busy.
func (s *Store) Start(ctx context.Context, callerID, calleeID string, ringFor time.Duration) (Call, error) {
	callerID, calleeID = strings.ToLower(callerID), strings.ToLower(calleeID)
	if callerID == calleeID {
		return Call{}, ErrSelfCall
	}
	for range 3 {
		call, err := s.insert(ctx, callerID, calleeID, StateRinging, "", ringFor)
		if !isOpenCallConflict(err) {
			return call, err
		}
		// The caller is checked first: when two users call each other at once, the loser is the one
		// already being rung, not someone calling a busy person.
		busy, err := s.hasOpenCall(ctx, callerID)
		if err != nil {
			return Call{}, err
		}
		if busy {
			return Call{}, ErrCallerBusy
		}
		busy, err = s.hasOpenCall(ctx, calleeID)
		if err != nil {
			return Call{}, err
		}
		if busy {
			return s.insert(ctx, callerID, calleeID, StateEnded, ReasonBusy, 0)
		}
		// The call that was in the way ended in the meantime: try again.
	}
	return Call{}, fmt.Errorf("could not start the call: the users kept changing state")
}

func (s *Store) insert(ctx context.Context, callerID, calleeID, state, reason string, ringFor time.Duration) (Call, error) {
	call := Call{State: state, EndReason: reason}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The share lock holds off a removal until this call is saved, so a connection cannot be removed
		// half way through starting a call that was allowed a moment earlier.
		var connected bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM connections
			               WHERE user_low = least($1::uuid, $2::uuid) AND user_high = greatest($1::uuid, $2::uuid)
			                 AND removed_at IS NULL FOR SHARE)`, callerID, calleeID).Scan(&connected); err != nil {
			return err
		}
		if !connected {
			return ErrNotConnected
		}
		err := tx.QueryRow(ctx, `
			INSERT INTO calls (initiator_id, state, end_reason, ended_at, state_deadline)
			VALUES ($1, $2, nullif($3, ''),
			        CASE WHEN $2 = 'ended' THEN now() END,
			        CASE WHEN $2 = 'ringing' THEN now() + $4 * interval '1 microsecond' END)
			RETURNING id`, callerID, state, reason, ringFor.Microseconds()).Scan(&call.ID)
		if err != nil {
			return err
		}
		rows := [2][2]string{{callerID, "caller"}, {calleeID, "callee"}}
		// Always lock users in the same order, or two users calling each other deadlock.
		if rows[1][0] < rows[0][0] {
			rows[0], rows[1] = rows[1], rows[0]
		}
		for _, r := range rows {
			if _, err := tx.Exec(ctx, "INSERT INTO call_participants (call_id, user_id, role) VALUES ($1, $2, $3)", call.ID, r[0], r[1]); err != nil {
				return err
			}
		}
		kind := state
		if reason != "" {
			kind = reason
		}
		_, err = tx.Exec(ctx, "INSERT INTO call_events (call_id, kind, actor_id) VALUES ($1, $2, $3)", call.ID, kind, callerID)
		return err
	})
	if err != nil {
		return Call{}, err
	}
	return call, nil
}

func isOpenCallConflict(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "one_open_call_per_user"
}

func (s *Store) hasOpenCall(ctx context.Context, userID string) (bool, error) {
	var open bool
	err := s.pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM call_participants WHERE user_id = $1 AND left_at IS NULL)", userID).Scan(&open)
	return open, err
}

// Accept moves a ringing call to connecting if the callee asks before the deadline. It returns the
// state the call is really in, which is what the phone must show, so a retry is harmless.
func (s *Store) Accept(ctx context.Context, callID, userID string, connectFor time.Duration) (Call, error) {
	_, err := s.pool.Exec(ctx, `
		WITH moved AS (
			UPDATE calls c
			SET state = 'connecting', answered_at = now(), state_deadline = now() + $3 * interval '1 microsecond'
			WHERE c.id = $1
			  AND c.state = 'ringing'
			  AND c.state_deadline > now()
			  AND EXISTS (SELECT 1 FROM call_participants p WHERE p.call_id = c.id AND p.user_id = $2 AND p.role = 'callee')
			RETURNING c.id)
		INSERT INTO call_events (call_id, kind, actor_id) SELECT id, 'accepted', $2 FROM moved`,
		callID, userID, connectFor.Microseconds())
	if err != nil {
		return Call{}, err
	}
	// A late accept must not depend on the sweeper having run.
	if _, err := s.expire(ctx, callID); err != nil {
		return Call{}, err
	}
	call := Call{ID: callID}
	err = s.pool.QueryRow(ctx, `
		SELECT c.state, coalesce(c.end_reason, '') FROM calls c
		JOIN call_participants p ON p.call_id = c.id AND p.user_id = $2 AND p.role = 'callee'
		WHERE c.id = $1`, callID, userID).Scan(&call.State, &call.EndReason)
	if errors.Is(err, pgx.ErrNoRows) {
		return Call{}, ErrNotFound
	}
	return call, err
}

// ExpireRinging ends every ringing call whose deadline has passed. It is safe to run at any time and
// from several processes, and it is what a restarted server runs first.
func (s *Store) ExpireRinging(ctx context.Context) (int64, error) {
	return s.expire(ctx, "")
}

func (s *Store) expire(ctx context.Context, callID string) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		WITH moved AS (
			UPDATE calls SET state = 'ended', end_reason = 'missed', ended_at = now()
			WHERE state = 'ringing' AND state_deadline <= now() AND ($1 = '' OR id::text = $1)
			RETURNING id)
		INSERT INTO call_events (call_id, kind) SELECT id, 'missed' FROM moved`, strings.ToLower(callID))
	return tag.RowsAffected(), err
}
