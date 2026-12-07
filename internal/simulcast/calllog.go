package simulcast

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"time"

	"call-app/internal/roomauth"
)

const (
	maxCallLogBody = 64 << 10
	maxCallLogRows = 200
	maxCallLogFile = 20 << 20
)

var callLogName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)

var callLogHeader = []string{"server_time", "room", "user", "case", "client_ms", "kind", "msg", "net", "rx_res", "rx_fps", "rx_kbps", "audio_rx_kbps", "tx_kbps", "rtt_ms", "rx_lost", "tx_fps", "tx_limit"}

// callLogRow is what the phone sends; strings are written as-is by encoding/csv, so they cannot break a row.
type callLogRow struct {
	T       int64   `json:"t"`
	Kind    string  `json:"kind"`
	Msg     string  `json:"msg"`
	Net     string  `json:"net"`
	RxRes   string  `json:"rx_res"`
	RxFps   float64 `json:"rx_fps"`
	RxKbps  float64 `json:"rx_kbps"`
	AuKbps  float64 `json:"audio_rx_kbps"`
	TxKbps  float64 `json:"tx_kbps"`
	RttMs   float64 `json:"rtt_ms"`
	RxLost  int64   `json:"rx_lost"`
	TxFps   float64 `json:"tx_fps"`
	TxLimit string  `json:"tx_limit"`
}

type callLogs struct {
	dir   string
	mu    sync.Mutex
	names map[string]string // room/user/case to the file started for it
}

// CallLogHandler appends a phone's events and measurements to a CSV file per room, user and test case, so
// results never have to be copied by hand. The caller authenticates as the publisher it names.
func CallLogHandler(auth *roomauth.Auth, dir string) http.HandlerFunc {
	l := &callLogs{dir: dir, names: map[string]string{}}
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		room, user, tc := q.Get("room"), q.Get("user"), q.Get("case")
		if tc == "" {
			tc = "none"
		}
		if !callLogName.MatchString(room) || !callLogName.MatchString(user) || !callLogName.MatchString(tc) {
			http.Error(w, "room, user and case need 1-40 letters, digits, - or _", http.StatusBadRequest)
			return
		}
		if !auth.Check(w, r, roomauth.RolePublish, room, user) {
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxCallLogBody))
		if err != nil {
			http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
			return
		}
		var rows []callLogRow
		if err := json.Unmarshal(body, &rows); err != nil || len(rows) > maxCallLogRows {
			http.Error(w, "send a JSON array of at most 200 rows", http.StatusBadRequest)
			return
		}
		if err := l.write(room, user, tc, rows); err != nil {
			http.Error(w, "could not store the log", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (l *callLogs) write(room, user, tc string, rows []callLogRow) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	key := room + "/" + user + "/" + tc
	if err := os.MkdirAll(l.dir, 0o755); err != nil {
		return err
	}
	name, known := l.names[key]
	if !known {
		name = filepath.Join(l.dir, fmt.Sprintf("%s-%s-%s-%s.csv", time.Now().Format("20060102-150405"), tc, room, user))
		l.names[key] = name
	}
	f, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > maxCallLogFile {
		return nil
	}
	cw := csv.NewWriter(f)
	if !known {
		cw.Write(callLogHeader)
	}
	now := time.Now().Format(time.RFC3339Nano)
	for _, r := range rows {
		cw.Write([]string{now, room, user, tc, strconv.FormatInt(r.T, 10), clip(r.Kind, 16), clip(r.Msg, 300), clip(r.Net, 40), clip(r.RxRes, 16),
			ff(r.RxFps), ff(r.RxKbps), ff(r.AuKbps), ff(r.TxKbps), ff(r.RttMs), strconv.FormatInt(r.RxLost, 10), ff(r.TxFps), clip(r.TxLimit, 16)})
	}
	cw.Flush()
	return cw.Error()
}

func ff(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
