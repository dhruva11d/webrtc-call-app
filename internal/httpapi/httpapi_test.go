package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestPeopleBehindOneProxyAreLimitedSeparately(t *testing.T) {
	handler := Limited(NewLimiter(1, time.Minute), func(w http.ResponseWriter, _ *http.Request) {})
	status := func(remote, forwarded string) int {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.RemoteAddr = remote
		if forwarded != "" {
			r.Header.Set("X-Forwarded-For", forwarded)
		}
		w := httptest.NewRecorder()
		handler(w, r)
		return w.Code
	}

	if got := status("127.0.0.1:1000", "203.0.113.1"); got != 200 {
		t.Fatalf("first person: %d", got)
	}
	if got := status("127.0.0.1:1001", "203.0.113.2"); got != 200 {
		t.Fatalf("second person behind the same proxy: %d", got)
	}
	if got := status("127.0.0.1:1002", "198.51.100.9, 203.0.113.1"); got != 429 {
		t.Fatalf("a made-up first entry must not give a fresh limit: %d", got)
	}

	if got := status("192.0.2.7:1000", "203.0.113.3"); got != 200 {
		t.Fatalf("direct caller: %d", got)
	}
	if got := status("192.0.2.7:1001", "203.0.113.4"); got != 429 {
		t.Fatalf("a direct caller must not choose their own address: %d", got)
	}
}
