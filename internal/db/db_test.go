package db_test

import (
	"context"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"call-app/internal/db"
	"call-app/internal/db/dbtest"
)

func files(sql string) fstest.MapFS {
	return fstest.MapFS{"0001_a.sql": &fstest.MapFile{Data: []byte(sql)}}
}

func TestTheSecondRunAppliesNothingAndIsNotAnError(t *testing.T) {
	pool := dbtest.Empty(t)
	ctx := context.Background()
	first, err := db.Migrate(ctx, pool, db.Migrations())
	if err != nil || len(first) == 0 {
		t.Fatalf("first run: %v %v", first, err)
	}
	second, err := db.Migrate(ctx, pool, db.Migrations())
	if err != nil || len(second) != 0 {
		t.Fatalf("second run must do nothing: %v %v", second, err)
	}
}

func TestEditingAnAppliedMigrationIsRefused(t *testing.T) {
	pool := dbtest.Empty(t)
	ctx := context.Background()
	if _, err := db.Migrate(ctx, pool, files("CREATE TABLE t (a int);")); err != nil {
		t.Fatal(err)
	}
	// IF NOT EXISTS would silently accept this and leave column b missing.
	_, err := db.Migrate(ctx, pool, files("CREATE TABLE IF NOT EXISTS t (a int, b int);"))
	if err == nil || !strings.Contains(err.Error(), "edited") {
		t.Fatalf("want an 'edited' error, got %v", err)
	}
}

func TestWindowsLineEndingsAreNotAnEdit(t *testing.T) {
	pool := dbtest.Empty(t)
	ctx := context.Background()
	if _, err := db.Migrate(ctx, pool, files("CREATE TABLE t (\n a int\n);")); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Migrate(ctx, pool, files("CREATE TABLE t (\r\n a int\r\n);")); err != nil {
		t.Fatal(err)
	}
}

func TestAFailingMigrationLeavesNothingBehind(t *testing.T) {
	pool := dbtest.Empty(t)
	ctx := context.Background()
	if _, err := db.Migrate(ctx, pool, files("CREATE TABLE half (a int); SELECT no_such_function();")); err == nil {
		t.Fatal("want an error")
	}
	var exists bool
	var recorded int
	if err := pool.QueryRow(ctx, "SELECT to_regclass('half') IS NOT NULL").Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM schema_migrations").Scan(&recorded); err != nil {
		t.Fatal(err)
	}
	if exists || recorded != 0 {
		t.Fatalf("table left behind: %v, recorded: %d", exists, recorded)
	}
}

func TestServersStartingTogetherApplyEachMigrationOnce(t *testing.T) {
	pool := dbtest.Empty(t)
	type result struct {
		n   int
		err error
	}
	results := make(chan result, 4)
	for range 4 {
		go func() {
			applied, err := db.Migrate(context.Background(), pool, db.Migrations())
			results <- result{len(applied), err}
		}()
	}
	total := 0
	for range 4 {
		r := <-results
		if r.err != nil {
			t.Fatal(r.err)
		}
		total += r.n
	}
	files, err := fs.Glob(db.Migrations(), "*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("no migration files found: %v", err)
	}
	if total != len(files) {
		t.Fatalf("want each of the %d migrations applied exactly once, got %d applications", len(files), total)
	}
}

func TestTheSchemaRefusesImpossibleRows(t *testing.T) {
	pool := dbtest.Migrated(t)
	ctx := context.Background()
	var a, b string
	for name, dst := range map[string]*string{"first": &a, "second": &b} {
		if err := pool.QueryRow(ctx, "INSERT INTO users (username, display_name, password_hash) VALUES ($1,$1,'x') RETURNING id", name).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	low, high := min(a, b), max(a, b)
	if _, err := pool.Exec(ctx, "INSERT INTO connections (user_low, user_high) VALUES ($1,$2)", low, high); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO invites (owner_id, code_hash) VALUES ($1,'\\x01')", a); err != nil {
		t.Fatal(err)
	}
	for what, q := range map[string]struct {
		sql  string
		args []any
	}{
		"the same connection reversed":    {"INSERT INTO connections (user_low, user_high) VALUES ($1,$2)", []any{high, low}},
		"a second live invite code":       {"INSERT INTO invites (owner_id, code_hash) VALUES ($1,'\\x02')", []any{a}},
		"an ended call with no reason":    {"INSERT INTO calls (initiator_id, state, ended_at) VALUES ($1,'ended',now())", []any{a}},
		"a ringing call with no deadline": {"INSERT INTO calls (initiator_id, state) VALUES ($1,'ringing')", []any{a}},
		"an invalid username":             {"INSERT INTO users (username, display_name, password_hash) VALUES ('No Spaces','x','x')", nil},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err == nil {
			t.Errorf("the database accepted %s", what)
		}
	}
}
