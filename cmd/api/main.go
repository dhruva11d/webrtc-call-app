// Command api is the call server: accounts, invites, calls over a WebSocket, and the media server (SFU)
// in the same process, so that the SFU can tell the call service at once when a person's media stops.
// Without SFU_ROOM_SECRET it serves no media at all, because an SFU with no secret accepts anyone.
package main

import (
	"context"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"call-app/internal/auth"
	"call-app/internal/calls"
	"call-app/internal/db"
	"call-app/internal/devices"
	"call-app/internal/e2eekeys"
	"call-app/internal/events"
	"call-app/internal/invites"
	"call-app/internal/push"
)

// ringer pushes to closed apps when db/firebase-key.json exists; without it only phones with the app open ring.
func ringer(tokens push.Tokens) events.Pusher {
	path, err := db.FilePath("firebase-key.json")
	if err != nil {
		log.Print("api: no db/firebase-key.json: a call rings only phones that have the app open")
		return nil
	}
	key, err := os.ReadFile(path)
	if err != nil {
		log.Fatalf("api: cannot read the Firebase key: %v", err)
	}
	sender, err := push.NewFCM(key)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("api: push to closed apps through Firebase project %s", sender.Project)
	return &push.Ringer{Tokens: tokens, Sender: sender}
}

// envInt reads a whole number from the environment; anything else, or nothing, is 0.
func envInt(name string) int {
	n, _ := strconv.Atoi(os.Getenv(name))
	return max(n, 0)
}

func main() {
	addr := flag.String("addr", "127.0.0.1:8099", "HTTP address of the control API")
	sfuURL := flag.String("sfu-url", "", "address phones use to reach the media server (default: http://ADDR; use the tailnet address for real phones)")
	udpPort := flag.Int("udp-port", 0, "fixed UDP port for all media (0 = random ports)")
	publicIP := flag.String("public-ip", "", "public IP phones should send media to, when behind NAT")
	viewerPorts := flag.String("viewer-udp-ports", "", "UDP port range for viewers, for example 50001-50100")
	logDir := flag.String("log-dir", "calllogs", "directory where phones upload call logs")
	webOrigins := flag.String("web-origins", os.Getenv("WEB_ORIGINS"), "comma-separated web pages, besides this server's own address, that may open the events socket, for example https://calls.vercel.app")
	groupCalls := flag.Bool("group-calls", os.Getenv("GROUP_CALLS") == "on", "turn group calls on (env GROUP_CALLS=on); off, the server answers like before and hello.ok lists no group capability")
	groupMin := flag.String("group-min-app-version", os.Getenv("GROUP_MIN_APP_VERSION"), "oldest registered app version that may be invited into a group call, for example 1.4.0+12; empty means no check")
	e2ee := flag.Bool("e2ee", os.Getenv("E2EE_CALLS") == "on", "encrypt new calls end to end when everyone in them can (env E2EE_CALLS=on)")
	publicWeb := flag.String("public-web-url", os.Getenv("PUBLIC_WEB_URL"), "address of the web app, used to write join links, for example https://calls.vercel.app")
	maxPeople := flag.Int("max-people", envInt("ADMISSION_MAX_PEOPLE"), "most people who may be in calls at once, ringing ones included; 0 means no cap (env ADMISSION_MAX_PEOPLE)")
	tcpPort := flag.Int("tcp-media-port", envInt("TCP_MEDIA_PORT"), "also serve media on this TCP port, for networks that block UDP; open it in both firewalls; 0 is off (env TCP_MEDIA_PORT)")
	maxTCP := flag.Int("max-tcp-peers", envInt("MAX_TCP_PEERS"), "most people on the TCP media port at once; 0 means 10 (env MAX_TCP_PEERS)")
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
	deviceService := devices.NewService(pool)
	devices.Routes(mux, deviceService, service.Require)
	e2eekeys.Routes(mux, e2eekeys.NewService(pool), service.Require)
	store, hub := calls.NewStore(pool), events.NewHub()
	store.MaxPeople = *maxPeople
	callEvents := events.NewServer(service, store, hub)
	callEvents.GroupCalls, callEvents.GroupMinAppVersion = *groupCalls, *groupMin
	callEvents.E2EE = *e2ee
	if *e2ee {
		log.Print("api: new calls are end-to-end encrypted when everyone in them can")
	}
	callEvents.LinkKey, callEvents.PublicWebURL = calls.NewLinkKey([]byte(key)), *publicWeb
	if *groupCalls {
		log.Printf("api: group calls are on (people cap %d, oldest app %q)", *maxPeople, *groupMin)
	}
	callEvents.Push = ringer(deviceService)
	for _, o := range strings.Split(*webOrigins, ",") {
		if o = strings.TrimSpace(o); o != "" {
			callEvents.WebOrigins = append(callEvents.WebOrigins, strings.TrimRight(o, "/"))
			log.Printf("api: web page %s may open the events socket", o)
		}
	}
	stop, release := signal.NotifyContext(context.Background(), os.Interrupt)
	defer release()
	var rooms events.RoomCloser
	if secret, err := db.Setting("SFU_ROOM_SECRET"); err != nil {
		log.Print("api: SFU_ROOM_SECRET is not set (run db/up.ps1): no media server, and accepted calls carry no tickets")
	} else {
		url := *sfuURL
		if url == "" {
			url = "http://" + *addr
		}
		var err error
		rooms, err = events.MountMedia(mux, callEvents, events.MediaOptions{Secret: secret, SFUURL: url,
			UDPPort: *udpPort, PublicIP: *publicIP, ViewerPorts: *viewerPorts, LogDir: *logDir,
			TCPPort: *tcpPort, MaxTCP: *maxTCP}, stop)
		if err != nil {
			log.Fatal(err)
		}
	}
	events.Routes(mux, callEvents, service.Require)

	// The address is taken before calls are touched: a second server started by mistake stops here.
	listener, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	if rooms != nil {
		n, err := store.RecoverAfterRestart(ctx)
		if err != nil {
			log.Fatal(err)
		}
		if n > 0 {
			log.Printf("api: %d call(s) were running when the server stopped: phones must join again", n)
		}
	}

	// The sweeper has its own context: the startup one ends after a minute.
	go (&events.Sweeper{Calls: store, Notify: hub, Rooms: rooms, Push: callEvents.Push}).Run(stop)

	server := &http.Server{
		Addr:              *addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
	}
	go func() {
		<-stop.Done()
		shutdown, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		server.Shutdown(shutdown)
	}()
	log.Printf("api: listening on http://%s", *addr)
	if err := server.Serve(listener); err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
