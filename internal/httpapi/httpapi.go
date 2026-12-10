// Package httpapi holds what every JSON endpoint of the control API shares: the error format, body
// limit and per-address rate limit, so accounts and invites answer in the same way.
package httpapi

import (
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const MaxBody = 16 << 10

// Limiter allows each key a fixed number of requests per window. It protects the CPU and slows online
// guessing; it does nothing against someone who has stolen the database.
type Limiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	start  time.Time
	count  map[string]int
}

func NewLimiter(max int, window time.Duration) *Limiter {
	return &Limiter{max: max, window: window, count: map[string]int{}}
}

func (l *Limiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now := time.Now(); now.Sub(l.start) >= l.window {
		l.start = now
		clear(l.count)
	}
	l.count[key]++
	return l.count[key] <= l.max
}

// clientIP is who a request is limited by. A proxy on this machine appends the real address to
// X-Forwarded-For; only that last entry is believed, because a caller can write the header too.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		forwarded := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		if client := net.ParseIP(strings.TrimSpace(forwarded[len(forwarded)-1])); client != nil {
			return client.String()
		}
	}
	return host
}

// Limited answers 429 once the caller's address has used up the limiter.
func Limited(l *Limiter, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !l.Allow(clientIP(r)) {
			Fail(w, http.StatusTooManyRequests, "rate_limited", "too many attempts, wait a minute")
			return
		}
		next(w, r)
	}
}

// Read decodes a JSON body of at most MaxBody bytes, or answers 400 and returns false.
func Read(w http.ResponseWriter, r *http.Request, into any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxBody)).Decode(into); err != nil {
		Fail(w, http.StatusBadRequest, "bad_request", "body must be a JSON object under 16 KB")
		return false
	}
	return true
}

// Write sends a JSON reply that no cache may keep: replies can hold tokens and private lists.
func Write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func Fail(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": code, "message": message})
}
