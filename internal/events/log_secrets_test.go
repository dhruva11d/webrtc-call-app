package events

import (
	"bytes"
	"log"
	"os"
	"strings"
	"sync"
	"testing"

	"call-app/internal/calls"
)

type logCapture struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logCapture) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logCapture) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// T-SEC-06 and T-E2EE-10: a whole encrypted group call, with a join link, a key passed on and a removal, leaves no login
// token, media ticket, link or key envelope in anything the server logs. The refused requests are part of the script:
// error paths are where a secret is most easily printed.
func TestAWholeEncryptedCallLeavesNoSecretInTheLog(t *testing.T) {
	captured := &logCapture{}
	log.SetOutput(captured)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	c, dev := e2eeRig(t, 3)
	c.r.srv.LinkKey = calls.NewLinkKey([]byte("a test secret that is long enough"))
	secrets := map[string]string{}
	ticketOf := func(who string, m msg) {
		t.Helper()
		token, _ := m["media"].(map[string]any)["token"].(string)
		if token == "" {
			t.Fatalf("no media ticket for %s: %v", who, m)
		}
		secrets[who+"'s media ticket"] = token
	}
	secrets["the host's login token"] = c.host.token
	secrets["a guest's login token"] = c.people[0].token

	callID := c.startGroup(2) // the third person comes in by the link
	ticketOf("the host", c.hp.expect("call.accepted"))
	guest := c.phones[0]
	guest.send(msg{"type": "call.accept", "id": "acc", "call_id": callID})
	guest.expect("call.state")
	guest.expect("call.participants")
	ticketOf("a guest", guest.expect("call.accepted"))
	c.hp.expect("call.participants")

	sealed := "ZW52ZWxvcGUtdGhhdC1tdXN0LW5ldmVyLWJlLWxvZ2dlZA"
	secrets["a key envelope"] = sealed
	guest.send(msg{"type": "call.key.request", "id": "ask", "call_id": callID})
	c.hp.expect("call.key.needed")
	c.hp.send(msg{"type": "call.key.send", "id": "s", "call_id": callID, "epoch": 0, "to": []msg{{"device_id": dev[1], "envelope": sealed}}})
	guest.expect("call.key")
	tooBig := sealed + strings.Repeat("x", 1100)
	guest.send(msg{"type": "call.key.send", "id": "big", "call_id": callID, "epoch": 1, "to": []msg{{"device_id": dev[0], "envelope": tooBig}}})
	guest.expect("error")

	c.hp.send(msg{"type": "call.link", "id": "l", "call_id": callID, "action": "on"})
	link := c.hp.expect("call.link")["link"].(string)
	_, linkToken, found := strings.Cut(link, ".")
	if !found || linkToken == "" {
		t.Fatal("the link has no token part")
	}
	secrets["the join link's token"] = linkToken

	late := c.phones[2]
	joinLink(late, callID+"."+linkToken[:len(linkToken)-2]+"__")
	late.expect("error")
	joinLink(late, link)
	for m := late.next(); ; m = late.next() {
		if m["type"] == "call.accepted" {
			ticketOf("the person from the link", m)
			break
		}
		if m["type"] == "error" {
			t.Fatalf("joining by the link: %v", m)
		}
	}

	c.hp.send(msg{"type": "call.remove", "id": "rm", "call_id": callID, "user_id": c.people[2].id})
	for m := late.next(); m["type"] != "call.removed"; m = late.next() {
	}
	joinLink(late, link)
	for m := late.next(); m["type"] != "error"; m = late.next() {
	}
	c.hp.send(msg{"type": "call.end_all", "id": "end", "call_id": callID})
	for m := guest.next(); !(m["type"] == "call.state" && m["state"] == "ended"); m = guest.next() {
	}

	log.Print("the capture is listening")
	out := captured.String()
	if !strings.Contains(out, "the capture is listening") {
		t.Fatal("the log was not captured, so this test proves nothing")
	}
	for what, secret := range secrets {
		if strings.Contains(out, secret) {
			t.Errorf("%s is in the log", what)
		}
	}
}
