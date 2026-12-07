package auth

import (
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"call-app/internal/httpapi"
)

// Handler serves the account part of PROTOCOL.md section 2.
func Handler(s *Service) http.Handler {
	mux := http.NewServeMux()
	Routes(mux, s)
	return mux
}

// Routes adds the account endpoints to mux.
func Routes(mux *http.ServeMux, s *Service) {
	h := &api{s: s}
	limit := httpapi.NewLimiter(20, time.Minute)
	limited := func(next http.HandlerFunc) http.HandlerFunc { return httpapi.Limited(limit, next) }
	mux.HandleFunc("POST /v1/register", limited(h.register))
	mux.HandleFunc("POST /v1/session", limited(h.login))
	mux.HandleFunc("POST /v1/session/refresh", limited(h.refresh))
	mux.HandleFunc("DELETE /v1/session", s.Require(h.logout))
	mux.HandleFunc("POST /v1/me/password", limited(s.Require(h.password)))
	mux.HandleFunc("DELETE /v1/me", limited(s.Require(h.deleteMe)))
}

type api struct{ s *Service }

// Require runs next only for a signed-in user. It reads the token from the Authorization header only:
// never from the URL, which gets logged.
func (s *Service) Require(next func(http.ResponseWriter, *http.Request, Identity)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			httpapi.Fail(w, http.StatusUnauthorized, "unauthorized", ErrUnauthorized.Error())
			return
		}
		id, err := s.Authenticate(r.Context(), token)
		if errors.Is(err, ErrUnauthorized) {
			httpapi.Fail(w, http.StatusUnauthorized, "unauthorized", ErrUnauthorized.Error())
			return
		}
		if err != nil {
			log.Printf("auth: internal error: %v", err)
			httpapi.Fail(w, http.StatusInternalServerError, "internal", "something went wrong")
			return
		}
		next(w, r, id)
	}
}

func (h *api) register(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Password    string `json:"password"`
	}
	if !httpapi.Read(w, r, &in) {
		return
	}
	out, err := h.s.Register(r.Context(), in.Username, in.DisplayName, in.Password)
	h.session(w, http.StatusCreated, out, err)
}

func (h *api) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !httpapi.Read(w, r, &in) {
		return
	}
	out, err := h.s.Login(r.Context(), in.Username, in.Password)
	h.session(w, http.StatusOK, out, err)
}

func (h *api) refresh(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RefreshToken string `json:"refresh_token"`
	}
	if !httpapi.Read(w, r, &in) {
		return
	}
	out, err := h.s.Refresh(r.Context(), in.RefreshToken)
	h.session(w, http.StatusOK, out, err)
}

func (h *api) logout(w http.ResponseWriter, r *http.Request, id Identity) {
	if err := h.s.Logout(r.Context(), id); err != nil {
		h.error(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *api) password(w http.ResponseWriter, r *http.Request, id Identity) {
	var in struct {
		Current string `json:"current_password"`
		New     string `json:"new_password"`
	}
	if !httpapi.Read(w, r, &in) {
		return
	}
	out, err := h.s.ChangePassword(r.Context(), id, in.Current, in.New)
	h.session(w, http.StatusOK, out, err)
}

func (h *api) deleteMe(w http.ResponseWriter, r *http.Request, id Identity) {
	var in struct {
		Password string `json:"password"`
	}
	if !httpapi.Read(w, r, &in) {
		return
	}
	if err := h.s.DeleteAccount(r.Context(), id, in.Password); err != nil {
		h.error(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *api) session(w http.ResponseWriter, status int, s Session, err error) {
	if err != nil {
		h.error(w, err)
		return
	}
	httpapi.Write(w, status, s)
}

func (h *api) error(w http.ResponseWriter, err error) {
	for _, known := range []struct {
		err    error
		status int
		code   string
	}{
		{ErrInvalidUsername, http.StatusBadRequest, "invalid_username"},
		{ErrInvalidDisplayName, http.StatusBadRequest, "invalid_display_name"},
		{ErrWeakPassword, http.StatusBadRequest, "weak_password"},
		{ErrUsernameTaken, http.StatusConflict, "username_taken"},
		{ErrBadCredentials, http.StatusUnauthorized, "bad_credentials"},
		{ErrInvalidRefresh, http.StatusUnauthorized, "invalid_refresh"},
		{ErrUnauthorized, http.StatusUnauthorized, "unauthorized"},
		{ErrInCall, http.StatusConflict, "in_call"},
	} {
		if errors.Is(err, known.err) {
			httpapi.Fail(w, known.status, known.code, known.err.Error())
			return
		}
	}
	// The detail goes to the server log, never to the caller.
	log.Printf("auth: internal error: %v", err)
	httpapi.Fail(w, http.StatusInternalServerError, "internal", "something went wrong")
}
