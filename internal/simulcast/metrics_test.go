package simulcast

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"call-app/internal/roomauth"
)

var sampleLine = regexp.MustCompile(`^[a-z_]+(\{[^}]*\})? -?[0-9.e+-]+$`)

func metricsFixture(t *testing.T) *roomSet {
	t.Helper()
	rs := newRooms()
	r := rs.get("demo", "alice")
	fl := &simLayer{}
	fl.received.Store(1000)
	fl.lost.Store(7)
	r.setLayer("f", fl)
	r.recordRate("f", 1500)
	r.keyframes[kfSuppressed].Add(9)
	r.keyframes[kfViewerPLI].Add(3)
	sub := &simSub{id: "0123456789abcdef0123456789abcdef", room: "demo", reg: r}
	sub.series = []seriesPoint{{T: 1, Est: 2000, Send: 1500, Layer: "f", Policy: "bwe", Cap: 800, RttMs: 42.5}}
	r.subs[sub.id] = sub
	return rs
}

func TestCollectExposesPublisherViewerAndKeyframeSeries(t *testing.T) {
	out := metricsFixture(t).collect().String()
	for _, want := range []string{
		`sfu_publisher_layer_kbps{room="demo",user="alice",layer="f"} 1500`,
		`sfu_viewers{room="demo",user="alice"} 1`,
		`sfu_keyframe_requests_total{room="demo",user="alice",reason="viewer_pli"} 3`,
		`sfu_viewer_estimate_kbps{room="demo",user="alice",viewer="01234567"} 2000`,
		`sfu_viewer_send_kbps{room="demo",user="alice",viewer="01234567"} 1500`,
		`sfu_viewer_rtt_ms{room="demo",user="alice",viewer="01234567"} 42.5`,
		`sfu_viewer_cap_kbps{room="demo",user="alice",viewer="01234567"} 800`,
		`sfu_viewer_layer{room="demo",user="alice",viewer="01234567",layer="f",policy="bwe"} 1`,
		`sfu_publisher_received_packets_total{room="demo",user="alice",layer="f"} 1000`,
		`sfu_publisher_lost_packets_total{room="demo",user="alice",layer="f"} 7`,
		`sfu_publisher_rtt_ms{room="demo",user="alice"} 0`,
		`sfu_keyframe_requests_total{room="demo",user="alice",reason="viewer_pli_suppressed"} 9`,
		`sfu_publishers_live 1`,
		`sfu_viewers_total 1`,
	} {
		if !strings.Contains(out, want+"\n") {
			t.Errorf("missing series %s\n%s", want, out)
		}
	}
	if strings.Contains(out, "0123456789abcdef0123456789abcdef") {
		t.Fatal("the full secret viewer id must never appear in metrics")
	}
}

func TestExpositionIsWellFormedAndGroupsEachFamilyOnce(t *testing.T) {
	out := metricsFixture(t).collect().String()
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		switch {
		case strings.HasPrefix(line, "# TYPE "):
			name := strings.Fields(line)[2]
			if seen[name] {
				t.Errorf("family %s declared twice", name)
			}
			seen[name] = true
		case strings.HasPrefix(line, "# HELP "):
		case !sampleLine.MatchString(line):
			t.Errorf("not a valid sample line: %q", line)
		}
	}
}

func TestLabelValuesAreEscaped(t *testing.T) {
	e := newExposition()
	e.add("x", "h", "gauge", 1, "k", "a\"b\\c\nd")
	if got := e.String(); !strings.Contains(got, `x{k="a\"b\\c\nd"} 1`) {
		t.Fatalf("label not escaped: %q", got)
	}
}

func TestMetricsNeedAMetricsTokenWhenASecretIsSet(t *testing.T) {
	a, err := roomauth.New("0123456789abcdef-test-secret")
	if err != nil {
		t.Fatal(err)
	}
	h := MetricsHandler(a)
	denied := []string{"", "?token=bad", "?token=" + a.Sign(roomauth.RoleSubscribe, "*", "", time.Hour), "?token=" + a.Sign(roomauth.RoleMetrics, "demo", "", time.Hour)}
	for _, q := range denied {
		w := httptest.NewRecorder()
		h(w, httptest.NewRequest(http.MethodGet, "/metrics"+q, nil))
		if w.Code != http.StatusUnauthorized {
			t.Errorf("query %q: want 401, got %d", q, w.Code)
		}
	}
	good := a.Sign(roomauth.RoleMetrics, "*", "", time.Hour)
	for name, req := range map[string]*http.Request{
		"query": httptest.NewRequest(http.MethodGet, "/metrics?token="+good, nil),
		"bearer": func() *http.Request {
			r := httptest.NewRequest(http.MethodGet, "/metrics", nil)
			r.Header.Set("Authorization", "Bearer "+good)
			return r
		}(),
	} {
		w := httptest.NewRecorder()
		h(w, req)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "sfu_goroutines") {
			t.Errorf("%s: want 200 with metrics, got %d", name, w.Code)
		}
	}
	open := httptest.NewRecorder()
	MetricsHandler(nil)(open, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if open.Code != http.StatusOK {
		t.Fatalf("open mode must serve metrics, got %d", open.Code)
	}
}
