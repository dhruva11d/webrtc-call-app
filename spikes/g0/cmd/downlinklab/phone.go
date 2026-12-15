//go:build spike

package main

// Remote control for the phone spikes (G0-e phone half). The test app on the phone polls /phone/next, runs the test it is given and
// posts the result to /phone/report. The lab listens on this PC's loopback only; the phone reaches it through `adb reverse`.

import (
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/pion/rtp/codecs"
)

type phoneHub struct {
	mu      sync.Mutex
	next    json.RawMessage
	reports []json.RawMessage
	marks   []phoneMark
}

// phoneMark is a moment the phone reports just before and after an action (a layer turned off or on), in this PC's clock,
// so it can be compared with the lab's own packet counts and with the viewer page.
type phoneMark struct {
	Name string `json:"name"`
	AtMs int64  `json:"atMs"`
}

func (h *phoneHub) handleMark(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" || len(name) > 64 {
		http.Error(w, "name (up to 64 characters) is required", http.StatusBadRequest)
		return
	}
	h.mu.Lock()
	h.marks = append(h.marks, phoneMark{Name: name, AtMs: time.Now().UnixMilli()})
	if len(h.marks) > 200 {
		h.marks = h.marks[1:]
	}
	h.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (h *phoneHub) handleMarks(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	out := append([]phoneMark{}, h.marks...)
	if r.URL.Query().Get("clear") == "1" {
		h.marks = nil
	}
	h.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(out)
}

func readJSON(w http.ResponseWriter, r *http.Request) (json.RawMessage, bool) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil || !json.Valid(b) {
		http.Error(w, "a JSON body (up to 1 MB) is required", http.StatusBadRequest)
		return nil, false
	}
	return b, true
}

// handleSet stores the one command the phone runs next.
func (h *phoneHub) handleSet(w http.ResponseWriter, r *http.Request) {
	b, ok := readJSON(w, r)
	if !ok {
		return
	}
	h.mu.Lock()
	h.next = b
	h.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// handleNext hands the command to the phone once, then says "wait".
func (h *phoneHub) handleNext(w http.ResponseWriter, _ *http.Request) {
	h.mu.Lock()
	cmd := h.next
	h.next = nil
	h.mu.Unlock()
	if cmd == nil {
		cmd = json.RawMessage(`{"test":"wait"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(cmd)
}

func (h *phoneHub) handleReport(w http.ResponseWriter, r *http.Request) {
	b, ok := readJSON(w, r)
	if !ok {
		return
	}
	h.mu.Lock()
	h.reports = append(h.reports, b)
	if len(h.reports) > 50 {
		h.reports = h.reports[1:]
	}
	h.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (h *phoneHub) handleReports(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	out := append([]json.RawMessage{}, h.reports...)
	if r.URL.Query().Get("clear") == "1" {
		h.reports = nil
	}
	h.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(out)
}

// keyHead returns the first 16 bytes of a VP8 frame as hex, after the payload descriptor. On a key frame these are the frame tag (3 bytes),
// the start code 9d 01 2a and the width and height: if they read as such, the sender left them unencrypted.
func keyHead(payload []byte) string {
	var p codecs.VP8Packet
	frame, err := p.Unmarshal(payload)
	if err != nil || len(frame) < 16 {
		return ""
	}
	return hex.EncodeToString(frame[:16])
}
