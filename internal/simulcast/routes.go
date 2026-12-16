package simulcast

import (
	"net/http"

	"github.com/pion/webrtc/v4"

	"call-app/internal/roomauth"
)

// Routes registers the SFU's HTTP endpoints. A call needs only the first group; lab adds the debugging
// endpoints (impair, stats, series) that the standalone lab server keeps and the call server leaves out.
func Routes(mux *http.ServeMux, api *webrtc.API, auth *roomauth.Auth, logDir string, lab bool) {
	mux.HandleFunc("/simulcast", PublishHandler(api, auth))
	mux.HandleFunc("/simulcast-sub", SubscribeHandler(auth))
	mux.HandleFunc("/simulcast-select", SelectHandler(auth))
	mux.HandleFunc("/simulcast-down", DownHandler(auth))
	mux.HandleFunc("/simulcast-want", WantHandler(auth))
	mux.HandleFunc("/simulcast-room", RoomHandler(auth))
	mux.HandleFunc("/call-log", CallLogHandler(auth, logDir))
	mux.HandleFunc("/metrics", MetricsHandler(auth))
	if lab {
		mux.HandleFunc("/simulcast-impair", ImpairHandler(auth))
		mux.HandleFunc("/simulcast-sub-stats", StatsHandler(auth))
		mux.HandleFunc("/simulcast-sub-series", SeriesHandler(auth))
		mux.HandleFunc("/simulcast-seats", SeatsHandler(auth))
	}
}
