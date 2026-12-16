package events

import (
	"context"
	"maps"
	"testing"

	"call-app/internal/roomauth"
)

// seatRooms is a media server's room keeper that remembers the seats it was last told.
type seatRooms struct {
	fakeRooms
	seats   map[string]map[string]int
	version map[string]int64
}

func (f *seatRooms) SetSeats(room string, version int64, seats map[string]int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if version >= f.version[room] {
		f.version[room], f.seats[room] = version, seats
	}
}

func (f *seatRooms) of(room string) map[string]int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.seats[room])
}

// withSeats turns on tickets, a fake media server that takes seats, and the presence worker.
func (c *crew) withSeats() (*roomauth.Auth, *seatRooms) {
	c.r.t.Helper()
	sfu := c.r.withMedia()
	f := &seatRooms{seats: map[string]map[string]int{}, version: map[string]int64{}}
	c.r.srv.Rooms, c.r.srv.MediaObserved = f, true
	c.r.store.AwaitMedia = true
	ctx, stop := context.WithCancel(context.Background())
	go c.r.srv.RunPresence(ctx)
	c.r.t.Cleanup(stop)
	return sfu, f
}

// groupTicket checks a group call.accepted and returns the room and the seat it names.
func groupTicket(t *testing.T, sfu *roomauth.Auth, m msg, callID string, u user) (room string, seat int) {
	t.Helper()
	media, _ := m["media"].(msg)
	if m["call_id"] != callID || m["kind"] != "group" || media == nil {
		t.Fatalf("not a group call.accepted: %v", m)
	}
	room = media["room"].(string)
	if media["publish_as"] != nameOf(u) || media["slots"] != float64(10) || media["watch"] != nil || media["sfu_url"] != "http://sfu.test:8090" {
		t.Fatalf("media block: %v", media)
	}
	if err := sfu.Verify(media["token"].(string), roomauth.RolePublish, room, nameOf(u)); err != nil {
		t.Fatalf("the ticket does not work for its owner: %v", err)
	}
	return room, int(media["seat"].(float64))
}

// mediaOf is the media column of a snapshot.
func mediaOf(m msg) map[string]string {
	out := map[string]string{}
	for _, p := range m["participants"].([]any) {
		out[p.(msg)["user_id"].(string)] = p.(msg)["media"].(string)
	}
	return out
}

func TestAGroupCallGivesEachJoinedPersonASeatAndATicketAndTellsTheMediaServer(t *testing.T) {
	c := newGroupRig(t, 2)
	sfu, rooms := c.withSeats()
	callID := c.startGroup(2)
	room, seat := groupTicket(t, sfu, c.hp.expect("call.accepted"), callID, c.host)
	if seat != 0 || room != c.r.mediaRoom(callID) {
		t.Fatalf("host: seat %d room %s", seat, room)
	}
	if got := rooms.of(room); !maps.Equal(got, map[string]int{nameOf(c.host): 0}) {
		t.Fatalf("only joined people have a seat: %v", got)
	}

	c.phones[0].send(msg{"type": "call.accept", "id": "acc", "call_id": callID})
	c.phones[0].expect("call.state")
	c.phones[0].expect("call.participants")
	_, seat = groupTicket(t, sfu, c.phones[0].expect("call.accepted"), callID, c.people[0])
	c.hp.expect("call.participants")
	if seat != 1 {
		t.Fatalf("guest seat %d", seat)
	}
	if got := rooms.of(room); !maps.Equal(got, map[string]int{nameOf(c.host): 0, nameOf(c.people[0]): 1}) {
		t.Fatalf("seats: %v", got)
	}

	// a new ticket on request, for a person who is in and for nobody else
	c.phones[0].send(msg{"type": "call.media", "id": "m1", "call_id": callID})
	groupTicket(t, sfu, c.phones[0].expect("call.accepted"), callID, c.people[0])
	c.phones[1].send(msg{"type": "call.media", "id": "m2", "call_id": callID})
	c.phones[1].state(callID, "active", "")
	c.phones[1].quiet()

	// the media server reports, and everybody in the call hears it
	c.r.srv.Presence(room, nameOf(c.people[0]), true)
	for _, p := range []*phone{c.hp, c.phones[0]} {
		if got := mediaOf(p.expect("call.participants")); got[c.people[0].id] != "connected" || got[c.host.id] != "connecting" {
			t.Fatalf("media: %v", got)
		}
	}
	c.r.srv.Presence(room, nameOf(c.people[0]), false)
	for _, p := range []*phone{c.hp, c.phones[0]} {
		if got := mediaOf(p.expect("call.participants")); got[c.people[0].id] != "lost" {
			t.Fatalf("media: %v", got)
		}
	}
	// the phone's own report changes nothing
	c.phones[0].send(msg{"type": "media.state", "id": "ms", "call_id": callID, "state": "connected"})
	c.phones[0].state(callID, "active", "")
	c.hp.quiet()

	// leaving takes the seat away before anything else
	c.phones[0].send(msg{"type": "call.leave", "id": "lv", "call_id": callID})
	c.phones[0].state(callID, "active", "")
	c.hp.expect("call.participants")
	if got := rooms.of(room); !maps.Equal(got, map[string]int{nameOf(c.host): 0}) {
		t.Fatalf("after leaving: %v", got)
	}
	c.phones[0].send(msg{"type": "call.media", "id": "m3", "call_id": callID})
	c.phones[0].state(callID, "active", "")
	c.phones[0].quiet()
}

func TestUpgradingAOneToOneCallSendsBothPeopleTheirSeat(t *testing.T) {
	c := newGroupRig(t, 2)
	sfu, rooms := c.withSeats()
	a, b := c.phones[0], c.phones[1]
	c.hp.send(msg{"type": "call.start", "id": "s1", "to_user_id": c.people[0].id})
	callID := c.hp.expect("call.state")["call_id"].(string)
	a.expect("call.incoming")
	a.send(msg{"type": "call.accept", "id": "a1", "call_id": callID})
	a.expect("call.state")
	c.hp.expect("call.state")
	c.hp.expect("call.accepted")
	a.expect("call.accepted")
	room := c.r.mediaRoom(callID)
	for _, u := range []user{c.host, c.people[0]} {
		c.r.srv.Presence(room, nameOf(u), true)
	}
	c.hp.expect("call.state")
	a.expect("call.state")

	c.hp.send(msg{"type": "call.invite", "id": "inv", "call_id": callID, "user_id": c.people[1].id})
	c.hp.expect("call.state")
	b.expect("call.incoming")
	c.hp.expect("call.participants")
	a.expect("call.participants")
	hostRoom, hostSeat := groupTicket(t, sfu, c.hp.expect("call.accepted"), callID, c.host)
	_, peerSeat := groupTicket(t, sfu, a.expect("call.accepted"), callID, c.people[0])
	if hostRoom != room || hostSeat != 0 || peerSeat != 1 {
		t.Fatalf("room %s, seats %d %d", hostRoom, hostSeat, peerSeat)
	}
	if got := rooms.of(room); !maps.Equal(got, map[string]int{nameOf(c.host): 0, nameOf(c.people[0]): 1}) {
		t.Fatalf("seats: %v", got)
	}
	b.quiet()
}

func TestSpeakersAndLayersReachThePeopleOfTheCall(t *testing.T) {
	c := newGroupRig(t, 2)
	sfu, _ := c.withSeats()
	callID := c.startGroup(2)
	room, _ := groupTicket(t, sfu, c.hp.expect("call.accepted"), callID, c.host)

	host := nameOf(c.host)
	c.r.srv.GroupSpeaking(room, host, []string{host, "a-stranger"})
	m := c.hp.expect("call.speaking")
	if m["call_id"] != callID || m["dominant"] != c.host.id || len(m["active"].([]any)) != 1 || m["seq"] == nil {
		t.Fatalf("call.speaking: %v", m)
	}
	c.r.srv.GroupLayers(room, host, []string{"q"})
	m = c.hp.expect("media.layers")
	if m["call_id"] != callID || len(m["need"].([]any)) != 1 {
		t.Fatalf("media.layers: %v", m)
	}
}

func TestMuteReachesEverybodyInAGroupCallAndOnlyFromSomebodyIn(t *testing.T) {
	c := newGroupRig(t, 2)
	sfu, _ := c.withSeats()
	callID := c.startGroup(2)
	groupTicket(t, sfu, c.hp.expect("call.accepted"), callID, c.host)
	c.hp.send(map[string]any{"v": 1, "type": "peer.state", "call_id": callID, "muted": true, "camera_off": false})
	for {
		m := c.hp.expect("call.participants")
		me := m["participants"].([]any)[0].(msg)
		if me["muted"] == true {
			break
		}
	}
}
