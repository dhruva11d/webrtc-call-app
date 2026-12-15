package events

import (
	"net/http/httptest"
	"testing"
)

func TestOnlyTheOwnAddressAndListedPagesMayOpenASocket(t *testing.T) {
	s := NewServer(nil, nil, nil)
	s.WebOrigins = []string{"https://calls.vercel.app"}
	for _, c := range []struct {
		name, origin string
		want         bool
	}{
		{"the phone app sends no origin", "", true},
		{"the server's own page", "https://api.example.org", true},
		{"a listed page", "https://calls.vercel.app", true},
		{"a listed page in other letters", "https://Calls.Vercel.App", true},
		{"a listed host over plain http", "http://calls.vercel.app", false},
		{"another host that starts the same", "https://calls.vercel.app.evil.test", false},
		{"a stranger", "https://evil.test", false},
		{"nonsense", "null", false},
	} {
		r := httptest.NewRequest("GET", "https://api.example.org/v1/events", nil)
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		if got := s.upgrader.CheckOrigin(r); got != c.want {
			t.Errorf("%s (%q): allowed = %v, want %v", c.name, c.origin, got, c.want)
		}
	}
}
