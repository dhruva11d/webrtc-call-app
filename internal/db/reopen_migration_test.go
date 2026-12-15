package db_test

import (
	"context"
	"testing"

	"call-app/internal/db/dbtest"
)

// A person who declined, missed or left a group call is invited again by reopening their row, because the key is
// (call_id, user_id). The capacity and ended-call rules that guard an INSERT must guard that reopen too (I2, I4).
func TestReopeningARowObeysTheSameRulesAsInserting(t *testing.T) {
	pool := dbtest.Migrated(t)
	ctx := context.Background()
	u := []string{user(t, pool, "reopen_a"), user(t, pool, "reopen_b"), user(t, pool, "reopen_c")}

	var id string
	pool.QueryRow(ctx, `INSERT INTO calls (initiator_id, state, kind, max_participants) VALUES ($1,'active','group',2) RETURNING id`, u[0]).Scan(&id)
	mustWork(t, pool, "host", `INSERT INTO call_participants (call_id, user_id, role, status, seat) VALUES ($1,$2,'host','joined',0)`, id, u[0])
	mustWork(t, pool, "member", `INSERT INTO call_participants (call_id, user_id, role, status, seat) VALUES ($1,$2,'member','joined',1)`, id, u[1])
	mustWork(t, pool, "closed row", `INSERT INTO call_participants (call_id, user_id, role, status, left_at) VALUES ($1,$2,'member','declined',now())`, id, u[2])

	_, err := pool.Exec(ctx, `UPDATE call_participants SET status='invited', left_at=NULL WHERE call_id=$1 AND user_id=$2`, id, u[2])
	if code, msg := pgCode(err); code != "P0001" || msg != "call_full" {
		t.Fatalf("reopening into a full call: %q %q, want call_full", code, msg)
	}
	mustWork(t, pool, "member leaves", `UPDATE call_participants SET status='left', left_at=now() WHERE call_id=$1 AND user_id=$2`, id, u[1])
	mustWork(t, pool, "reopen with room", `UPDATE call_participants SET status='invited', left_at=NULL WHERE call_id=$1 AND user_id=$2`, id, u[2])

	// closing and editing an open row must not trigger the check
	mustWork(t, pool, "edit open row", `UPDATE call_participants SET muted = true WHERE call_id=$1 AND user_id=$2`, id, u[0])

	// an ended call stays without open people
	mustWork(t, pool, "end", `UPDATE calls SET state='ended', end_reason='completed', ended_at=now() WHERE id=$1`, id)
	mustWork(t, pool, "reopen in an ended call", `UPDATE call_participants SET status='invited', left_at=NULL WHERE call_id=$1 AND user_id=$2`, id, u[1])
	var open int
	pool.QueryRow(ctx, `SELECT count(*) FROM call_participants WHERE call_id=$1 AND left_at IS NULL`, id).Scan(&open)
	if open != 0 {
		t.Fatalf("%d open people in an ended call", open)
	}
}
