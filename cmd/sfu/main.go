package main

import (
	"flag"
	"fmt"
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
	logDir := flag.String("log-dir", "calllogs", "directory where phones upload call logs as CSV files")
	flag.Parse()
	if *viewerPorts != "" {
		if _, err := fmt.Sscanf(*viewerPorts, "%d-%d", &bwe.PortMin, &bwe.PortMax); err != nil || bwe.PortMin < 1 || bwe.PortMax < bwe.PortMin || bwe.PortMax > 65535 {
			log.Fatalf("-viewer-udp-ports %q must look like 50001-50100", *viewerPorts)
		}
		log.Printf("media: viewers use udp ports %d-%d (up to %d viewers at once)", bwe.PortMin, bwe.PortMax, bwe.PortMax-bwe.PortMin+1)
	}
	bwe.PublicIP = *publicIP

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
	mux.HandleFunc("/simulcast", simulcast.PublishHandler(api, auth))
	mux.HandleFunc("/simulcast-sub", simulcast.SubscribeHandler(auth))
	mux.HandleFunc("/simulcast-select", simulcast.SelectHandler(auth))
	mux.HandleFunc("/simulcast-impair", simulcast.ImpairHandler(auth))
	mux.HandleFunc("/simulcast-sub-stats", simulcast.StatsHandler(auth))
	mux.HandleFunc("/simulcast-sub-series", simulcast.SeriesHandler(auth))
	mux.HandleFunc("/simulcast-room", simulcast.RoomHandler(auth))
	mux.HandleFunc("/call-log", simulcast.CallLogHandler(auth, *logDir))
	mux.HandleFunc("/metrics", simulcast.MetricsHandler(auth))
	log.Printf("call-app: open http://%s/simulcast-grid.html?room=demo", *addr)
	log.Fatal(http.ListenAndServe(*addr, mux))
}
