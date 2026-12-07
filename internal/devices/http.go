package devices

import (
	"errors"
	"log"
	"net/http"
	"time"

	"call-app/internal/auth"
	"call-app/internal/httpapi"
)

// Routes adds PUT /v1/devices/current to mux.
func Routes(mux *http.ServeMux, s *Service, require func(func(http.ResponseWriter, *http.Request, auth.Identity)) http.HandlerFunc) {
	limit := httpapi.NewLimiter(30, time.Minute)
	mux.HandleFunc("PUT /v1/devices/current", httpapi.Limited(limit, require(func(w http.ResponseWriter, r *http.Request, id auth.Identity) {
		var in struct {
			PushToken  string `json:"push_token"`
			AppVersion string `json:"app_version"`
		}
		if !httpapi.Read(w, r, &in) {
			return
		}
		switch err := s.Register(r.Context(), id.UserID, in.PushToken, in.AppVersion); {
		case errors.Is(err, ErrInvalid):
			httpapi.Fail(w, http.StatusBadRequest, "invalid_device", err.Error())
		case err != nil:
			// The token is a credential for waking a phone: it is never logged, only the failure.
			log.Printf("devices: internal error: %v", err)
			httpapi.Fail(w, http.StatusInternalServerError, "internal", "something went wrong")
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})))
}
