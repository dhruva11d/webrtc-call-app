package simulcast

import (
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"call-app/internal/netpath"
)

// clientNetworks is what the headless people in these tests may use.
var clientNetworks = []webrtc.NetworkType{webrtc.NetworkTypeUDP4}

// T-NET-01 and T-NET-02: a person who can only use TCP sends and receives, gets the small picture whatever they ask
// for, and one TCP person too many is refused.
func TestAPersonWithoutUDPJoinsOverTCPAndTooManyAreRefused(t *testing.T) {
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{})
	if err != nil {
		t.Fatal(err)
	}
	netpath.Serve(ln, 1)
	defer netpath.Close()
	s, room := newSFU(t), freshRoom(t)
	SetSeats(room, 1, map[string]int{"a": 0, "b": 1, "c": 2})
	s.publish(room, "a", 'a', false)

	clientNetworks = []webrtc.NetworkType{webrtc.NetworkTypeTCP4}
	defer func() { clientNetworks = []webrtc.NetworkType{webrtc.NetworkTypeUDP4} }()
	s.publish(room, "b", 'b', false)
	b := s.watch(room, "b")
	waitFor(t, "picture and voice over tcp", 20*time.Second, func() bool {
		return b.videoCount(0) > 20 && b.voiceFrom(0, 'a') > 20
	})
	if netpath.People() != 1 {
		t.Fatalf("%d people counted on tcp, want 1 for two connections", netpath.People())
	}
	d := rooms.findDown(b.id)
	if code := b.want(wantEntry{Seat: 0, Tier: "full"}); code >= 300 {
		t.Fatalf("want: %d", code)
	}
	d.mu.Lock()
	onTCP, target := d.tcp, d.target[0]
	d.mu.Unlock()
	if !onTCP || target != "q" {
		t.Fatalf("tcp %v, layer %q: want the small picture over tcp", onTCP, target)
	}

	third := downlinkOffer(t)
	code, body, _ := s.post("/simulcast-down?room="+room+"&user=c", s.token(room, "c"), offerOf(t, third))
	if code != 200 {
		t.Fatalf("downlink: %d %s", code, body)
	}
	var answer webrtc.SessionDescription
	if err := json.Unmarshal(body, &answer); err != nil {
		t.Fatal(err)
	}
	if err := third.SetRemoteDescription(answer); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the second tcp person to be refused", 20*time.Second, func() bool {
		st := third.ConnectionState()
		return st == webrtc.PeerConnectionStateFailed || st == webrtc.PeerConnectionStateClosed ||
			st == webrtc.PeerConnectionStateDisconnected
	})

	b.pc.Close()
}
