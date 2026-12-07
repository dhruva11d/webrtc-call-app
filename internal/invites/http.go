package invites

import (
	"errors"
	"log"
	"net/http"
	"time"

	"call-app/internal/auth"
	"call-app/internal/httpapi"
)

// Routes adds the invite and connection endpoints (PROTOCOL.md section 2) to mux. require is
// auth.Service.Require: every one of these endpoints needs a signed-in user.
func Routes(mux *http.ServeMux, s *Service, require func(func(http.ResponseWriter, *http.Request, auth.Identity)) http.HandlerFunc) {
	h := &api{s: s}
	limit := httpapi.NewLimiter(30, time.Minute)
	limited := func(next http.HandlerFunc) http.HandlerFunc { return httpapi.Limited(limit, next) }
	mux.HandleFunc("POST /v1/invite", limited(require(h.create)))
	mux.HandleFunc("POST /v1/invite/redeem", limited(require(h.redeem)))
	mux.HandleFunc("GET /v1/connections", require(h.list))
	mux.HandleFunc("DELETE /v1/connections/{user_id}", limited(require(h.remove)))
}

type api struct{ s *Service }

func (h *api) create(w http.ResponseWriter, r *http.Request, id auth.Identity) {
	code, err := h.s.Create(r.Context(), id.UserID)
	if err != nil {
		h.error(w, err)
		return
	}
	httpapi.Write(w, http.StatusCreated, map[string]string{"code": code})
}

func (h *api) redeem(w http.ResponseWriter, r *http.Request, id auth.Identity) {
	var in struct {
		Code string `json:"code"`
	}
	if !httpapi.Read(w, r, &in) {
		return
	}
	owner, already, err := h.s.Redeem(r.Context(), id.UserID, in.Code)
	if err != nil {
		h.error(w, err)
		return
	}
	httpapi.Write(w, http.StatusOK, map[string]any{"user": owner, "already_connected": already})
}

func (h *api) list(w http.ResponseWriter, r *http.Request, id auth.Identity) {
	people, err := h.s.List(r.Context(), id.UserID)
	if err != nil {
		h.error(w, err)
		return
	}
	httpapi.Write(w, http.StatusOK, people)
}

func (h *api) remove(w http.ResponseWriter, r *http.Request, id auth.Identity) {
	if err := h.s.Remove(r.Context(), id.UserID, r.PathValue("user_id")); err != nil {
		h.error(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *api) error(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidCode):
		httpapi.Fail(w, http.StatusNotFound, "invalid_code", err.Error())
	case errors.Is(err, ErrOwnCode):
		httpapi.Fail(w, http.StatusBadRequest, "own_code", err.Error())
	case errors.Is(err, ErrNotFound):
		httpapi.Fail(w, http.StatusNotFound, "not_found", err.Error())
	default:
		// The detail goes to the server log, never to the caller.
		log.Printf("invites: internal error: %v", err)
		httpapi.Fail(w, http.StatusInternalServerError, "internal", "something went wrong")
	}
}
