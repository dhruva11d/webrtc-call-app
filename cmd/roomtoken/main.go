package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"call-app/internal/roomauth"
)

func main() {
	role := flag.String("role", "pub", "pub (publisher), sub (viewer), call (publish as -user and view the room) or metrics (Prometheus scrape)")
	room := flag.String("room", "default", "room name")
	user := flag.String("user", "", "publisher user name (pub only)")
	ttl := flag.Duration("ttl", time.Hour, "token lifetime")
	flag.Parse()

	a, err := roomauth.New(os.Getenv("SFU_ROOM_SECRET"))
	if err != nil || a == nil {
		fmt.Fprintln(os.Stderr, "set SFU_ROOM_SECRET (at least 16 characters) in the environment")
		os.Exit(2)
	}
	if *role != roomauth.RolePublish && *role != roomauth.RoleSubscribe && *role != roomauth.RoleMetrics && *role != "call" {
		fmt.Fprintln(os.Stderr, "role must be pub, sub, call or metrics")
		os.Exit(2)
	}
	if (*role == roomauth.RolePublish || *role == "call") && *user == "" {
		fmt.Fprintln(os.Stderr, "publisher and call tokens need -user")
		os.Exit(2)
	}
	if *role == roomauth.RoleSubscribe {
		*user = ""
	}
	if *role == roomauth.RoleMetrics {
		*room, *user = "*", ""
	}
	if *role == "call" {
		fmt.Println(a.CallToken(*room, *user, *ttl))
		return
	}
	fmt.Println(a.Sign(*role, *room, *user, *ttl))
}
