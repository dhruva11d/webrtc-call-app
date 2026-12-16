package netpath

import (
	"testing"

	"github.com/pion/webrtc/v4"
)

// T-NET-02, the limit: a person counts once however many connections they have, and leaving makes room.
func TestOnlySoManyPeopleAreOnTCPAtOnce(t *testing.T) {
	defer Close()
	uplink, downlink, other := &webrtc.PeerConnection{}, &webrtc.PeerConnection{}, &webrtc.PeerConnection{}
	mu.Lock()
	most = 1
	mu.Unlock()
	if !claim("r/a", uplink) || !claim("r/a", downlink) {
		t.Fatal("one person with two connections was refused")
	}
	if claim("r/b", other) {
		t.Fatal("a second person got in above the limit")
	}
	release("r/a", uplink)
	if claim("r/b", other) {
		t.Fatal("a person still on their other connection was not counted")
	}
	release("r/a", downlink)
	if !claim("r/b", other) || People() != 1 {
		t.Fatal("leaving did not make room")
	}
}
