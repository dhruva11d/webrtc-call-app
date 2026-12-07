package auth

import (
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const maxBody = 16 << 10

// limiter allows each address a fixed number of requests per window. It protects the CPU and slows
// online guessing; it does nothing against someone who has stolen the database.
type limiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	start  time.Time
	count  map[string]int
}

func newLimiter(max int, window time.Duration) *limiter {
	return &limiter{max: max, window: window, count: map[string]int{}}
}

func (l *limiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now := time.Now(); now.Sub(l.start) >= l.window {
		l.start = now
		clear(l.count)
	}
	l.count[key]++
	return l.count[key] <= l.max
}

// Handler serves the account part of PROTOCOL.md section 2.
func Handler(s *Service) http.Handler {
	h := &api{s: s, limit: newLimiter(20, time.Minute)}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/register", h.limited(h.register))
	mux.HandleFunc("POST /v1/session", h.limited(h.login))
	mux.HandleFunc("POST /v1/session/refresh", h.limited(h.refresh))
	mux.HandleFunc("DELETE /v1/session", h.signedIn(h.logout))
	mux.HandleFunc("POST /v1/me/password", h.limited(h.signedIn(h.password)))
	return mux
}

type api struct {
	s     *Service
	limit *limiter
}

func (h *api) limited(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			host = r.RemoteAddr
		}
		if !h.limit.allow(host) {
			fail(w, http.StatusTooManyRequests, "rate_limited", "too many attempts, wait a minute")
			return
		}
		next(w, r)
	}
}

// signedIn reads the token from the Authorization header only: never from the URL, which gets logged.
func (h *api) signedIn(next func(http.ResponseWriter, *http.Request, Identity)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			h.error(w, ErrUnauthorized)
			return
		}
		id, err := h.s.Authenticate(r.Context(), token)
		if err != nil {
			h.error(w, err)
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
	if !read(w, r, &in) {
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
	if !read(w, r, &in) {
		return
	}
	out, err := h.s.Login(r.Context(), in.Username, in.Password)
	h.session(w, http.StatusOK, out, err)
}

func (h *api) refresh(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RefreshToken string `json:"refresh_token"`
	}
	if !read(w, r, &in) {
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
	if !read(w, r, &in) {
		return
	}
	out, err := h.s.ChangePassword(r.Context(), id, in.Current, in.New)
	h.session(w, http.StatusOK, out, err)
}

func read(w http.ResponseWriter, r *http.Request, into any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(into); err != nil {
		fail(w, http.StatusBadRequest, "bad_request", "body must be a JSON object under 16 KB")
		return false
	}
	return true
}

func (h *api) session(w http.ResponseWriter, status int, s Session, err error) {
	if err != nil {
		h.error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(s)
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
	} {
		if errors.Is(err, known.err) {
			fail(w, known.status, known.code, known.err.Error())
			return
		}
	}
	// The detail goes to the server log, never to the caller.
	log.Printf("auth: internal error: %v", err)
	fail(w, http.StatusInternalServerError, "internal", "something went wrong")
}

func fail(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": code, "message": message})
}
