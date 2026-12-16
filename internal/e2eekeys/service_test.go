package e2eekeys

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"errors"
	"fmt"
	"testing"

	"call-app/internal/db/dbtest"
)

func TestKeysAreKeptPerDeviceAndShownOnlyToThoseWhoMayCall(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.Migrated(t)
	s := NewService(pool)
	user := func(name string) (id string) {
		t.Helper()
		if err := pool.QueryRow(ctx, "INSERT INTO users (username, display_name, password_hash) VALUES ($1, $1, 'x') RETURNING id", name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	key := func(n int) Key {
		t.Helper()
		pub := func() []byte {
			k, err := ecdh.P256().GenerateKey(rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			return k.PublicKey().Bytes()
		}
		return Key{DeviceID: fmt.Sprintf("00000000-0000-4000-8000-%012d", n), ECDH: pub(), Sign: pub()}
	}
	a, b, c := user("alpha"), user("bravo"), user("carol")
	if _, err := pool.Exec(ctx, "INSERT INTO connections (user_low, user_high) VALUES (least($1::uuid, $2::uuid), greatest($1::uuid, $2::uuid))", a, b); err != nil {
		t.Fatal(err)
	}

	bad := key(1)
	bad.ECDH = make([]byte, 65) // the right size, not a point on the curve
	for _, k := range []Key{bad, {DeviceID: "nope", ECDH: key(1).ECDH, Sign: key(1).Sign}} {
		if err := s.Register(ctx, a, k); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%v", err)
		}
	}
	for n := 1; n <= Keep+2; n++ {
		if err := s.Register(ctx, a, key(n)); err != nil {
			t.Fatal(err)
		}
	}
	keys, err := s.For(ctx, b, a)
	if err != nil || len(keys) != Keep || keys[0].DeviceID != key(Keep+2).DeviceID {
		t.Fatalf("a connection sees the newest %d: %d, %v", Keep, len(keys), err)
	}
	if _, err := s.For(ctx, c, a); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a stranger: %v", err)
	}
	if err := s.Register(ctx, c, key(Keep+2)); !errors.Is(err, ErrTaken) {
		t.Fatalf("another person's device id: %v", err)
	}
	// replacing the keys of a device keeps one row
	if err := s.Register(ctx, a, key(Keep+2)); err != nil {
		t.Fatal(err)
	}
	if keys, _ := s.For(ctx, a, a); len(keys) != Keep {
		t.Fatalf("%d", len(keys))
	}
	if _, err := pool.Exec(ctx, "DELETE FROM users WHERE id = $1", a); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM device_keys").Scan(&left); err != nil || left != 0 {
		t.Fatalf("deleting the account deletes its keys: %d, %v", left, err)
	}
}
