// Command resetpw sets a new password for one user and ends all their logins. The new password is
// read from CALL_NEW_PASSWORD, never from an argument, so it is not left in a command history; use
// deploy\resetpw.ps1, which asks for it without showing it.
//
// validate:allow M10 the messages name the password but never print its value
package main

import (
	"context"
	"errors"
	"log"
	"os"
	"strings"
	"time"

	"call-app/internal/auth"
	"call-app/internal/db"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: resetpw USERNAME   (the new password is read from CALL_NEW_PASSWORD)")
	}
	username := strings.ToLower(strings.TrimSpace(os.Args[1]))
	password := os.Getenv("CALL_NEW_PASSWORD")
	if password == "" {
		log.Fatal("CALL_NEW_PASSWORD is not set: run deploy\\resetpw.ps1, which asks for it without showing it")
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	url, err := db.URL()
	if err != nil {
		log.Fatal(err)
	}
	pool, err := db.Open(ctx, url)
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()

	switch err := auth.ResetPassword(ctx, pool, username, password); {
	case errors.Is(err, auth.ErrNoSuchUser):
		log.Fatalf("there is no user named %q", username)
	case err != nil:
		log.Fatal(err)
	}
	log.Printf("password of %q changed; every login of that user has ended", username)
}
