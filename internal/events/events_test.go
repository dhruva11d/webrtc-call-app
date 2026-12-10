package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5/pgxpool"

	"call-app/internal/auth"
	"call-app/internal/calls"
	"call-app/internal/db/dbtest"
	"call-app/internal/mediatoken"
	"call-app/internal/push"
	"call-app/internal/roomauth"
)

// validate:allow M07 each scripted phone is written to from the one test goroutine that owns it
// validate:allow M08 the deadline guards a single read, after which the test ends

const password = "correct horse battery"

type msg = map[string]any

// rig is a real server (database, auth, call store, hub, sweeper) with scripted phones around it.
type rig struct {
	t     *testing.T
	pool  *pgxpool.Pool
	auth  *auth.Service
	store *calls.Store
	hub   *Hub
	srv   *Server
	http  *httptest.Server
}

func newRig(t *testing.T) *rig {
	t.Helper()
	pool := dbtest.Migrated(t)
	a, err := auth.NewService(pool, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, pool: pool, auth: a, store: calls.NewStore(pool), hub: NewHub()}
	r.srv = NewServer(a, r.store, r.hub)
	mux := http.NewServeMux()
	Routes(mux, r.srv, a.Require)
	r.http = httptest.NewServer(mux)
	t.Cleanup(r.http.Close)
	return r
}

type user struct{ id, token, name string }

func (r *rig) user(name string) user {
	r.t.Helper()
	s, err := r.auth.Register(context.Background(), name, "Name "+name, password)
	if err != nil {
		r.t.Fatal(err)
	}
	return user{id: s.User.ID, token: s.AccessToken, name: name}
}

func (r *rig) link(a, b user) {
	r.t.Helper()
	_, err := r.pool.Exec(context.Background(),
		"INSERT INTO connections (user_low, user_high) VALUES (least($1::uuid, $2::uuid), greatest($1::uuid, $2::uuid))", a.id, b.id)
	if err != nil {
		r.t.Fatal(err)
	}
}

// pair makes two connected users.
func (r *rig) pair(a, b string) (user, user) {
	x, y := r.user(a), r.user(b)
	r.link(x, y)
	return x, y
}

func (r *rig) overdue(callID string) {
	r.t.Helper()
	if _, err := r.pool.Exec(context.Background(), "UPDATE calls SET state_deadline = now() - interval '1 second' WHERE id = $1", callID); err != nil {
		r.t.Fatal(err)
	}
}

// phone is one scripted client. A reader goroutine files what arrives, so tests read in order.
type phone struct {
	t      *testing.T
	conn   *websocket.Conn
	in     chan msg
	closed chan int
}

func (r *rig) dial() *phone {
	r.t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(r.http.URL, "http")+"/v1/events", nil)
	if err != nil {
		r.t.Fatal(err)
	}
	p := &phone{t: r.t, conn: conn, in: make(chan msg, 64), closed: make(chan int, 1)}
	go func() {
		defer close(p.in)
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				code := websocket.CloseAbnormalClosure
				var ce *websocket.CloseError
				if errors.As(err, &ce) {
					code = ce.Code
				}
				p.closed <- code
				return
			}
			var m msg
			if json.Unmarshal(data, &m) == nil {
				p.in <- m
			}
		}
	}()
	r.t.Cleanup(func() { conn.Close() })
	return p
}

// online connects, says hello and returns the phone and what hello.ok said.
func (r *rig) online(u user) (*phone, msg) {
	r.t.Helper()
	p := r.dial()
	p.send(msg{"type": "hello", "access_token": u.token})
	return p, p.expect("hello.ok")
}

func (p *phone) send(m msg) {
	p.t.Helper()
	if _, ok := m["v"]; !ok {
		m["v"] = 1
	}
	if err := p.conn.WriteJSON(m); err != nil {
		p.t.Fatal(err)
	}
}

func (p *phone) next() msg {
	p.t.Helper()
	select {
	case m, ok := <-p.in:
		if !ok {
			p.t.Fatal("the socket closed while a message was expected")
		}
		return m
	case <-time.After(3 * time.Second):
		p.t.Fatal("no message arrived within 3 s")
	}
	return nil
}

func (p *phone) expect(typ string) msg {
	p.t.Helper()
	m := p.next()
	if m["type"] != typ {
		p.t.Fatalf("want %s, got %v", typ, m)
	}
	return m
}

// state expects a call.state and checks call, state and end reason.
func (p *phone) state(callID, state, reason string) msg {
	p.t.Helper()
	m := p.expect("call.state")
	got, _ := m["end_reason"].(string)
	if m["call_id"] != callID || m["state"] != state || got != reason {
		p.t.Fatalf("want %s %s/%s, got %v", callID, state, reason, m)
	}
	return m
}

func (p *phone) quiet() {
	p.t.Helper()
	select {
	case m, ok := <-p.in:
		if ok {
			p.t.Fatalf("expected silence, got %v", m)
		}
	case <-time.After(250 * time.Millisecond):
	}
}

// closeCode waits for the server to close the socket and returns the close code.
func (p *phone) closeCode() int {
	p.t.Helper()
	for {
		select {
		case code := <-p.closed:
			return code
		case <-p.in:
		case <-time.After(3 * time.Second):
			p.t.Fatal("the socket was not closed within 3 s")
		}
	}
}

// ring has caller start a call to callee (both online) and returns the call id.
func ring(t *testing.T, caller, callee *phone, to user, id string) string {
	t.Helper()
	caller.send(msg{"type": "call.start", "id": id, "to_user_id": to.id})
	reply := caller.expect("call.state")
	callID := reply["call_id"].(string)
	if reply["state"] != "ringing" || reply["reply_to"] != id {
		t.Fatalf("start: %v", reply)
	}
	if in := callee.expect("call.incoming"); in["call_id"] != callID {
		t.Fatalf("incoming: %v", in)
	}
	return callID
}

func TestANormalCallFromRingingToCompleted(t *testing.T) {
	r := newRig(t)
	meena, ravi := r.pair("meena", "ravi")
	mp, _ := r.online(meena)
	rp, _ := r.online(ravi)

	mp.send(msg{"type": "call.start", "id": "s1", "to_user_id": ravi.id})
	reply := mp.expect("call.state")
	callID := reply["call_id"].(string)
	if reply["state"] != "ringing" || reply["reply_to"] != "s1" {
		t.Fatalf("caller reply: %v", reply)
	}
	in := rp.expect("call.incoming")
	from := in["from"].(msg)
	if in["call_id"] != callID || from["id"] != meena.id || from["display_name"] != "Name meena" {
		t.Fatalf("incoming: %v", in)
	}
	if exp, err := time.Parse(time.RFC3339, in["expires_at"].(string)); err != nil || time.Until(exp) < 40*time.Second || time.Until(exp) > 46*time.Second {
		t.Fatalf("expires_at should be about 45 s away: %v %v", in["expires_at"], err)
	}

	rp.send(msg{"type": "call.received", "id": "r1", "call_id": callID})
	rp.state(callID, "ringing", "")
	if got := mp.expect("call.ringing"); got["call_id"] != callID {
		t.Fatalf("ringing: %v", got)
	}

	rp.send(msg{"type": "call.accept", "id": "a1", "call_id": callID})
	if m := rp.state(callID, "connecting", ""); m["reply_to"] != "a1" {
		t.Fatalf("accept reply: %v", m)
	}
	if m := mp.state(callID, "connecting", ""); m["reply_to"] != nil {
		t.Fatalf("the caller's copy is an event, not a reply: %v", m)
	}

	rp.send(msg{"type": "media.state", "id": "m1", "call_id": callID, "state": "connected"})
	rp.state(callID, "connecting", "")
	mp.quiet()
	mp.send(msg{"type": "media.state", "id": "m2", "call_id": callID, "state": "connected"})
	mp.state(callID, "active", "")
	rp.state(callID, "active", "")

	mp.send(msg{"type": "peer.state", "call_id": callID, "muted": true, "camera_off": false})
	if got := rp.expect("peer.state"); got["muted"] != true || got["camera_off"] != false {
		t.Fatalf("peer.state: %v", got)
	}

	rp.send(msg{"type": "call.end", "id": "e1", "call_id": callID})
	rp.state(callID, "ended", "completed")
	mp.state(callID, "ended", "completed")
}

func TestABusyPersonIsNotDisturbed(t *testing.T) {
	r := newRig(t)
	meena, ravi := r.pair("meena", "ravi")
	john := r.user("john")
	r.link(john, ravi)
	mp, _ := r.online(meena)
	rp, _ := r.online(ravi)
	jp, _ := r.online(john)
	ring(t, mp, rp, ravi, "s1")

	jp.send(msg{"type": "call.start", "id": "j1", "to_user_id": ravi.id})
	got := jp.expect("call.state")
	if got["state"] != "ended" || got["end_reason"] != "busy" {
		t.Fatalf("want ended/busy, got %v", got)
	}
	rp.quiet()

	// Ravi, being rung, cannot start a call himself.
	rp.send(msg{"type": "call.start", "id": "r1", "to_user_id": john.id})
	if e := rp.expect("error"); e["code"] != "caller_busy" || e["reply_to"] != "r1" {
		t.Fatalf("want caller_busy, got %v", e)
	}
}

func TestDeclineAndCancelEndTheCallForBoth(t *testing.T) {
	r := newRig(t)
	meena, ravi := r.pair("meena", "ravi")
	mp, _ := r.online(meena)
	rp, _ := r.online(ravi)

	id := ring(t, mp, rp, ravi, "s1")
	rp.send(msg{"type": "call.decline", "id": "d1", "call_id": id})
	rp.state(id, "ended", "declined")
	mp.state(id, "ended", "declined")

	id = ring(t, mp, rp, ravi, "s2")
	mp.send(msg{"type": "call.cancel", "id": "c1", "call_id": id})
	mp.state(id, "ended", "cancelled")
	rp.state(id, "ended", "cancelled")

	// Afterwards a late accept is answered with how it really ended, and the caller hears nothing.
	rp.send(msg{"type": "call.accept", "id": "a1", "call_id": id})
	rp.state(id, "ended", "cancelled")
	mp.quiet()
}

func TestAnUnansweredCallIsMissedForBothWithoutAnyoneAsking(t *testing.T) {
	r := newRig(t)
	meena, ravi := r.pair("meena", "ravi")
	mp, _ := r.online(meena)
	rp, _ := r.online(ravi)
	id := ring(t, mp, rp, ravi, "s1")

	sw := &Sweeper{Calls: r.store, Notify: r.hub}
	if n, err := sw.Sweep(context.Background()); err != nil || n != 0 {
		t.Fatalf("nothing is overdue yet: %d %v", n, err)
	}
	r.overdue(id)
	if n, err := sw.Sweep(context.Background()); err != nil || n != 1 {
		t.Fatalf("want one ended call, got %d %v", n, err)
	}
	mp.state(id, "ended", "missed")
	rp.state(id, "ended", "missed")
}

// The server is "killed" mid-ring: a brand new sweeper and hub know only what the database knows.
func TestAfterARestartTheSweeperEndsTheCallAndTheReconnectingPhonesAreTold(t *testing.T) {
	r := newRig(t)
	meena, ravi := r.pair("meena", "ravi")
	mp, _ := r.online(meena)
	rp, _ := r.online(ravi)
	id := ring(t, mp, rp, ravi, "s1")
	r.overdue(id)

	hub2 := NewHub() // the new process: no sockets, no memory
	srv2 := NewServer(r.auth, calls.NewStore(r.pool), hub2)
	mux := http.NewServeMux()
	Routes(mux, srv2, r.auth.Require)
	second := httptest.NewServer(mux)
	defer second.Close()

	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		(&Sweeper{Calls: calls.NewStore(r.pool), Notify: hub2, Every: 20 * time.Millisecond}).Run(ctx)
		close(done)
	}()
	defer func() { stop(); <-done }()

	deadline := time.Now().Add(3 * time.Second)
	for {
		var state string
		if err := r.pool.QueryRow(context.Background(), "SELECT state || '/' || coalesce(end_reason,'') FROM calls WHERE id = $1", id).Scan(&state); err != nil {
			t.Fatal(err)
		}
		if state == "ended/missed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the restarted sweeper never ended the call: %s", state)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Ravi reconnects to the new process and is told there is no call.
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(second.URL, "http")+"/v1/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.WriteJSON(msg{"v": 1, "type": "hello", "access_token": ravi.token})
	var ok msg
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if err := conn.ReadJSON(&ok); err != nil || ok["type"] != "hello.ok" || ok["open_call"] != nil {
		t.Fatalf("want hello.ok with no open call, got %v %v", ok, err)
	}
}

// The lesson of the reconnect question: the call keeps moving while a phone is away.
func TestAPhoneThatWasAwayIsToldTheTruthWhenItComesBack(t *testing.T) {
	t.Run("still ringing: a snapshot with the deadline", func(t *testing.T) {
		r := newRig(t)
		meena, ravi := r.pair("meena", "ravi")
		mp, _ := r.online(meena)
		rp, _ := r.online(ravi)
		id := ring(t, mp, rp, ravi, "s1")
		rp.conn.Close()
		rp.closeCode()

		_, ok := r.online(ravi)
		call, _ := ok["open_call"].(msg)
		if call == nil || call["id"] != id || call["state"] != "ringing" || call["role"] != "callee" || call["deadline"] == nil || call["created_at"] == nil {
			t.Fatalf("snapshot: %v", ok)
		}
		if peer := call["peer"].(msg); peer["id"] != meena.id || peer["display_name"] != "Name meena" {
			t.Fatalf("peer: %v", peer)
		}
	})
	t.Run("cancelled while away: no open call, and the id says why", func(t *testing.T) {
		r := newRig(t)
		meena, ravi := r.pair("meena", "ravi")
		mp, _ := r.online(meena)
		rp, _ := r.online(ravi)
		id := ring(t, mp, rp, ravi, "s1")
		rp.conn.Close()
		rp.closeCode()
		mp.send(msg{"type": "call.cancel", "id": "c1", "call_id": id})
		mp.state(id, "ended", "cancelled")

		_, ok := r.online(ravi)
		if ok["open_call"] != nil {
			t.Fatalf("the call ended while away, got %v", ok)
		}
		req, _ := http.NewRequest("GET", r.http.URL+"/v1/calls/"+id, nil)
		req.Header.Set("Authorization", "Bearer "+ravi.token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var got msg
		json.NewDecoder(resp.Body).Decode(&got)
		if resp.StatusCode != 200 || got["state"] != "ended" || got["end_reason"] != "cancelled" {
			t.Fatalf("GET call: %d %v", resp.StatusCode, got)
		}
	})
	t.Run("missed while away: nothing is replayed, the sweeper's message went nowhere", func(t *testing.T) {
		r := newRig(t)
		meena, ravi := r.pair("meena", "ravi")
		mp, _ := r.online(meena)
		rp, _ := r.online(ravi)
		id := ring(t, mp, rp, ravi, "s1")
		rp.conn.Close()
		rp.closeCode()
		r.overdue(id)
		(&Sweeper{Calls: r.store, Notify: r.hub}).Sweep(context.Background())
		mp.state(id, "ended", "missed")

		back, ok := r.online(ravi)
		if ok["open_call"] != nil {
			t.Fatalf("got %v", ok)
		}
		back.quiet()
	})
}

func TestTheSameRequestSentTwiceChangesNothingTheSecondTime(t *testing.T) {
	r := newRig(t)
	meena, ravi := r.pair("meena", "ravi")
	mp, _ := r.online(meena)
	rp, _ := r.online(ravi)

	mp.send(msg{"type": "call.start", "id": "same", "to_user_id": ravi.id})
	first := mp.expect("call.state")
	rp.expect("call.incoming")
	mp.send(msg{"type": "call.start", "id": "same", "to_user_id": ravi.id})
	second := mp.expect("call.state")
	if first["call_id"] != second["call_id"] || second["state"] != "ringing" {
		t.Fatalf("a retry must return the same call: %v / %v", first, second)
	}
	rp.expect("call.incoming") // sent again on purpose: the phone knows the call_id
	var n int
	if err := r.pool.QueryRow(context.Background(), "SELECT count(*) FROM calls").Scan(&n); err != nil || n != 1 {
		t.Fatalf("want one call, got %d %v", n, err)
	}

	id := first["call_id"].(string)
	rp.send(msg{"type": "call.accept", "id": "a1", "call_id": id})
	rp.state(id, "connecting", "")
	mp.state(id, "connecting", "")
	rp.send(msg{"type": "call.accept", "id": "a1", "call_id": id})
	rp.state(id, "connecting", "")
	mp.quiet() // the caller is told once
}

func TestAnotherConnectionOfTheSameUserReplacesTheFirst(t *testing.T) {
	r := newRig(t)
	meena := r.user("meena")
	first, _ := r.online(meena)
	second, _ := r.online(meena)
	if code := first.closeCode(); code != closeReplaced {
		t.Fatalf("want close code %d, got %d", closeReplaced, code)
	}
	second.send(msg{"type": "ping"})
	second.expect("pong")
}

func TestHelloRules(t *testing.T) {
	r := newRig(t)
	r.srv.HelloWithin = 300 * time.Millisecond
	meena := r.user("meena")

	t.Run("silence is closed", func(t *testing.T) {
		if code := r.dial().closeCode(); code == 1000 {
			t.Fatalf("got %d", code)
		}
	})
	t.Run("a bad token is refused and told to sign in", func(t *testing.T) {
		p := r.dial()
		p.send(msg{"type": "hello", "access_token": meena.token + "x"})
		if e := p.expect("error"); e["code"] != "unauthorized" {
			t.Fatalf("got %v", e)
		}
		if code := p.closeCode(); code != closeSignedOut {
			t.Fatalf("got %d", code)
		}
	})
	t.Run("another first message is refused", func(t *testing.T) {
		p := r.dial()
		p.send(msg{"type": "ping"})
		if e := p.expect("error"); e["code"] != "bad_request" {
			t.Fatalf("got %v", e)
		}
		p.closeCode()
	})
	t.Run("a wrong version is refused", func(t *testing.T) {
		p := r.dial()
		p.send(msg{"v": 2, "type": "hello", "access_token": meena.token})
		if e := p.expect("error"); e["code"] != "bad_version" {
			t.Fatalf("got %v", e)
		}
		p.closeCode()
	})
	t.Run("the token never has to be in the URL", func(t *testing.T) {
		_, ok := r.online(meena)
		if ok["open_call"] != nil {
			t.Fatalf("got %v", ok)
		}
	})
}

func TestAnEndedLoginClosesTheSocketAtTheNextMessage(t *testing.T) {
	r := newRig(t)
	meena := r.user("meena")
	p, _ := r.online(meena)
	id := auth.Identity{UserID: meena.id}
	if err := r.pool.QueryRow(context.Background(), "SELECT family_id FROM sessions WHERE user_id = $1", meena.id).Scan(&id.SessionID); err != nil {
		t.Fatal(err)
	}
	if err := r.auth.Logout(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	p.send(msg{"type": "ping"})
	if e := p.expect("error"); e["code"] != "unauthorized" {
		t.Fatalf("got %v", e)
	}
	if code := p.closeCode(); code != closeSignedOut {
		t.Fatalf("got %d", code)
	}
}

func TestStrangersAndNonsenseGetTheSameAnswers(t *testing.T) {
	r := newRig(t)
	meena, ravi := r.pair("meena", "ravi")
	john := r.user("john")
	mp, _ := r.online(meena)
	rp, _ := r.online(ravi)
	jp, _ := r.online(john)
	id := ring(t, mp, rp, ravi, "s1")

	for _, to := range []string{john.id, "not-a-uuid", "00000000-0000-4000-8000-000000000000", meena.id} {
		// meena is already in a call, yet none of these may be told "you are busy": a stranger, a made-up
		// id and herself all get the one answer, so the reply reveals nothing about anyone.
		mp.send(msg{"type": "call.start", "id": "x" + to[:4], "to_user_id": to})
		if e := mp.expect("error"); e["code"] != "not_connected" {
			t.Fatalf("to %q: %v", to, e)
		}
	}
	jp.send(msg{"type": "call.accept", "id": "j1", "call_id": id})
	if e := jp.expect("error"); e["code"] != "not_found" {
		t.Fatalf("a stranger touching a call: %v", e)
	}
	jp.send(msg{"type": "call.start", "to_user_id": ravi.id}) // no id
	if e := jp.expect("error"); e["code"] != "bad_request" {
		t.Fatalf("start without id: %v", e)
	}
	jp.send(msg{"type": "teleport", "id": "t1"})
	if e := jp.expect("error"); e["code"] != "unknown_type" || e["reply_to"] != "t1" {
		t.Fatalf("got %v", e)
	}
	rp.quiet()
}

func TestPeerStateIsForwardedOnlyWhileTheCallIsBeingConnected(t *testing.T) {
	r := newRig(t)
	meena, ravi := r.pair("meena", "ravi")
	mp, _ := r.online(meena)
	rp, _ := r.online(ravi)
	id := ring(t, mp, rp, ravi, "s1")
	mp.send(msg{"type": "peer.state", "call_id": id, "muted": true})
	rp.quiet() // still ringing: nothing to mute yet
	rp.send(msg{"type": "call.accept", "id": "a1", "call_id": id})
	rp.expect("call.state")
	mp.expect("call.state")
	mp.send(msg{"type": "peer.state", "call_id": id, "muted": true})
	rp.expect("peer.state")
}

func TestARunawayPhoneIsLimitedAndAHugeMessageClosesTheSocket(t *testing.T) {
	r := newRig(t)
	meena := r.user("meena")
	p, _ := r.online(meena)
	for range 80 {
		p.send(msg{"type": "ping"})
	}
	limited := false
	for range 80 {
		if m := p.next(); m["type"] == "error" && m["code"] == "rate_limited" {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("80 messages in a burst should hit the limit")
	}
	big, _ := r.online(r.user("john"))
	big.conn.WriteMessage(websocket.TextMessage, []byte(`{"v":1,"type":"ping","id":"`+strings.Repeat("a", 9000)+`"}`))
	if code := big.closeCode(); code != websocket.CloseMessageTooBig {
		t.Fatalf("want close code %d, got %d", websocket.CloseMessageTooBig, code)
	}
}

func TestAPhoneThatDoesNotReadIsCutOffAndNobodyElseWaits(t *testing.T) {
	c := newClient("u", nil)
	for range cap(c.out) {
		c.send([]byte("x"))
	}
	select {
	case <-c.done:
		t.Fatal("a full queue is not yet a slow phone")
	default:
	}
	c.send([]byte("one too many"))
	select {
	case <-c.done:
		if c.code != closeSlow {
			t.Fatalf("got code %d", c.code)
		}
	default:
		t.Fatal("the 17th unread message must cut the phone off, not block the sender")
	}
}

func TestGetCallShowsACallOnlyToItsPeople(t *testing.T) {
	r := newRig(t)
	meena, ravi := r.pair("meena", "ravi")
	john := r.user("john")
	mp, _ := r.online(meena)
	rp, _ := r.online(ravi)
	id := ring(t, mp, rp, ravi, "s1")
	get := func(token, callID string) (int, msg) {
		req, _ := http.NewRequest("GET", r.http.URL+"/v1/calls/"+callID, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var m msg
		json.NewDecoder(resp.Body).Decode(&m)
		return resp.StatusCode, m
	}
	for name, c := range map[string]struct {
		token, id string
		want      int
	}{
		"caller":     {meena.token, id, 200},
		"callee":     {ravi.token, id, 200},
		"stranger":   {john.token, id, 404},
		"unknown id": {meena.token, "00000000-0000-4000-8000-000000000000", 404},
		"garbage id": {meena.token, "x", 404},
		"no login":   {"", id, 401},
	} {
		if status, m := get(c.token, c.id); status != c.want {
			t.Errorf("%s: want %d, got %d %v", name, c.want, status, m)
		}
	}
	if _, m := get(ravi.token, id); m["role"] != "callee" || fmt.Sprint(m["peer"].(msg)["id"]) != meena.id {
		t.Fatalf("the callee must see the caller as the peer: %v", m)
	}
}

const mediaSecret = "0123456789abcdef-media-secret"

// withMedia turns on tickets and returns the checker the SFU would use.
func (r *rig) withMedia() *roomauth.Auth {
	r.t.Helper()
	issuer, err := mediatoken.New(mediaSecret, "http://sfu.test:8090")
	if err != nil {
		r.t.Fatal(err)
	}
	r.srv.Media = issuer
	sfu, err := roomauth.New(mediaSecret)
	if err != nil {
		r.t.Fatal(err)
	}
	return sfu
}

func (r *rig) mediaRoom(callID string) string {
	r.t.Helper()
	var room string
	if err := r.pool.QueryRow(context.Background(), "SELECT media_room FROM calls WHERE id = $1", callID).Scan(&room); err != nil {
		r.t.Fatal(err)
	}
	return room
}

func ticket(t *testing.T, m msg) (token, room, as string, watch []string) {
	t.Helper()
	media, _ := m["media"].(msg)
	if media == nil {
		t.Fatalf("no media in %v", m)
	}
	for _, w := range media["watch"].([]any) {
		watch = append(watch, w.(string))
	}
	return media["token"].(string), media["room"].(string), media["publish_as"].(string), watch
}

func TestAcceptingGivesEachPersonTheirOwnTicketForTheCallsRoomOnly(t *testing.T) {
	r := newRig(t)
	sfu := r.withMedia()
	meena, ravi := r.pair("meena", "ravi")
	mp, _ := r.online(meena)
	rp, _ := r.online(ravi)
	id := ring(t, mp, rp, ravi, "s1")
	rp.send(msg{"type": "call.accept", "id": "a1", "call_id": id})
	rp.state(id, "connecting", "")
	mp.state(id, "connecting", "")

	room := r.mediaRoom(id)
	mTok, mRoom, mAs, mWatch := ticket(t, mp.expect("call.accepted"))
	rTok, rRoom, rAs, rWatch := ticket(t, rp.expect("call.accepted"))
	if mRoom != room || rRoom != room {
		t.Fatalf("both must be given the call's own room %s, got %s and %s", room, mRoom, rRoom)
	}
	if mAs == rAs || mWatch[0] != rAs || rWatch[0] != mAs || mTok == rTok {
		t.Fatalf("each person publishes as themselves and watches the other: %s/%v %s/%v", mAs, mWatch, rAs, rWatch)
	}
	// Checked by the same code the SFU runs.
	if sfu.Verify(rTok, roomauth.RolePublish, room, rAs) != nil || sfu.Verify(rTok, roomauth.RoleSubscribe, room, "") != nil {
		t.Fatal("the callee's ticket must work for the callee in this room")
	}
	if sfu.Verify(rTok, roomauth.RolePublish, room, mAs) == nil {
		t.Fatal("the callee's ticket must not let them publish as the caller")
	}
	if sfu.Verify(rTok, roomauth.RolePublish, "ffffffffffffffffffffffffffffffff", rAs) == nil {
		t.Fatal("a ticket must not work in another room")
	}
}

func TestATicketIsNeverGivenBeforeAnswerAfterTheEndOrToAStranger(t *testing.T) {
	r := newRig(t)
	r.withMedia()
	meena, ravi := r.pair("meena", "ravi")
	john := r.user("john")
	mp, _ := r.online(meena)
	rp, _ := r.online(ravi)
	jp, _ := r.online(john)
	id := ring(t, mp, rp, ravi, "s1")

	for _, p := range []*phone{mp, rp} {
		p.send(msg{"type": "call.media", "id": "m1", "call_id": id})
		p.state(id, "ringing", "") // still ringing: told the state, given nothing
	}
	jp.send(msg{"type": "call.media", "id": "j1", "call_id": id})
	if e := jp.expect("error"); e["code"] != "not_found" {
		t.Fatalf("a stranger asking for a ticket: %v", e)
	}

	rp.send(msg{"type": "call.accept", "id": "a1", "call_id": id})
	rp.state(id, "connecting", "")
	rp.expect("call.accepted")
	mp.state(id, "connecting", "")
	mp.expect("call.accepted")

	// A new ticket on request, for a phone that must join again after changing network.
	mp.send(msg{"type": "call.media", "id": "m2", "call_id": id})
	ticket(t, mp.expect("call.accepted"))

	rp.send(msg{"type": "call.end", "id": "e1", "call_id": id})
	rp.state(id, "ended", "cancelled")
	mp.state(id, "ended", "cancelled")
	mp.send(msg{"type": "call.media", "id": "m3", "call_id": id})
	mp.state(id, "ended", "cancelled") // the call is over: no ticket
}

func TestARepeatedAcceptDoesNotHandOutTicketsAgain(t *testing.T) {
	r := newRig(t)
	r.withMedia()
	meena, ravi := r.pair("meena", "ravi")
	mp, _ := r.online(meena)
	rp, _ := r.online(ravi)
	id := ring(t, mp, rp, ravi, "s1")
	rp.send(msg{"type": "call.accept", "id": "a1", "call_id": id})
	rp.state(id, "connecting", "")
	rp.expect("call.accepted")
	mp.state(id, "connecting", "")
	mp.expect("call.accepted")

	rp.send(msg{"type": "call.accept", "id": "a1", "call_id": id})
	rp.state(id, "connecting", "")
	rp.quiet()
	mp.quiet()
}

type fakeRooms struct {
	mu     sync.Mutex
	closed []string
}

func (f *fakeRooms) CloseRoom(room string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, room)
	return 1
}

func (f *fakeRooms) list() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.closed...)
}

func nameOf(u user) string { return strings.ReplaceAll(u.id, "-", "") }

// observed turns on SFU-reported presence, with a fake room closer, and starts the worker.
func (r *rig) observed() *fakeRooms {
	r.t.Helper()
	f := &fakeRooms{}
	r.srv.Rooms, r.srv.MediaObserved = f, true
	ctx, stop := context.WithCancel(context.Background())
	go r.srv.RunPresence(ctx)
	r.t.Cleanup(stop)
	return f
}

// connectedCall rings, accepts, and has the SFU report both people's media, so the call is active.
func (r *rig) connectedCall(mp, rp *phone, meena, ravi user) (id, room string) {
	r.t.Helper()
	id = ring(r.t, mp, rp, ravi, "s1")
	rp.send(msg{"type": "call.accept", "id": "a1", "call_id": id})
	rp.state(id, "connecting", "")
	mp.state(id, "connecting", "")
	room = r.mediaRoom(id)
	r.srv.Presence(room, nameOf(meena), true)
	mp.quiet()
	r.srv.Presence(room, nameOf(ravi), true)
	mp.state(id, "active", "")
	rp.state(id, "active", "")
	return id, room
}

func TestWhenTheSFUSeesAPersonsMediaStopBothPhonesAreToldAndTheCallRecovers(t *testing.T) {
	r := newRig(t)
	r.observed()
	meena, ravi := r.pair("meena", "ravi")
	mp, _ := r.online(meena)
	rp, _ := r.online(ravi)
	id, room := r.connectedCall(mp, rp, meena, ravi)

	r.srv.Presence(room, nameOf(ravi), false)
	mp.state(id, "reconnecting", "")
	rp.state(id, "reconnecting", "")
	r.srv.Presence(room, nameOf(ravi), false)
	mp.quiet() // a repeat changes nothing

	r.srv.Presence(room, nameOf(ravi), true)
	mp.state(id, "active", "")
	rp.state(id, "active", "")
}

func TestAnOutageThatDoesNotEndEndsTheCallAsDroppedAndClosesItsRoom(t *testing.T) {
	r := newRig(t)
	rooms := r.observed()
	meena, ravi := r.pair("meena", "ravi")
	mp, _ := r.online(meena)
	rp, _ := r.online(ravi)
	id, room := r.connectedCall(mp, rp, meena, ravi)

	r.srv.Presence(room, nameOf(ravi), false)
	mp.state(id, "reconnecting", "")
	rp.state(id, "reconnecting", "")
	r.overdue(id)
	if n, err := (&Sweeper{Calls: r.store, Notify: r.hub, Rooms: rooms}).Sweep(context.Background()); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	mp.state(id, "ended", "dropped")
	rp.state(id, "ended", "dropped")
	if got := rooms.list(); len(got) != 1 || got[0] != room {
		t.Fatalf("the room of the dropped call must be closed, got %v", got)
	}
	// Both people are free to call again.
	mp.send(msg{"type": "call.start", "id": "s2", "to_user_id": ravi.id})
	if m := mp.expect("call.state"); m["state"] != "ringing" {
		t.Fatalf("got %v", m)
	}
}

func TestEveryWayACallEndsClosesItsMediaRoom(t *testing.T) {
	cases := map[string]func(mp, rp *phone, id string){
		"hang up":      func(mp, rp *phone, id string) { rp.send(msg{"type": "call.end", "id": "e", "call_id": id}) },
		"caller quits": func(mp, rp *phone, id string) { mp.send(msg{"type": "call.end", "id": "e", "call_id": id}) },
	}
	for name, hangUp := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			rooms := r.observed()
			meena, ravi := r.pair("meena", "ravi")
			mp, _ := r.online(meena)
			rp, _ := r.online(ravi)
			id, room := r.connectedCall(mp, rp, meena, ravi)
			hangUp(mp, rp, id)
			mp.state(id, "ended", "completed")
			rp.state(id, "ended", "completed")
			if got := rooms.list(); len(got) != 1 || got[0] != room {
				t.Fatalf("want [%s], got %v", room, got)
			}
		})
	}
	t.Run("declined and cancelled calls close their rooms too", func(t *testing.T) {
		r := newRig(t)
		rooms := r.observed()
		meena, ravi := r.pair("meena", "ravi")
		mp, _ := r.online(meena)
		rp, _ := r.online(ravi)
		a := ring(t, mp, rp, ravi, "s1")
		rp.send(msg{"type": "call.decline", "id": "d", "call_id": a})
		rp.state(a, "ended", "declined")
		mp.state(a, "ended", "declined")
		b := ring(t, mp, rp, ravi, "s2")
		mp.send(msg{"type": "call.cancel", "id": "c", "call_id": b})
		mp.state(b, "ended", "cancelled")
		rp.state(b, "ended", "cancelled")
		if got := rooms.list(); len(got) != 2 {
			t.Fatalf("want two rooms closed, got %v", got)
		}
	})
}

func TestPresenceOfARoomThatIsNotARunningCallIsIgnored(t *testing.T) {
	r := newRig(t)
	r.observed()
	meena, ravi := r.pair("meena", "ravi")
	mp, _ := r.online(meena)
	rp, _ := r.online(ravi)
	r.srv.Presence("demo", nameOf(meena), false)                            // a lab room
	r.srv.Presence("0123456789abcdef0123456789abcdef", nameOf(meena), true) // no such call
	id := ring(t, mp, rp, ravi, "s1")
	r.srv.Presence(r.mediaRoom(id), nameOf(ravi), true) // ringing: media cannot be up yet
	mp.quiet()
	rp.quiet()
}

func TestAPhonesOwnMediaReportCannotOverruleTheSFU(t *testing.T) {
	r := newRig(t)
	r.observed()
	meena, ravi := r.pair("meena", "ravi")
	mp, _ := r.online(meena)
	rp, _ := r.online(ravi)
	id := ring(t, mp, rp, ravi, "s1")
	rp.send(msg{"type": "call.accept", "id": "a1", "call_id": id})
	rp.state(id, "connecting", "")
	mp.state(id, "connecting", "")
	for _, p := range []*phone{mp, rp} {
		p.send(msg{"type": "media.state", "id": "m", "call_id": id, "state": "connected"})
		p.state(id, "connecting", "") // answered with the truth, which has not changed
	}
	mp.quiet()
	rp.quiet()
}

type fakePush struct {
	mu   sync.Mutex
	rung []push.Message
	to   []string
}

func (f *fakePush) Ring(calleeID string, m push.Message) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.to, f.rung = append(f.to, calleeID), append(f.rung, m)
}

func TestANewCallPushesToTheCalleeOnceAndARetryOrABusyCalleeDoesNot(t *testing.T) {
	r := newRig(t)
	pushed := &fakePush{}
	r.srv.Push = pushed
	meena, ravi := r.pair("meena", "ravi")
	mp, _ := r.online(meena)
	rp, _ := r.online(ravi)

	mp.send(msg{"type": "call.start", "id": "same", "to_user_id": ravi.id})
	first := mp.expect("call.state")
	rp.expect("call.incoming")
	mp.send(msg{"type": "call.start", "id": "same", "to_user_id": ravi.id})
	mp.expect("call.state")
	rp.expect("call.incoming")

	if len(pushed.rung) != 1 || pushed.to[0] != ravi.id {
		t.Fatalf("one push, to ravi, got %v", pushed.to)
	}
	m := pushed.rung[0]
	if m.CallID != first["call_id"] || m.CallerName != "Name meena" || time.Until(m.ExpiresAt) < 30*time.Second {
		t.Fatalf("the push must name the call, the caller and the ring's end: %+v", m)
	}

	// Ravi is now in a call: a third person calling him is told busy and he is not disturbed.
	kiran := r.user("kiran")
	r.link(kiran, ravi)
	kp, _ := r.online(kiran)
	kp.send(msg{"type": "call.start", "id": "k1", "to_user_id": ravi.id})
	if st := kp.expect("call.state"); st["end_reason"] != "busy" {
		t.Fatalf("want busy, got %v", st)
	}
	if len(pushed.rung) != 1 {
		t.Fatalf("a busy callee must not be pushed to, got %d pushes", len(pushed.rung))
	}
}

func TestARingThatIsNeverAnsweredIsCalledOffOnTheCalleesPhone(t *testing.T) {
	r := newRig(t)
	pushed := &fakePush{}
	r.srv.Push = pushed
	meena, ravi := r.pair("meena", "ravi")
	mp, _ := r.online(meena)
	rp, _ := r.online(ravi)
	ring := func(id string) string {
		mp.send(msg{"type": "call.start", "id": id, "to_user_id": ravi.id})
		call := mp.expect("call.state")["call_id"].(string)
		rp.expect("call.incoming")
		return call
	}
	last := func() push.Message {
		pushed.mu.Lock()
		defer pushed.mu.Unlock()
		return pushed.rung[len(pushed.rung)-1]
	}
	count := func() int {
		pushed.mu.Lock()
		defer pushed.mu.Unlock()
		return len(pushed.rung)
	}

	cancelled := ring("a")
	for i := 0; i < 2; i++ { // a retried cancel must not tell the phone twice
		mp.send(msg{"type": "call.cancel", "id": "c", "call_id": cancelled})
		mp.expect("call.state")
	}
	rp.expect("call.state")
	if m := last(); count() != 2 || !m.Cancelled || m.CallID != cancelled || m.CallerName != "Name meena" {
		t.Fatalf("one ring and one call-off, got %d, last %+v", count(), m)
	}

	declined := ring("b")
	rp.send(msg{"type": "call.decline", "id": "d", "call_id": declined})
	rp.expect("call.state")
	mp.expect("call.state")
	if count() != 3 || last().Cancelled {
		t.Fatalf("a phone that declined needs no push, got %d", count())
	}

	missed := ring("e")
	r.overdue(missed)
	if _, err := (&Sweeper{Calls: r.store, Notify: r.hub, Push: pushed}).Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m := last(); count() != 5 || !m.Cancelled || m.CallID != missed {
		t.Fatalf("a missed call is called off too, got %d, last %+v", count(), m)
	}
}
