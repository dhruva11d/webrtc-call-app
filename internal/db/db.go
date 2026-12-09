// Package db opens the Postgres pool and applies the versioned schema migrations.
package db

import (
	"bufio"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var embedded embed.FS

// Migrations returns the schema files built into the binary.
func Migrations() fs.FS {
	sub, err := fs.Sub(embedded, "migrations")
	if err != nil {
		panic(err)
	}
	return sub
}

const urlKey = "CALL_DATABASE_URL"

var ErrNoURL = errors.New("no database configured: set " + urlKey + " or run db\\up.ps1")

// URL returns CALL_DATABASE_URL. The value holds a password: never log it.
func URL() (string, error) {
	v, err := Setting(urlKey)
	if errors.Is(err, errNotSet) {
		return "", ErrNoURL
	}
	return v, err
}

var errNotSet = errors.New("setting not found: set it in the environment or run db\\up.ps1")

// Setting reads a value from the environment, else from db/.env in this directory or a parent.
func Setting(key string) (string, error) {
	if v := os.Getenv(key); v != "" {
		return v, nil
	}
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		f, err := os.Open(filepath.Join(dir, "db", ".env"))
		if err == nil {
			defer f.Close()
			s := bufio.NewScanner(f)
			for s.Scan() {
				if k, v, ok := strings.Cut(strings.TrimSpace(s.Text()), "="); ok && k == key {
					return v, nil
				}
			}
			return "", fmt.Errorf("%s: %w", key, errNotSet)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("%s: %w", key, errNotSet)
		}
		dir = parent
	}
}

// FilePath finds db/<name> in this directory or a parent, for files that are too big for the environment,
// such as the Firebase key.
func FilePath(name string) (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		p := filepath.Join(dir, "db", name)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("db/%s not found", name)
		}
		dir = parent
	}
}

// Open returns a pool that has proved it can reach the server.
func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("database settings: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("cannot reach the database (is Docker running? try db\\up.ps1): %w", err)
	}
	return pool, nil
}

// An arbitrary constant: every process that migrates this database takes the same lock.
const migrationLock = 727274

// Migrate applies, in name order, every file that has not been applied yet and returns their names.
// A file that was changed after it was applied is an error: write a new migration instead.
func Migrate(ctx context.Context, pool *pgxpool.Pool, files fs.FS) ([]string, error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", migrationLock); err != nil {
		return nil, err
	}
	defer conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", migrationLock)

	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version text PRIMARY KEY, checksum text NOT NULL, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return nil, err
	}

	names, err := fs.Glob(files, "*.sql")
	if err != nil {
		return nil, err
	}
	sort.Strings(names)

	var applied []string
	for _, name := range names {
		body, err := fs.ReadFile(files, name)
		if err != nil {
			return applied, err
		}
		// Git on Windows may rewrite line endings; that must not count as an edit.
		sql := strings.ReplaceAll(string(body), "\r\n", "\n")
		sum := sha256.Sum256([]byte(sql))
		checksum := hex.EncodeToString(sum[:])

		var known string
		err = conn.QueryRow(ctx, "SELECT checksum FROM schema_migrations WHERE version = $1", name).Scan(&known)
		switch {
		case err == nil && known == checksum:
			continue
		case err == nil:
			return applied, fmt.Errorf("migration %s was edited after it was applied: add a new migration instead", name)
		case !errors.Is(err, pgx.ErrNoRows):
			return applied, err
		}

		// One transaction per file: a failing migration leaves nothing half done.
		err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, sql); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "INSERT INTO schema_migrations (version, checksum) VALUES ($1, $2)", name, checksum)
			return err
		})
		if err != nil {
			return applied, fmt.Errorf("migration %s: %w", name, err)
		}
		applied = append(applied, name)
	}
	return applied, nil
}
