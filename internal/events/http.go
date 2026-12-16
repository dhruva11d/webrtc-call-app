package events

import (
	"errors"
	"log"
	"net/http"

	"call-app/internal/auth"
	"call-app/internal/calls"
	"call-app/internal/httpapi"
)

// Routes adds GET /v1/events (the socket) and GET /v1/calls/{call_id} (PROTOCOL.md sections 2 and 3).
// The socket authenticates with its first message, so only the HTTP endpoint uses require.
func Routes(mux *http.ServeMux, s *Server, require func(func(http.ResponseWriter, *http.Request, auth.Identity)) http.HandlerFunc) {
	mux.Handle("GET /v1/events", s)
	mux.HandleFunc("GET /v1/calls/{call_id}", require(func(w http.ResponseWriter, r *http.Request, id auth.Identity) {
		if s.GroupCalls {
			if k, err := s.Calls.KindFor(r.Context(), r.PathValue("call_id"), id.UserID); err == nil && k == "group" {
				snap, err := s.Calls.Snapshot(r.Context(), r.PathValue("call_id"), id.UserID)
				if err != nil {
					log.Printf("events: get group call failed: %v", err)
					httpapi.Fail(w, http.StatusInternalServerError, "internal", "something went wrong")
					return
				}
				httpapi.Write(w, http.StatusOK, withDevices(snapshotMsg(snap, "call.participants"), s.Hub.Device))
				return
			}
		}
		v, err := s.Calls.Get(r.Context(), r.PathValue("call_id"), id.UserID)
		switch {
		case errors.Is(err, calls.ErrNotFound):
			httpapi.Fail(w, http.StatusNotFound, "not_found", "no such call")
		case err != nil:
			log.Printf("events: get call failed: %v", err)
			httpapi.Fail(w, http.StatusInternalServerError, "internal", "something went wrong")
		default:
			httpapi.Write(w, http.StatusOK, viewJSON(v))
		}
	}))
}
