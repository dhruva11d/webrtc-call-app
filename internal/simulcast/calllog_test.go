package simulcast

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"call-app/internal/roomauth"
)

func TestCallLogWritesCSVAndRefusesWrongTokenOrName(t *testing.T) {
	auth, err := roomauth.New("0123456789abcdef-test-secret")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	h := CallLogHandler(auth, dir)
	post := func(query, body string) int {
		w := httptest.NewRecorder()
		h(w, httptest.NewRequest(http.MethodPost, "/call-log?"+query, strings.NewReader(body)))
		return w.Code
	}
	good := auth.CallToken("demo", "alice", time.Hour)
	rows := `[{"t":1,"kind":"event","msg":"hello, \"world\"\nline2","net":"wlan0"},{"t":2,"kind":"sample","rx_fps":29.7,"rx_kbps":1200,"tx_fps":24,"tx_limit":"bandwidth"}]`

	if c := post("room=demo&user=alice&case=wifi&token="+good, rows); c != http.StatusNoContent {
		t.Fatalf("valid post: %d", c)
	}
	if c := post("room=demo&user=bob&case=wifi&token="+good, rows); c != http.StatusUnauthorized {
		t.Fatalf("another user's log must be refused: %d", c)
	}
	if c := post("room=demo&user=alice&case=../x&token="+good, rows); c != http.StatusBadRequest {
		t.Fatalf("path characters in case must be refused: %d", c)
	}
	if c := post("room=demo&user=alice&case=wifi&token="+good, "not json"); c != http.StatusBadRequest {
		t.Fatalf("bad body: %d", c)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*-wifi-demo-alice.csv"))
	if len(files) != 1 {
		t.Fatalf("expected one csv, got %v", files)
	}
	b, _ := os.ReadFile(files[0])
	text := string(b)
	if !strings.HasPrefix(text, "server_time,room,user,case,client_ms,kind,msg,") || !strings.Contains(text, "29.7,1200.0") || !strings.Contains(text, "24.0,bandwidth") {
		t.Fatalf("unexpected csv:\n%s", text)
	}
	if !strings.Contains(text, `"hello, ""world""`) {
		t.Fatalf("quotes and newlines must stay inside one cell:\n%s", text)
	}
}
