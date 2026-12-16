package events

import (
	"strings"
	"testing"

	"call-app/internal/calls"
)

// accept has guest i answer the call, and reads what the host and the guest are told about it.
func (c *crew) accept(callID string, i int) {
	c.r.t.Helper()
	c.phones[i].send(msg{"type": "call.accept", "id": "acc", "call_id": callID})
	c.phones[i].expect("call.state")
	c.phones[i].expect("call.participants")
	c.hp.expect("call.participants")
	for j := 0; j < i; j++ {
		c.phones[j].expect("call.participants")
	}
}

func (c *crew) link(callID, action string) msg {
	c.r.t.Helper()
	c.hp.send(msg{"type": "call.link", "id": "k-" + action, "call_id": callID, "action": action})
	return c.hp.expect("call.link")
}

func joinLink(p *phone, link string) {
	callID, token, _ := strings.Cut(link, ".")
	p.send(msg{"type": "call.join", "id": "j", "call_id": callID, "link_token": token})
}

func TestOnlyTheHostRemovesEndsOrSharesAndARemovedPersonStaysOut(t *testing.T) {
	c := newGroupRig(t, 3)
	c.r.srv.LinkKey = calls.NewLinkKey([]byte("a test secret that is long enough"))
	c.r.srv.PublicWebURL = "https://web.example/"
	callID := c.startGroup(2)
	c.accept(callID, 0)
	c.accept(callID, 1)

	// a member who is not the host
	for _, m := range []msg{
		{"type": "call.remove", "id": "n1", "call_id": callID, "user_id": c.people[1].id},
		{"type": "call.end_all", "id": "n2", "call_id": callID},
		{"type": "call.link", "id": "n3", "call_id": callID, "action": "on"},
	} {
		c.phones[0].send(m)
		if e := c.phones[0].expect("error"); e["code"] != "not_host" {
			t.Fatalf("%v: %v", m["type"], e)
		}
	}
	// a stranger to the call learns nothing
	c.phones[2].send(msg{"type": "call.end_all", "id": "s1", "call_id": callID})
	if e := c.phones[2].expect("error"); e["code"] != "not_found" {
		t.Fatalf("%v", e)
	}

	on := c.link(callID, "on")
	link := on["link"].(string)
	if on["url"] != "https://web.example/join#"+link || !strings.HasPrefix(link, callID+".") {
		t.Fatalf("%v", on)
	}

	c.hp.send(msg{"type": "call.remove", "id": "r1", "call_id": callID, "user_id": c.people[1].id})
	c.hp.expect("call.state")
	c.hp.expect("call.participants")
	if snap := c.phones[0].expect("call.participants"); people(snap)[c.people[1].id] != "" {
		t.Fatalf("%v", people(snap))
	}
	if out := c.phones[1].expect("call.removed"); out["call_id"] != callID {
		t.Fatalf("%v", out)
	}
	joinLink(c.phones[1], link)
	if e := c.phones[1].expect("error"); e["code"] != "removed" {
		t.Fatalf("the link does not undo a removal: %v", e)
	}
	c.phones[0].send(msg{"type": "call.invite", "id": "i1", "call_id": callID, "user_id": c.people[1].id})
	if e := c.phones[0].expect("error"); e["code"] != "removed" && e["code"] != "not_connected" {
		t.Fatalf("nor does a member's invite: %v", e)
	}

	c.hp.send(msg{"type": "call.end_all", "id": "e1", "call_id": callID})
	c.hp.state(callID, "ended", "host_ended")
	c.phones[0].state(callID, "ended", "host_ended")
	joinLink(c.phones[2], link)
	if e := c.phones[2].expect("error"); e["code"] != "link_invalid" {
		t.Fatalf("an ended call has no link: %v", e)
	}
}

func TestOnlyTheRightLinkThatIsOnLetsAPersonIn(t *testing.T) {
	c := newGroupRig(t, 3)
	c.r.srv.LinkKey = calls.NewLinkKey([]byte("a test secret that is long enough"))
	callID := c.startGroup(2)
	c.accept(callID, 0)
	stranger := c.r.user("linked")
	p, _ := c.r.onlineWith(stranger, "group")

	refused := func(link, why string) {
		t.Helper()
		joinLink(p, link)
		if e := p.expect("error"); e["code"] != "link_invalid" {
			t.Fatalf("%s: %v", why, e)
		}
	}
	old := c.link(callID, "on")["link"].(string)
	refused(callID+".AAAAAAAAAAAAAAAAAAAAAAAAAA", "a guess")
	fresh := c.link(callID, "reset")["link"].(string)
	refused(old, "the link from before the reset")
	if off := c.link(callID, "off"); off["enabled"] != false || off["link"] != nil {
		t.Fatalf("%v", off)
	}
	refused(fresh, "switched off")
	fresh = c.link(callID, "on")["link"].(string)

	joinLink(p, fresh)
	if st := p.expect("call.state"); st["state"] != "active" || st["kind"] != "group" {
		t.Fatalf("%v", st)
	}
	if snap := p.expect("call.participants"); people(snap)[stranger.id] != "joined" {
		t.Fatalf("%v", people(snap))
	}
	for _, other := range []*phone{c.hp, c.phones[0]} {
		if snap := other.expect("call.participants"); people(snap)[stranger.id] != "joined" {
			t.Fatalf("%v", people(snap))
		}
	}
}
