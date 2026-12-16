// Package calls owns the call state machine. Postgres holds the truth: a request is applied inside one
// transaction that locks the call, settles any deadline that has already passed, and only then looks
// at what was asked. The phones only ever ask.
//
// Not here yet: push, the WebSocket messages around these calls (hub) and the media binding (P3).
package calls

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	StateRinging      = "ringing"
	StateConnecting   = "connecting"
	StateActive       = "active"
	StateReconnecting = "reconnecting"
	StateEnded        = "ended"

	ReasonBusy      = "busy"
	ReasonMissed    = "missed"
	ReasonDeclined  = "declined"
	ReasonCancelled = "cancelled"
	ReasonCompleted = "completed"
	ReasonFailed    = "failed"
	ReasonDropped   = "dropped"

	MediaConnecting = "connecting"
	MediaConnected  = "connected"
	MediaLost       = "lost"
)

var (
	ErrCallerBusy = errors.New("you are already in a call")
	ErrSelfCall   = errors.New("you cannot call yourself")
	ErrNotFound   = errors.New("no such call for this user")
	// ErrNotConnected is also what a stranger gets for someone who does not exist or is busy, so a
	// call attempt can never be used to learn anything about a person.
	ErrNotConnected = errors.New("you are not connected to that person")
	ErrInvalid      = errors.New("invalid request")
	// ErrServerBusy means the server-wide cap on people is reached (protocol: server_busy).
	ErrServerBusy = errors.New("the server is busy")
)

// Timers are how long each waiting state lasts. They are stored as absolute deadlines in the call row.
type Timers struct{ Ring, Connect, Reconnect time.Duration }

var DefaultTimers = Timers{Ring: 45 * time.Second, Connect: 20 * time.Second, Reconnect: 30 * time.Second}

// Call is what every request answers with: the state the call really is in.
type Call struct {
	ID                 string
	State              string
	EndReason          string
	CallerID, CalleeID string
	// MediaRoom is the SFU room of this call: one per call, never reused.
	MediaRoom string
	// E2EE is fixed when the call is made.
	E2EE bool
	// Changed is true when this request moved the call to a new state (a deadline that had passed
	// counts). A repeat or a refused request leaves it false, so the other person is told only once.
	Changed bool
}

// View is a call as one of its two people sees it.
type View struct {
	Call
	Role     string
	PeerID   string
	PeerName string
	Deadline *time.Time
	Created  time.Time
}

type Store struct {
	pool   *pgxpool.Pool
	Timers Timers
	// MaxPeople is the server-wide cap on people who are joined or ringing in all calls (ADR 21). 0 means no cap.
	MaxPeople int
	// AwaitMedia is set when a media server reports who is sending: a person who joins a group call and never does is
	// then dropped like one whose media was lost. Without a media server nobody would ever be heard from.
	AwaitMedia bool
}

func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool, Timers: DefaultTimers} }

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type querier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// Start rings the callee. A busy callee gives a call that is already ended with reason busy. Sending the
// same requestID again returns the same call, whatever state it has reached by then.
func (s *Store) Start(ctx context.Context, requestID, callerID, calleeID string, opts ...StartOption) (Call, error) {
	callerID, calleeID = strings.ToLower(callerID), strings.ToLower(calleeID)
	if callerID == calleeID {
		return Call{}, ErrSelfCall
	}
	if !uuidPattern.MatchString(calleeID) {
		// Same answer as for a stranger, so a made-up id learns nothing.
		return Call{}, ErrNotConnected
	}
	if len(requestID) > 64 {
		return Call{}, ErrInvalid
	}
	for range 3 {
		call, existing, err := s.insert(ctx, requestID, callerID, calleeID, StateRinging, "", options(opts).e2ee)
		if !isOpenCallConflict(err) {
			call.Changed = err == nil && !existing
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
			call, _, err := s.insert(ctx, requestID, callerID, calleeID, StateEnded, ReasonBusy, options(opts).e2ee)
			return call, err
		}
		// The call that was in the way ended in the meantime: try again.
	}
	return Call{}, fmt.Errorf("could not start the call: the users kept changing state")
}

func (s *Store) insert(ctx context.Context, requestID, callerID, calleeID, state, reason string, e2ee bool) (call Call, existing bool, err error) {
	call = Call{State: state, EndReason: reason, CallerID: callerID, CalleeID: calleeID, E2EE: e2ee}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if state != StateEnded {
			if err := s.lockAdmission(ctx, tx); err != nil {
				return err
			}
		}
		if requestID != "" {
			// Copies of one request queue up here, so the second sees the first one's call instead of
			// failing as "already in a call".
			if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", callerID+":"+requestID); err != nil {
				return err
			}
			var id string
			err := tx.QueryRow(ctx, "SELECT call_id FROM start_requests WHERE user_id = $1 AND request_id = $2", callerID, requestID).Scan(&id)
			if err == nil {
				existing = true
				call, err = loadCall(ctx, tx, id)
				return err
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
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
			INSERT INTO calls (initiator_id, state, end_reason, ended_at, state_deadline, e2ee)
			VALUES ($1, $2, nullif($3, ''),
			        CASE WHEN $2 = 'ended' THEN now() END,
			        CASE WHEN $2 = 'ringing' THEN now() + $4 * interval '1 microsecond' END, $5)
			RETURNING id`, callerID, state, reason, s.Timers.Ring.Microseconds(), e2ee).Scan(&call.ID)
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
		if err := s.checkAdmission(ctx, tx); err != nil {
			return err
		}
		kind := state
		if reason != "" {
			kind = reason
		}
		if _, err = tx.Exec(ctx, "INSERT INTO call_events (call_id, kind, actor_id) VALUES ($1, $2, $3)", call.ID, kind, callerID); err != nil {
			return err
		}
		if requestID != "" {
			_, err = tx.Exec(ctx, "INSERT INTO start_requests (user_id, request_id, call_id) VALUES ($1, $2, $3)", callerID, requestID, call.ID)
		}
		return err
	})
	if err != nil {
		return Call{}, false, err
	}
	return call, existing, nil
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

func loadCall(ctx context.Context, q querier, callID string) (Call, error) {
	c := Call{ID: callID}
	err := q.QueryRow(ctx, `
		SELECT c.state, coalesce(c.end_reason, ''), caller.user_id, callee.user_id, c.media_room, c.e2ee
		FROM calls c
		JOIN call_participants caller ON caller.call_id = c.id AND caller.role = 'caller'
		JOIN call_participants callee ON callee.call_id = c.id AND callee.role = 'callee'
		WHERE c.id = $1`, callID).Scan(&c.State, &c.EndReason, &c.CallerID, &c.CalleeID, &c.MediaRoom, &c.E2EE)
	if errors.Is(err, pgx.ErrNoRows) {
		return Call{}, ErrNotFound
	}
	return c, err
}

// seat is what a request is told about the call it touches, after any passed deadline was settled.
type seat struct{ state, role string }

// transition is the one place a request meets a call. It locks the call, ends it if a deadline has
// already passed (so a late request never depends on the sweeper having run), lets apply change it, and
// returns the call as it then is. A person who is not in the call gets ErrNotFound.
func (s *Store) transition(ctx context.Context, callID, userID string, apply func(tx pgx.Tx, me seat) error) (Call, error) {
	callID = strings.ToLower(callID)
	if !uuidPattern.MatchString(callID) {
		return Call{}, ErrNotFound
	}
	var out Call
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var me seat
		var overdue bool
		var found string
		err := tx.QueryRow(ctx, `
			SELECT c.state, p.role, coalesce(c.state_deadline <= now(), false)
			FROM calls c JOIN call_participants p ON p.call_id = c.id AND p.user_id = $2
			WHERE c.id = $1 AND c.kind = 'direct' FOR UPDATE OF c`, callID, userID).Scan(&me.state, &me.role, &overdue)
		found = me.state
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if reason := expiryReason[me.state]; overdue && reason != "" {
			if err := endCall(ctx, tx, callID, reason, ""); err != nil {
				return err
			}
			me.state = StateEnded
		}
		if err := apply(tx, me); err != nil {
			return err
		}
		out, err = loadCall(ctx, tx, callID)
		out.Changed = out.State != found
		return err
	})
	return out, err
}

// Why a call ends when its deadline passes while it is in each waiting state.
var expiryReason = map[string]string{StateRinging: ReasonMissed, StateConnecting: ReasonFailed, StateReconnecting: ReasonDropped}

func endCall(ctx context.Context, tx pgx.Tx, callID, reason, actor string) error {
	if _, err := tx.Exec(ctx, "UPDATE calls SET state = 'ended', end_reason = $2, ended_at = now(), state_deadline = NULL WHERE id = $1 AND state <> 'ended'", callID, reason); err != nil {
		return err
	}
	return addEvent(ctx, tx, callID, reason, actor)
}

func addEvent(ctx context.Context, tx pgx.Tx, callID, kind, actor string) error {
	var actorID any
	if actor != "" {
		actorID = actor
	}
	_, err := tx.Exec(ctx, "INSERT INTO call_events (call_id, kind, actor_id) VALUES ($1, $2, $3)", callID, kind, actorID)
	return err
}

// Accept moves a ringing call to connecting. Only the callee can, and only before the deadline.
func (s *Store) Accept(ctx context.Context, callID, userID string) (Call, error) {
	return s.transition(ctx, callID, userID, func(tx pgx.Tx, me seat) error {
		if me.state != StateRinging || me.role != "callee" {
			return nil
		}
		if _, err := tx.Exec(ctx, "UPDATE calls SET state = 'connecting', answered_at = now(), state_deadline = now() + $2 * interval '1 microsecond' WHERE id = $1",
			strings.ToLower(callID), s.Timers.Connect.Microseconds()); err != nil {
			return err
		}
		return addEvent(ctx, tx, strings.ToLower(callID), "accepted", userID)
	})
}

// Decline ends a ringing call for the callee.
func (s *Store) Decline(ctx context.Context, callID, userID string) (Call, error) {
	return s.transition(ctx, callID, userID, func(tx pgx.Tx, me seat) error {
		if me.state != StateRinging || me.role != "callee" {
			return nil
		}
		return endCall(ctx, tx, strings.ToLower(callID), ReasonDeclined, userID)
	})
}

// Cancel ends a ringing call for the caller.
func (s *Store) Cancel(ctx context.Context, callID, userID string) (Call, error) {
	return s.transition(ctx, callID, userID, func(tx pgx.Tx, me seat) error {
		if me.state != StateRinging || me.role != "caller" {
			return nil
		}
		return endCall(ctx, tx, strings.ToLower(callID), ReasonCancelled, userID)
	})
}

// End hangs up after the call was answered. Before the media was up it counts as cancelled, after as
// completed. Either person can.
func (s *Store) End(ctx context.Context, callID, userID string) (Call, error) {
	return s.transition(ctx, callID, userID, func(tx pgx.Tx, me seat) error {
		reason := map[string]string{StateConnecting: ReasonCancelled, StateActive: ReasonCompleted, StateReconnecting: ReasonCompleted}[me.state]
		if reason == "" {
			return nil
		}
		return endCall(ctx, tx, strings.ToLower(callID), reason, userID)
	})
}

// MediaState records what this person's media connection is doing and moves the call along: both up
// makes it active, one lost makes it reconnecting, both up again makes it active again.
func (s *Store) MediaState(ctx context.Context, callID, userID, state string) (Call, error) {
	if state != MediaConnecting && state != MediaConnected && state != MediaLost {
		return Call{}, ErrInvalid
	}
	return s.transition(ctx, callID, userID, func(tx pgx.Tx, me seat) error {
		if me.state != StateConnecting && me.state != StateActive && me.state != StateReconnecting {
			return nil
		}
		id := strings.ToLower(callID)
		if _, err := tx.Exec(ctx, `
			UPDATE call_participants
			SET media_state = $3, joined_at = CASE WHEN $3 = 'connected' THEN coalesce(joined_at, now()) ELSE joined_at END
			WHERE call_id = $1 AND user_id = $2`, id, userID, state); err != nil {
			return err
		}
		var connected, lost int
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FILTER (WHERE media_state = 'connected'), count(*) FILTER (WHERE media_state = 'lost')
			FROM call_participants WHERE call_id = $1`, id).Scan(&connected, &lost); err != nil {
			return err
		}
		switch {
		case me.state == StateConnecting && connected == 2:
			return s.setState(ctx, tx, id, StateActive, "active", userID, 0)
		case me.state == StateActive && lost > 0:
			return s.setState(ctx, tx, id, StateReconnecting, "reconnecting", userID, s.Timers.Reconnect)
		case me.state == StateReconnecting && connected == 2:
			return s.setState(ctx, tx, id, StateActive, "restored", userID, 0)
		}
		return nil
	})
}

// setState moves a call to a state, with a deadline for the waiting ones and none for active.
func (s *Store) setState(ctx context.Context, tx pgx.Tx, callID, state, event, actor string, deadline time.Duration) error {
	if _, err := tx.Exec(ctx, `
		UPDATE calls SET state = $2, state_deadline = CASE WHEN $3 > 0 THEN now() + $3 * interval '1 microsecond' END
		WHERE id = $1`, callID, state, deadline.Microseconds()); err != nil {
		return err
	}
	return addEvent(ctx, tx, callID, event, actor)
}

// RecoverAfterRestart is run once, before the server takes requests. The media server is part of this
// process, so after a restart no call has any media and nothing would ever report that. Each answered call
// gets a new media room, which makes a phone join again instead of keeping its dead connection, and a
// fresh deadline, so that a call nobody comes back to is ended by the sweeper.
// A group call keeps its state: each person in it is marked as lost, and whoever does not come back is dropped.
func (s *Store) RecoverAfterRestart(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		WITH moved AS (
			UPDATE calls SET media_room = replace(gen_random_uuid()::text, '-', ''),
				state = CASE state WHEN 'connecting' THEN 'connecting' ELSE 'reconnecting' END,
				state_deadline = now() + CASE state WHEN 'connecting' THEN $1::bigint ELSE $2::bigint END * interval '1 microsecond'
			WHERE kind = 'direct' AND state IN ('connecting', 'active', 'reconnecting')
			RETURNING id),
		people AS (UPDATE call_participants p SET media_state = 'lost' FROM moved WHERE p.call_id = moved.id),
		groups AS (
			UPDATE calls SET media_room = replace(gen_random_uuid()::text, '-', ''), participants_version = participants_version + 1
			WHERE kind = 'group' AND state <> 'ended'
			RETURNING id),
		members AS (
			UPDATE call_participants p SET media_state = 'lost', lost_at = now() FROM groups
			WHERE p.call_id = groups.id AND p.status = 'joined' AND p.left_at IS NULL)
		INSERT INTO call_events (call_id, kind) SELECT id, 'reconnecting' FROM moved UNION ALL SELECT id, 'reconnecting' FROM groups`,
		s.Timers.Connect.Microseconds(), s.Timers.Reconnect.Microseconds())
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// ExpireDue ends every call whose deadline has passed and returns them, so the people in them can be told.
// It is safe to run at any time and from several processes, and a restarted server runs it first.
// Group calls are not its business: they have no caller and callee, and their deadlines are per person (G1 item 8).
func (s *Store) ExpireDue(ctx context.Context) ([]Call, error) {
	rows, err := s.pool.Query(ctx, `
		WITH moved AS (
			UPDATE calls SET state = 'ended', ended_at = now(), state_deadline = NULL,
			                 end_reason = CASE state WHEN 'ringing' THEN 'missed' WHEN 'connecting' THEN 'failed' ELSE 'dropped' END
			WHERE kind = 'direct' AND state IN ('ringing', 'connecting', 'reconnecting') AND state_deadline <= now()
			RETURNING id, end_reason, media_room),
		events AS (INSERT INTO call_events (call_id, kind) SELECT id, end_reason FROM moved)
		SELECT m.id, m.end_reason, caller.user_id, callee.user_id, m.media_room
		FROM moved m
		JOIN call_participants caller ON caller.call_id = m.id AND caller.role = 'caller'
		JOIN call_participants callee ON callee.call_id = m.id AND callee.role = 'callee'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ended []Call
	for rows.Next() {
		c := Call{State: StateEnded}
		if err := rows.Scan(&c.ID, &c.EndReason, &c.CallerID, &c.CalleeID, &c.MediaRoom); err != nil {
			return nil, err
		}
		ended = append(ended, c)
	}
	return ended, rows.Err()
}

// MediaByRoom records that the media of one person in a call room started (up) or stopped, as the SFU
// saw it. A room that belongs to no running call, such as a lab room or a call that has ended, gives
// ErrNotFound.
func (s *Store) MediaByRoom(ctx context.Context, room, name string, up bool) (Call, error) {
	var callID, userID string
	err := s.pool.QueryRow(ctx, `
		SELECT c.id, p.user_id FROM calls c JOIN call_participants p ON p.call_id = c.id
		WHERE c.media_room = $1 AND replace(p.user_id::text, '-', '') = $2 AND c.state <> 'ended'`,
		room, strings.ToLower(name)).Scan(&callID, &userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Call{}, ErrNotFound
	}
	if err != nil {
		return Call{}, err
	}
	state := MediaLost
	if up {
		state = MediaConnected
	}
	return s.MediaState(ctx, callID, userID, state)
}

// PurgeRequests forgets request ids older than a day: nobody retries that late.
func (s *Store) PurgeRequests(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, "DELETE FROM start_requests WHERE created_at < now() - interval '24 hours'")
	return tag.RowsAffected(), err
}

const viewSQL = `
	SELECT c.id, c.state, coalesce(c.end_reason, ''), c.state_deadline, me.role, peer.user_id, u.display_name, c.created_at, c.media_room, c.e2ee
	FROM calls c
	JOIN call_participants me ON me.call_id = c.id AND me.user_id = $1
	JOIN call_participants peer ON peer.call_id = c.id AND peer.user_id <> $1
	JOIN users u ON u.id = peer.user_id`

func scanView(row pgx.Row, userID string) (View, error) {
	var v View
	if err := row.Scan(&v.ID, &v.State, &v.EndReason, &v.Deadline, &v.Role, &v.PeerID, &v.PeerName, &v.Created, &v.MediaRoom, &v.E2EE); err != nil {
		return View{}, err
	}
	v.CallerID, v.CalleeID = userID, v.PeerID
	if v.Role == "callee" {
		v.CallerID, v.CalleeID = v.PeerID, userID
	}
	return v, nil
}

// Get returns one call as its participant sees it, after settling a deadline that has passed.
func (s *Store) Get(ctx context.Context, callID, userID string) (View, error) {
	if _, err := s.transition(ctx, callID, userID, func(pgx.Tx, seat) error { return nil }); err != nil {
		return View{}, err
	}
	v, err := scanView(s.pool.QueryRow(ctx, viewSQL+" WHERE c.id = $2", userID, strings.ToLower(callID)), userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return View{}, ErrNotFound
	}
	return v, err
}

// Open returns the call the user is in right now, or nil. It is what a phone is told when it reconnects.
func (s *Store) Open(ctx context.Context, userID string) (*View, error) {
	var callID string
	err := s.pool.QueryRow(ctx, "SELECT call_id FROM call_participants WHERE user_id = $1 AND left_at IS NULL", userID).Scan(&callID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v, err := s.Get(ctx, callID, userID)
	if errors.Is(err, ErrNotFound) || (err == nil && v.State == StateEnded) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &v, nil
}
