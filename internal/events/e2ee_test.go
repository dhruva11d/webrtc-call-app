package events

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"fmt"
	"strings"
	"testing"

	"call-app/internal/calls"
	"call-app/internal/e2eekeys"
)

// device registers keys for a user and returns the device id.
func (r *rig) device(u user, n int) string {
	r.t.Helper()
	id := fmt.Sprintf("00000000-0000-4000-8000-%012d", n)
	pub := func() []byte {
		k, err := ecdh.P256().GenerateKey(rand.Reader)
		if err != nil {
			r.t.Fatal(err)
		}
		return k.PublicKey().Bytes()
	}
	if err := e2eekeys.NewService(r.pool).Register(context.Background(), u.id, e2eekeys.Key{DeviceID: id, ECDH: pub(), Sign: pub()}); err != nil {
		r.t.Fatal(err)
	}
	return id
}

// encrypting opens a socket of an app that can encrypt.
func (r *rig) encrypting(u user, device string) (*phone, msg) {
	r.t.Helper()
	p := r.dial()
	p.send(msg{"type": "hello", "access_token": u.token, "caps": []string{"group", "e2ee"}, "device_id": device})
	return p, p.expect("hello.ok")
}

func e2eeRig(t *testing.T, n int) (*crew, []string) {
	t.Helper()
	r := newRig(t)
	r.srv.GroupCalls, r.srv.E2EE = true, true
	r.withMedia()
	c := &crew{r: r, host: r.user("hosty")}
	devices := []string{r.device(c.host, 0)}
	c.hp, _ = r.encrypting(c.host, devices[0])
	for i := 0; i < n; i++ {
		u := r.user(fmt.Sprintf("guest%d", i))
		r.link(c.host, u)
		d := r.device(u, i+1)
		p, _ := r.encrypting(u, d)
		c.people, c.phones, devices = append(c.people, u), append(c.phones, p), append(devices, d)
	}
	return c, devices
}

func deviceOf(snap msg, userID string) string {
	for _, p := range snap["participants"].([]any) {
		if m := p.(map[string]any); m["user_id"] == userID {
			d, _ := m["device_id"].(string)
			return d
		}
	}
	return ""
}

const envelope = "c2VhbGVkLWNhbGwta2V5"

func TestAGroupCallKeyIsOnlyPassedOnBetweenPeopleWhoAreIn(t *testing.T) {
	c, dev := e2eeRig(t, 3)
	callID := c.startGroup(2) // guest2 is not invited
	if a := c.hp.expect("call.accepted"); a["e2ee"] != true {
		t.Fatalf("the host's ticket: %v", a)
	}

	// an invited person who has not answered is not in: no key for them yet
	c.phones[0].send(msg{"type": "call.key.request", "id": "early", "call_id": callID})
	if e := c.phones[0].expect("error"); e["code"] != "not_found" {
		t.Fatalf("%v", e)
	}
	c.phones[0].send(msg{"type": "call.accept", "id": "acc", "call_id": callID})
	c.phones[0].expect("call.state")
	snap := c.phones[0].expect("call.participants")
	if snap["e2ee"] != true || deviceOf(snap, c.host.id) != dev[0] || deviceOf(snap, c.people[0].id) != dev[1] {
		t.Fatalf("the snapshot names the devices: %v", snap)
	}
	if a := c.phones[0].expect("call.accepted"); a["e2ee"] != true {
		t.Fatalf("%v", a)
	}
	c.hp.expect("call.participants")

	c.phones[0].send(msg{"type": "call.key.request", "id": "ask", "call_id": callID})
	need := c.hp.expect("call.key.needed")
	if need["device_id"] != dev[1] || need["user_id"] != c.people[0].id {
		t.Fatalf("%v", need)
	}
	c.hp.send(msg{"type": "call.key.send", "id": "s", "call_id": callID, "epoch": 0, "to": []msg{
		{"device_id": dev[1], "envelope": envelope},
		{"device_id": dev[3], "envelope": envelope}, // not in the call: skipped
	}})
	got := c.phones[0].expect("call.key")
	if got["envelope"] != envelope || got["from_device"] != dev[0] || got["from_user_id"] != c.host.id || got["epoch"] != float64(0) {
		t.Fatalf("%v", got)
	}

	// somebody outside the call can neither ask nor send, and nothing reaches them
	c.phones[2].send(msg{"type": "call.key.request", "id": "x", "call_id": callID})
	if e := c.phones[2].expect("error"); e["code"] != "not_found" {
		t.Fatalf("%v", e)
	}
	c.phones[2].send(msg{"type": "call.key.send", "id": "y", "call_id": callID, "epoch": 1, "to": []msg{{"device_id": dev[1], "envelope": envelope}}})
	if e := c.phones[2].expect("error"); e["code"] != "not_found" {
		t.Fatalf("%v", e)
	}
	c.phones[0].send(msg{"type": "call.key.send", "id": "big", "call_id": callID, "epoch": 1, "to": []msg{{"device_id": dev[0], "envelope": strings.Repeat("a", 1100)}}})
	if e := c.phones[0].expect("error"); e["code"] != "bad_request" {
		t.Fatalf("%v", e)
	}

	// T-E2EE-03: what the server keeps about the relay names the devices and the epoch, never the content
	var detail string
	if err := c.r.pool.QueryRow(context.Background(), "SELECT detail FROM call_events WHERE call_id = $1 AND kind = 'key_relayed'", callID).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	if detail != fmt.Sprintf("from=%s to=%s epoch=0", dev[0], dev[1]) {
		t.Fatalf("%q", detail)
	}
}

// T-E2EE-06: nothing turns an encrypted call into a plain one.
func TestAnAppThatCannotEncryptNeverGetsIntoAnEncryptedCall(t *testing.T) {
	c, _ := e2eeRig(t, 3)
	c.r.srv.LinkKey = calls.NewLinkKey([]byte("a test secret that is long enough"))
	callID := c.startGroup(2)
	c.hp.expect("call.accepted")

	// the invited person answers from an app without the capability
	old, hello := c.r.onlineWith(c.people[0], "group")
	if !strings.Contains(fmt.Sprint(hello["server_caps"]), "e2ee") {
		t.Fatalf("%v", hello)
	}
	old.send(msg{"type": "call.accept", "id": "a", "call_id": callID})
	if e := old.expect("error"); e["code"] != "e2ee_required" {
		t.Fatalf("%v", e)
	}
	// nor is such a person invited
	c.r.onlineWith(c.people[2], "group")
	c.hp.send(msg{"type": "call.invite", "id": "i", "call_id": callID, "user_id": c.people[2].id})
	if e := c.hp.expect("error"); e["code"] != "e2ee_required" {
		t.Fatalf("%v", e)
	}

	c.hp.send(msg{"type": "call.link", "id": "l", "call_id": callID, "action": "on"})
	link := c.hp.expect("call.link")["link"].(string)
	stranger := c.r.user("linkfriend")
	plain, _ := c.r.onlineWith(stranger, "group")
	joinLink(plain, link)
	if e := plain.expect("error"); e["code"] != "e2ee_required" {
		t.Fatalf("%v", e)
	}

	// and the database refuses to change the setting
	if _, err := c.r.pool.Exec(context.Background(), "UPDATE calls SET e2ee = false WHERE id = $1", callID); err == nil {
		t.Fatal("a call was downgraded")
	}
}

func TestACallIsEncryptedOnlyWhenEveryoneCanAndTheFlagIsOn(t *testing.T) {
	r := newRig(t)
	a, b := r.user("alpha"), r.user("bravo")
	r.link(a, b)
	da := r.device(a, 1)
	encrypted := func(callID string) (on bool) {
		t.Helper()
		if err := r.pool.QueryRow(context.Background(), "SELECT e2ee FROM calls WHERE id = $1", callID).Scan(&on); err != nil {
			t.Fatal(err)
		}
		return on
	}
	ap, hello := r.encrypting(a, da)
	if fmt.Sprint(hello["server_caps"]) != "[]" {
		t.Fatalf("flag off: %v", hello)
	}
	start := func(id string, extra msg) string {
		t.Helper()
		m := msg{"type": "call.start", "id": id, "to_user_id": b.id}
		for k, v := range extra {
			m[k] = v
		}
		ap.send(m)
		callID := ap.expect("call.state")["call_id"].(string)
		ap.send(msg{"type": "call.cancel", "id": "c" + id, "call_id": callID})
		ap.expect("call.state")
		return callID
	}

	db := r.device(b, 2)
	if encrypted(start("off", nil)) {
		t.Fatal("encrypted with the flag off")
	}
	r.srv.E2EE = true
	if !encrypted(start("away", nil)) {
		t.Fatal("somebody away with registered keys counts as able")
	}
	if encrypted(start("opted-out", msg{"e2ee": false})) {
		t.Fatal("encrypted although the app asked for a plain call")
	}
	r.onlineWith(b) // b is here, with an app that cannot
	if encrypted(start("old-app", nil)) {
		t.Fatal("encrypted for an app that cannot")
	}

	// a 1:1 call that is encrypted tells each side who leads and which device the other is on
	bp, _ := r.encrypting(b, db)
	ap.send(msg{"type": "call.start", "id": "go", "to_user_id": b.id})
	callID := ap.expect("call.state")["call_id"].(string)
	bp.expect("call.incoming")
	bp.send(msg{"type": "call.key.request", "id": "ringing", "call_id": callID})
	if e := bp.expect("error"); e["code"] != "not_found" {
		t.Fatalf("no key before the call is answered: %v", e)
	}
}
