// Package dbtest gives each test its own empty database on the real Postgres server.
package dbtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"call-app/internal/db"
)

// Empty returns a pool on a new database with no tables. It is dropped when the test ends.
// With no database configured the test is skipped; configured but unreachable is a failure.
func Empty(t testing.TB) *pgxpool.Pool {
	t.Helper()
	base, err := db.URL()
	if errors.Is(err, db.ErrNoURL) {
		t.Skip("SKIPPED, nothing was tested: " + err.Error())
	}
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatalf("cannot reach the test database (is Docker running? run db\\up.ps1): %v", err)
	}
	defer admin.Close(ctx)

	b := make([]byte, 8)
	rand.Read(b)
	name := "calltest_" + hex.EncodeToString(b)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}

	u, err := url.Parse(base)
	if err != nil {
		t.Fatal("CALL_DATABASE_URL must be a postgres:// URL")
	}
	u.Path = "/" + name
	pool, err := db.Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		c, err := pgx.Connect(ctx, base)
		if err != nil {
			t.Logf("could not drop %s: %v", name, err)
			return
		}
		defer c.Close(ctx)
		if _, err := c.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			t.Logf("could not drop %s: %v", name, err)
		}
	})
	return pool
}

// Migrated returns an empty database with the current schema applied.
func Migrated(t testing.TB) *pgxpool.Pool {
	t.Helper()
	pool := Empty(t)
	if _, err := db.Migrate(context.Background(), pool, db.Migrations()); err != nil {
		t.Fatal(err)
	}
	return pool
}
