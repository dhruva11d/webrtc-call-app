package db_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"call-app/internal/db"
	"call-app/internal/db/dbtest"
)

const groupMigration = "0003_group_calls.sql"

// before returns the shipped migrations that sort before name: the schema the previous program version ran on.
func before(t *testing.T, name string) fstest.MapFS {
	t.Helper()
	out := fstest.MapFS{}
	all := db.Migrations()
	names, err := fs.Glob(all, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if n < name {
			body, err := fs.ReadFile(all, n)
			if err != nil {
				t.Fatal(err)
			}
			out[n] = &fstest.MapFile{Data: body}
		}
	}
	return out
}

func user(t *testing.T, pool *pgxpool.Pool, name string) string {
	t.Helper()
	var id string
	err := pool.QueryRow(context.Background(),
		`INSERT INTO users (username, display_name, password_hash) VALUES ($1, $1, 'x') RETURNING id`, name).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// pgCode returns the SQLSTATE and message of a Postgres error, or "" when err is not one.
func pgCode(err error) (code, msg string) {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code, pe.Message
	}
	return "", ""
}

func mustFail(t *testing.T, pool *pgxpool.Pool, wantCode, what, sql string, args ...any) {
	t.Helper()
	_, err := pool.Exec(context.Background(), sql, args...)
	if code, _ := pgCode(err); code != wantCode {
		t.Fatalf("%s: want SQLSTATE %s, got %v", what, wantCode, err)
	}
}

func mustWork(t *testing.T, pool *pgxpool.Pool, what, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

// T-DATA-01: rows made on 0001 and 0002 survive 0003 and keep working.
func TestOldRowsSurviveTheGroupMigration(t *testing.T) {
	pool := dbtest.Empty(t)
	ctx := context.Background()
	if _, err := db.Migrate(ctx, pool, before(t, groupMigration)); err != nil {
		t.Fatal(err)
	}
	a, b, c, d := user(t, pool, "aaa"), user(t, pool, "bbb"), user(t, pool, "ccc"), user(t, pool, "ddd")

	var ended, ringing string
	pool.QueryRow(ctx, `INSERT INTO calls (initiator_id, state, end_reason, ended_at) VALUES ($1,'ended','completed',now()) RETURNING id`, c).Scan(&ended)
	mustWork(t, pool, "old ended participants", `INSERT INTO call_participants (call_id, user_id, role, joined_at) VALUES ($1,$2,'caller',now()), ($1,$3,'callee',now())`, ended, c, d)
	pool.QueryRow(ctx, `INSERT INTO calls (initiator_id, state, state_deadline) VALUES ($1,'ringing', now() + interval '30 seconds') RETURNING id`, a).Scan(&ringing)
	mustWork(t, pool, "old ringing participants", `INSERT INTO call_participants (call_id, user_id, role) VALUES ($1,$2,'caller'), ($1,$3,'callee')`, ringing, a, b)
	mustWork(t, pool, "old start request", `INSERT INTO start_requests (user_id, request_id, call_id) VALUES ($1,'r1',$2)`, a, ringing)

	applied, err := db.Migrate(ctx, pool, db.Migrations())
	if err != nil {
		t.Fatalf("0003 on a database with rows: %v", err)
	}
	if len(applied) != 3 || applied[0] != groupMigration || applied[1] != "0004_reopen_rules.sql" || applied[2] != "0005_e2ee.sql" {
		t.Fatalf("only %s, the reopen rules and encryption should be new (0001 and 0002 must not change), applied %v", groupMigration, applied)
	}

	var kind, host string
	var max int
	pool.QueryRow(ctx, `SELECT kind, host_id, max_participants FROM calls WHERE id = $1`, ringing).Scan(&kind, &host, &max)
	if kind != "direct" || host != a || max != 2 {
		t.Fatalf("old call: kind %q host %q (want the caller %q) max %d", kind, host, a, max)
	}
	pool.QueryRow(ctx, `SELECT kind, host_id, max_participants FROM calls WHERE id = $1`, ended).Scan(&kind, &host, &max)
	if kind != "direct" || host != c || max != 2 {
		t.Fatalf("old ended call: kind %q host %q max %d", kind, host, max)
	}
	var seats int
	pool.QueryRow(ctx, `SELECT count(*) FROM call_participants WHERE seat IS NOT NULL`).Scan(&seats)
	if seats != 0 {
		t.Fatalf("old rows have no seat, %d do", seats)
	}

	// The old flow still works on the new schema: the busy rule, and ending a call frees its people.
	// a is in the ringing call: a second open row for a anywhere else must be refused by the busy-rule index
	var other string
	pool.QueryRow(ctx, `INSERT INTO calls (initiator_id, state) VALUES ($1,'active') RETURNING id`, d).Scan(&other)
	mustFail(t, pool, "23505", "busy rule", `INSERT INTO call_participants (call_id, user_id, role) VALUES ($1,$2,'callee')`, other, a)
	mustWork(t, pool, "end the old call", `UPDATE calls SET state='ended', end_reason='cancelled', ended_at=now() WHERE id=$1`, ringing)
	var open int
	pool.QueryRow(ctx, `SELECT count(*) FROM call_participants WHERE call_id=$1 AND left_at IS NULL`, ringing).Scan(&open)
	if open != 0 {
		t.Fatalf("ending a call must free its people, %d still open", open)
	}
	mustFail(t, pool, "23514", "ended is final", `UPDATE calls SET state='active' WHERE id=$1`, ringing)
}

// T-DATA-02: the previous program inserts without host, kind or status. The defaults must make that work.
func TestTheOldWayOfInsertingStillWorks(t *testing.T) {
	pool := dbtest.Migrated(t)
	ctx := context.Background()
	a, b := user(t, pool, "aaa"), user(t, pool, "bbb")

	var id, host, kind string
	var max int
	if err := pool.QueryRow(ctx, `INSERT INTO calls (initiator_id, state, state_deadline) VALUES ($1,'ringing', now() + interval '30 seconds') RETURNING id`, a).Scan(&id); err != nil {
		t.Fatalf("old insert of a call: %v", err)
	}
	pool.QueryRow(ctx, `SELECT host_id, kind, max_participants FROM calls WHERE id=$1`, id).Scan(&host, &kind, &max)
	if host != a || kind != "direct" || max != 2 {
		t.Fatalf("defaults: host %q (want %q) kind %q max %d", host, a, kind, max)
	}
	mustWork(t, pool, "old insert of participants", `INSERT INTO call_participants (call_id, user_id, role) VALUES ($1,$2,'caller'), ($1,$3,'callee')`, id, a, b)
	var status string
	pool.QueryRow(ctx, `SELECT status FROM call_participants WHERE call_id=$1 AND user_id=$2`, id, b).Scan(&status)
	if status != "joined" {
		t.Fatalf("default status: %q", status)
	}
	// every end reason the old program knows still works
	for i, reason := range []string{"unavailable", "busy", "declined", "cancelled", "missed", "failed", "dropped", "completed"} {
		mustWork(t, pool, "old end reason "+reason, `INSERT INTO calls (initiator_id, state, end_reason, ended_at) VALUES ($1,'ended',$2,now())`, a, reason)
		_ = i
	}
}

// The rules the new columns add (invariants I2, I3, I5 and the new vocabulary).
func TestGroupRulesAreEnforcedByTheDatabase(t *testing.T) {
	pool := dbtest.Migrated(t)
	ctx := context.Background()
	u := make([]string, 6)
	for i := range u {
		u[i] = user(t, pool, fmt.Sprintf("user%d", i))
	}

	t.Run("a direct call holds two people, not three (I2, I9)", func(t *testing.T) {
		var id string
		pool.QueryRow(ctx, `INSERT INTO calls (initiator_id, state) VALUES ($1,'active') RETURNING id`, u[0]).Scan(&id)
		mustWork(t, pool, "first", `INSERT INTO call_participants (call_id, user_id, role) VALUES ($1,$2,'caller')`, id, u[0])
		mustWork(t, pool, "second", `INSERT INTO call_participants (call_id, user_id, role) VALUES ($1,$2,'callee')`, id, u[1])
		_, err := pool.Exec(ctx, `INSERT INTO call_participants (call_id, user_id, role) VALUES ($1,$2,'member')`, id, u[2])
		if code, msg := pgCode(err); code != "P0001" || msg != "call_full" {
			t.Fatalf("third person in a direct call: %v", err)
		}
		mustWork(t, pool, "end", `UPDATE calls SET state='ended', end_reason='completed', ended_at=now() WHERE id=$1`, id)
	})

	var g string
	pool.QueryRow(ctx, `INSERT INTO calls (initiator_id, state, kind, max_participants) VALUES ($1,'active','group',10) RETURNING id`, u[3]).Scan(&g)

	t.Run("two open people cannot share a seat (I3), a freed seat can be reused", func(t *testing.T) {
		mustWork(t, pool, "host", `INSERT INTO call_participants (call_id, user_id, role, status, seat) VALUES ($1,$2,'host','joined',0)`, g, u[3])
		mustFail(t, pool, "23505", "same seat", `INSERT INTO call_participants (call_id, user_id, role, status, seat) VALUES ($1,$2,'member','joined',0)`, g, u[4])
		mustWork(t, pool, "other seat", `INSERT INTO call_participants (call_id, user_id, role, status, seat) VALUES ($1,$2,'member','joined',1)`, g, u[4])
		mustWork(t, pool, "leave", `UPDATE call_participants SET status='left', left_at=now() WHERE call_id=$1 AND user_id=$2`, g, u[4])
		mustWork(t, pool, "seat 1 again", `INSERT INTO call_participants (call_id, user_id, role, status, seat) VALUES ($1,$2,'member','joined',1)`, g, u[5])
		mustFail(t, pool, "23514", "seat 10", `UPDATE call_participants SET seat = 10 WHERE call_id=$1 AND user_id=$2`, g, u[5])
	})

	t.Run("the new words are accepted and others are not", func(t *testing.T) {
		mustFail(t, pool, "23514", "status", `UPDATE call_participants SET status='gone' WHERE call_id=$1 AND user_id=$2`, g, u[5])
		mustFail(t, pool, "23514", "role", `UPDATE call_participants SET role='boss' WHERE call_id=$1 AND user_id=$2`, g, u[5])
		mustFail(t, pool, "23514", "kind", `UPDATE calls SET kind='conference' WHERE id=$1`, g)
		mustFail(t, pool, "23514", "max 11", `UPDATE calls SET max_participants=11 WHERE id=$1`, g)
		mustFail(t, pool, "23514", "max 1", `UPDATE calls SET max_participants=1 WHERE id=$1`, g)
		for _, st := range []string{"invited", "joined", "left", "declined", "missed", "cancelled", "removed", "dropped"} {
			mustWork(t, pool, "status "+st, `UPDATE call_participants SET status=$3 WHERE call_id=$1 AND user_id=$2`, g, u[5], st)
		}
	})

	t.Run("a running call must have a host (I5); an ended call may lose it", func(t *testing.T) {
		mustFail(t, pool, "23514", "no host", `UPDATE calls SET host_id = NULL WHERE id=$1`, g)
		mustWork(t, pool, "end with host_ended", `UPDATE calls SET state='ended', end_reason='host_ended', ended_at=now() WHERE id=$1`, g)
		mustWork(t, pool, "ended, no host", `UPDATE calls SET host_id = NULL WHERE id=$1`, g)
	})

	t.Run("removing a person blocks them; the block goes with the call", func(t *testing.T) {
		var c string
		pool.QueryRow(ctx, `INSERT INTO calls (initiator_id, state, kind, max_participants) VALUES ($1,'active','group',10) RETURNING id`, u[0]).Scan(&c)
		mustWork(t, pool, "block", `INSERT INTO call_blocks (call_id, user_id, blocked_by) VALUES ($1,$2,$3)`, c, u[1], u[0])
		mustFail(t, pool, "23505", "twice", `INSERT INTO call_blocks (call_id, user_id) VALUES ($1,$2)`, c, u[1])
		mustWork(t, pool, "delete call", `DELETE FROM calls WHERE id=$1`, c)
		var n int
		pool.QueryRow(ctx, `SELECT count(*) FROM call_blocks WHERE call_id=$1`, c).Scan(&n)
		if n != 0 {
			t.Fatalf("block rows left after the call was deleted: %d", n)
		}
	})
}

// raceForTheLastPlace fills a 10-person call with 9 people, then lets 20 other people try to join at the same
// moment, each on its own connection. It returns how many got in and how many were refused with call_full.
func raceForTheLastPlace(t *testing.T, pool *pgxpool.Pool) (won, full int) {
	t.Helper()
	ctx := context.Background()
	var g string
	host := user(t, pool, "host")
	if err := pool.QueryRow(ctx, `INSERT INTO calls (initiator_id, state, kind, max_participants) VALUES ($1,'active','group',10) RETURNING id`, host).Scan(&g); err != nil {
		t.Fatal(err)
	}
	mustWork(t, pool, "host row", `INSERT INTO call_participants (call_id, user_id, role, status, seat) VALUES ($1,$2,'host','joined',0)`, g, host)
	for i := 1; i <= 8; i++ {
		mustWork(t, pool, "fill", `INSERT INTO call_participants (call_id, user_id, role, status, seat) VALUES ($1,$2,'member','joined',$3)`, g, user(t, pool, fmt.Sprintf("fill%d", i)), i)
	}
	const racers = 20
	ids := make([]string, racers)
	for i := range ids {
		ids[i] = user(t, pool, fmt.Sprintf("racer%d", i))
	}

	// One connection each: through a small pool the attempts would queue and never overlap.
	conns := make([]*pgx.Conn, racers)
	for i := range conns {
		c, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close(context.Background()) })
		conns[i] = c
	}
	var wg sync.WaitGroup
	var nWon, nFull atomic.Int32
	start := make(chan struct{})
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			// No seat: the seat index would also stop a second winner and hide a missing lock. Only I2 is tested here.
			_, err := conns[i].Exec(ctx, `INSERT INTO call_participants (call_id, user_id, role, status) VALUES ($1,$2,'member','joined')`, g, ids[i])
			switch code, msg := pgCode(err); {
			case err == nil:
				nWon.Add(1)
			case code == "P0001" && msg == "call_full":
				nFull.Add(1)
			default:
				t.Errorf("racer %d: unexpected error %v", i, err)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	return int(nWon.Load()), int(nFull.Load())
}

// T-DATA-03: 20 people, 1 free place: exactly one gets in, the other 19 are told the call is full.
func TestTwentyPeopleForOnePlaceOneWins(t *testing.T) {
	pool := dbtest.Migrated(t)
	won, full := raceForTheLastPlace(t, pool)
	if won != 1 || full != 19 {
		t.Fatalf("won %d, call_full %d: want 1 and 19", won, full)
	}
	var open int
	pool.QueryRow(context.Background(), `SELECT count(*) FROM call_participants WHERE left_at IS NULL AND role <> 'caller'`).Scan(&open)
	if open != 10 {
		t.Fatalf("open people in the call: %d, want exactly 10", open)
	}
}

// Break check for T-DATA-03: without the row lock the trigger counts before the others commit, so several people
// get in. This runs the same race on a copy of the migration with the lock removed and a pause between the count
// and the insert, which makes the overlap certain (a pause before the count was not enough: the first racer
// committed before the others counted and only one got in, so the check proved nothing).
func TestTheRaceTestFailsWithoutTheLock(t *testing.T) {
	const lock = "FROM calls WHERE id = NEW.call_id FOR UPDATE;"
	const count = "WHERE call_id = NEW.call_id AND left_at IS NULL;"
	body, err := fs.ReadFile(db.Migrations(), groupMigration)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{lock, count} {
		if strings.Count(string(body), s) != 1 {
			t.Fatalf("the migration no longer contains exactly one %q: update this break check", s)
		}
	}
	broken := strings.Replace(string(body), lock, "FROM calls WHERE id = NEW.call_id;", 1)
	broken = strings.Replace(broken, count, count+" PERFORM pg_sleep(0.5);", 1)

	files := before(t, groupMigration)
	files[groupMigration] = &fstest.MapFile{Data: []byte(broken)}
	pool := dbtest.Empty(t)
	if _, err := db.Migrate(context.Background(), pool, files); err != nil {
		t.Fatal(err)
	}
	won, _ := raceForTheLastPlace(t, pool)
	if won < 2 {
		t.Fatalf("without the lock %d people got in; the race test cannot tell a missing lock, so T-DATA-03 proves nothing", won)
	}
	t.Logf("without the lock %d of 20 got into a call with 1 free place", won)
}
