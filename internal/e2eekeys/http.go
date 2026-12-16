package e2eekeys

import (
	"errors"
	"log"
	"net/http"
	"time"

	"call-app/internal/auth"
	"call-app/internal/httpapi"
)

// Routes adds PUT and GET /v1/e2ee/keys (docs/group-call/06 section 11).
func Routes(mux *http.ServeMux, s *Service, require func(func(http.ResponseWriter, *http.Request, auth.Identity)) http.HandlerFunc) {
	perAddress := httpapi.NewLimiter(120, time.Minute)
	writes := httpapi.NewLimiter(30, time.Hour)
	reads := httpapi.NewLimiter(60, time.Minute)

	mux.HandleFunc("PUT /v1/e2ee/keys", httpapi.Limited(perAddress, require(func(w http.ResponseWriter, r *http.Request, id auth.Identity) {
		var in Key
		if !httpapi.Read(w, r, &in) {
			return
		}
		if !writes.Allow(id.UserID) {
			httpapi.Fail(w, http.StatusTooManyRequests, "rate_limited", "too many requests")
			return
		}
		switch err := s.Register(r.Context(), id.UserID, in); {
		case errors.Is(err, ErrInvalid):
			httpapi.Fail(w, http.StatusBadRequest, "bad_request", err.Error())
		case errors.Is(err, ErrTaken):
			httpapi.Fail(w, http.StatusConflict, "device_taken", err.Error())
		case err != nil:
			log.Printf("e2eekeys: register failed: %v", err)
			httpapi.Fail(w, http.StatusInternalServerError, "internal", "something went wrong")
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})))

	mux.HandleFunc("GET /v1/e2ee/keys", httpapi.Limited(perAddress, require(func(w http.ResponseWriter, r *http.Request, id auth.Identity) {
		if !reads.Allow(id.UserID) {
			httpapi.Fail(w, http.StatusTooManyRequests, "rate_limited", "too many requests")
			return
		}
		userID := r.URL.Query().Get("user_id")
		if userID == "" {
			userID = id.UserID
		}
		keys, err := s.For(r.Context(), id.UserID, userID)
		switch {
		case errors.Is(err, ErrNotFound):
			httpapi.Fail(w, http.StatusNotFound, "not_found", "no such person")
		case err != nil:
			log.Printf("e2eekeys: read failed: %v", err)
			httpapi.Fail(w, http.StatusInternalServerError, "internal", "something went wrong")
		default:
			httpapi.Write(w, http.StatusOK, struct {
				Keys []Key `json:"keys"`
			}{keys})
		}
	})))
}
