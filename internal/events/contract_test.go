package events

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"testing"
	"time"
)

// T-COMP-01. testdata/protocol/direct_call.log.json is the message log of 1:1 calls as the release before group calls
// answered it (recorded by running recordDirectLog on that release). A server that adds group calls must answer the same
// requests with the same messages: "No existing message changes meaning" (docs/group-call/06).
//
// validate:allow M07 each scripted phone is written to from the one test goroutine that owns it

type logStep struct {
	From string           `json:"from"`
	Send msg              `json:"send"`
	Got  map[string][]msg `json:"got"`
}

const directLog = "../../testdata/protocol/direct_call.log.json"

var (
	uuidText = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	// the script of the recording: a sends, the others are told. Placeholders: @name is a user id, <callN> a call id.
	directScript = []logStep{
		{From: "a", Send: msg{"type": "ping"}},
		{From: "a", Send: msg{"type": "nonsense", "id": "u1"}},
		{From: "a", Send: msg{"type": "call.start", "to_user_id": "@b"}},
		{From: "a", Send: msg{"type": "call.start", "id": "s0", "to_user_id": "@c"}},
		{From: "a", Send: msg{"type": "call.start", "id": "s1", "to_user_id": "@b"}},
		{From: "a", Send: msg{"type": "call.start", "id": "s1", "to_user_id": "@b"}},
		{From: "b", Send: msg{"type": "call.received", "id": "r1", "call_id": "<call1>"}},
		{From: "b", Send: msg{"type": "call.accept", "id": "k1", "call_id": "<call1>"}},
		{From: "b", Send: msg{"type": "call.accept", "id": "k2", "call_id": "<call1>"}},
		{From: "a", Send: msg{"type": "media.state", "id": "m1", "call_id": "<call1>", "state": "connected"}},
		{From: "b", Send: msg{"type": "media.state", "id": "m2", "call_id": "<call1>", "state": "connected"}},
		{From: "a", Send: msg{"type": "peer.state", "id": "p1", "call_id": "<call1>", "muted": true}},
		{From: "a", Send: msg{"type": "call.end", "id": "e1", "call_id": "<call1>"}},
		{From: "a", Send: msg{"type": "call.end", "id": "e2", "call_id": "<call1>"}},
		{From: "a", Send: msg{"type": "call.start", "id": "s2", "to_user_id": "@b"}},
		{From: "b", Send: msg{"type": "call.decline", "id": "d1", "call_id": "<call2>"}},
		{From: "a", Send: msg{"type": "call.start", "id": "s3", "to_user_id": "@b"}},
		{From: "a", Send: msg{"type": "call.cancel", "id": "c1", "call_id": "<call3>"}},
		{From: "a", Send: msg{"type": "call.start", "id": "s4", "to_user_id": "@b"}},
		{From: "c", Send: msg{"type": "call.start", "id": "s5", "to_user_id": "@b"}},
		{From: "c", Send: msg{"type": "call.accept", "id": "x1", "call_id": "<call4>"}},
		{From: "b", Send: msg{"type": "call.accept", "id": "k3", "call_id": "<call4>"}},
		{From: "b", Send: msg{"type": "call.end", "id": "e3", "call_id": "<call4>"}},
	}
)

// logWorld is the three people of the log: a and b are connected, b and c are connected, a and c are not.
type logWorld struct {
	users  map[string]user
	phones map[string]*phone
	calls  map[string]string // real call id to <callN>
	names  map[string]string // real user id to @name
}

func newLogWorld(r *rig, dial func(u user) *phone) *logWorld {
	a, b := r.pair("loga", "logb")
	c := r.user("logc")
	r.link(b, c)
	w := &logWorld{users: map[string]user{"a": a, "b": b, "c": c}, phones: map[string]*phone{}, calls: map[string]string{}, names: map[string]string{}}
	for n, u := range w.users {
		w.phones[n] = dial(u)
		w.names[u.id] = "@" + n
	}
	return w
}

// normal turns a message into what the log stores: no ids and no times, so two runs can be compared.
func (w *logWorld) normal(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			out[k] = w.normal(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = w.normal(e)
		}
		return out
	case string:
		if n, ok := w.names[x]; ok {
			return n
		}
		if uuidText.MatchString(x) {
			if n, ok := w.calls[x]; ok {
				return n
			}
			n := "<call" + string(rune('1'+len(w.calls))) + ">"
			w.calls[x] = n
			return n
		}
		if _, err := time.Parse(time.RFC3339Nano, x); err == nil {
			return "<time>"
		}
	}
	return v
}

// real turns the placeholders of a request into the ids of this run.
func (w *logWorld) real(m msg) msg {
	out := msg{}
	for k, v := range m {
		if s, ok := v.(string); ok && len(s) > 1 && s[0] == '@' {
			v = w.users[s[1:]].id
		}
		if s, ok := v.(string); ok {
			for id, n := range w.calls {
				if n == s {
					v = id
				}
			}
		}
		out[k] = v
	}
	return out
}

// drain reads what a phone is sent: at least the number of messages expected, however slow the server is, and then
// whatever else arrives until it has been quiet for a while. Waiting for quiet alone moves a late reply to the next step.
func (w *logWorld) drain(p *phone, expected int, quiet time.Duration) []msg {
	var out []msg
	for {
		wait := quiet
		if len(out) < expected {
			wait = 10 * time.Second
		}
		select {
		case m, ok := <-p.in:
			if !ok {
				return out
			}
			out = append(out, w.normal(map[string]any(m)).(map[string]any))
		case <-time.After(wait):
			return out
		}
	}
}

// runDirectScript sends the script. expected is the recording being replayed, or nil while recording it.
func runDirectScript(t *testing.T, w *logWorld, expected []logStep, quiet time.Duration) []logStep {
	t.Helper()
	var done []logStep
	for i, st := range directScript {
		w.phones[st.From].send(w.real(st.Send))
		got := map[string][]msg{}
		for n, p := range w.phones {
			atLeast := 0
			if i < len(expected) {
				atLeast = len(expected[i].Got[n])
			}
			if m := w.drain(p, atLeast, quiet); len(m) > 0 {
				got[n] = m
			}
		}
		done = append(done, logStep{From: st.From, Send: st.Send, Got: got})
	}
	return done
}

// replayDirectLog runs the recorded requests and demands the recorded messages, to the last field.
func replayDirectLog(t *testing.T, r *rig, dial func(u user) *phone) {
	t.Helper()
	data, err := os.ReadFile(directLog)
	if err != nil {
		t.Fatal(err)
	}
	var want []logStep
	if err := json.Unmarshal(data, &want); err != nil {
		t.Fatal(err)
	}
	got := runDirectScript(t, newLogWorld(r, dial), want, 250*time.Millisecond)
	if len(got) != len(want) {
		t.Fatalf("%d steps, the log has %d", len(got), len(want))
	}
	for i := range want {
		if !reflect.DeepEqual(normalJSON(t, got[i].Got), normalJSON(t, want[i].Got)) {
			t.Errorf("step %d (%v): the replies changed\n  now: %v\n  log: %v", i, want[i].Send["type"], got[i].Got, want[i].Got)
		}
	}
}

// normalJSON makes numbers and maps comparable the same way after a trip through JSON.
func normalJSON(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestRecordDirectLog writes the log. It runs only when RECORD_DIRECT_LOG names a file, and only ever on the release the log
// must come from.
func TestRecordDirectLog(t *testing.T) {
	path := os.Getenv("RECORD_DIRECT_LOG")
	if path == "" {
		t.Skip("recording only")
	}
	r := newRig(t)
	w := newLogWorld(r, func(u user) *phone { p, _ := r.online(u); return p })
	steps := runDirectScript(t, w, nil, time.Second)
	b, err := json.MarshalIndent(steps, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}
