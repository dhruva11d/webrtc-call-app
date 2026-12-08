package main

import (
	"flag"
	"log"
	"net/http"
	"os"

	"call-app/internal/bwe"
	"call-app/internal/roomauth"
	"call-app/internal/rtc"
	"call-app/internal/simulcast"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8090", "HTTP address (pages and signaling)")
	web := flag.String("web", "web", "directory with the browser pages")
	udpPort := flag.Int("udp-port", 0, "fixed UDP port for all media (0 = random ports); open this port in the firewall")
	publicIP := flag.String("public-ip", "", "public IP browsers should send media to (needed on a cloud VM behind NAT)")
	viewerPorts := flag.String("viewer-udp-ports", "", "UDP port range for viewers, for example 50001-50100 (one port per viewer); empty = any free port")
	capacity := flag.Int("room-capacity", 0, "most different publishers in one room (0 = no limit, for lab rooms; calls use 2)")
	logDir := flag.String("log-dir", "calllogs", "directory where phones upload call logs as CSV files")
	flag.Parse()
	if err := bwe.SetViewerPorts(*viewerPorts); err != nil {
		log.Fatal(err)
	}
	bwe.PublicIP = *publicIP
	simulcast.SetRoomCapacity(*capacity)
	if *capacity > 0 {
		log.Printf("media: at most %d publishers per room", *capacity)
	}

	auth, err := roomauth.New(os.Getenv("SFU_ROOM_SECRET"))
	if err != nil {
		log.Fatal(err)
	}
	if auth == nil {
		log.Print("SFU_ROOM_SECRET is not set: simulcast rooms are open, anyone who can reach this port can publish and watch")
	}

	mux := http.NewServeMux()
	files := http.FileServer(http.Dir(*web))
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		files.ServeHTTP(w, r)
	}))

	api := rtc.NewAPI(rtc.Options{UDPPort: *udpPort, PublicIP: *publicIP})
	simulcast.Routes(mux, api, auth, *logDir, true)
	log.Printf("call-app: open http://%s/simulcast-grid.html?room=demo", *addr)
	log.Fatal(http.ListenAndServe(*addr, mux))
}
