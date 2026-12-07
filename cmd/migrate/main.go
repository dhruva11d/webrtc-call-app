package main

import (
	"context"
	"log"
	"time"

	"call-app/internal/db"
)

func main() {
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

	applied, err := db.Migrate(ctx, pool, db.Migrations())
	if err != nil {
		log.Fatal(err)
	}
	if len(applied) == 0 {
		log.Print("schema is up to date: nothing to apply")
		return
	}
	for _, name := range applied {
		log.Printf("applied %s", name)
	}
}
