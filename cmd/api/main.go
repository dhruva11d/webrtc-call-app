// Command api serves the account endpoints. It is a separate process from the media server until
// calls are tied to media (phase P3), so that today's calls keep working without a database.
package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"time"

	"call-app/internal/auth"
	"call-app/internal/db"
	"call-app/internal/devices"
	"call-app/internal/invites"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8099", "HTTP address of the control API")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	url, err := db.URL()
	if err != nil {
		log.Fatal(err)
	}
	key, err := db.Setting("CALL_JWT_SECRET")
	if err != nil {
		log.Fatal(err)
	}
	pool, err := db.Open(ctx, url)
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()
	if _, err := db.Migrate(ctx, pool, db.Migrations()); err != nil {
		log.Fatal(err)
	}
	service, err := auth.NewService(pool, []byte(key))
	if err != nil {
		log.Fatal(err)
	}

	mux := http.NewServeMux()
	auth.Routes(mux, service)
	invites.Routes(mux, invites.NewService(pool), service.Require)
	devices.Routes(mux, devices.NewService(pool), service.Require)

	server := &http.Server{
		Addr:              *addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
	}
	log.Printf("api: listening on http://%s", *addr)
	log.Fatal(server.ListenAndServe())
}
