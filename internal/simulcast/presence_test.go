// validate:allow M05 the test makes connections only to check they get closed; nothing here keeps a peer in a room
package simulcast

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

type reports struct {
	mu  sync.Mutex
	got []string
}

func (r *reports) add(room, user string, up bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, fmt.Sprintf("%s/%s/%v", room, user, up))
}

func (r *reports) take() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.got
	r.got = nil
	return out
}

func presenceRig() (*roomSet, *reports) {
	rs := newRooms()
	rep := &reports{}
	rs.report = rep.add
	return rs, rep
}

func want(t *testing.T, rep *reports, expected ...string) {
	t.Helper()
	got := rep.take()
	if fmt.Sprint(got) != fmt.Sprint(expected) && !(len(got) == 0 && len(expected) == 0) {
		t.Fatalf("want %v, got %v", expected, got)
	}
}

func TestAPublisherIsPresentWhileItSendsAndGoneAfterSilence(t *testing.T) {
	rs, rep := presenceRig()
	r, _ := rs.claim("call", "alice")
	pc := &webrtc.PeerConnection{}
	r.startPublisher(pc)
	silence := 3 * time.Second

	rs.scan(time.Now(), silence)
	want(t, rep) // connected but no packet yet: not present
	r.touch()
	rs.scan(time.Now(), silence)
	want(t, rep, "call/alice/true")
	rs.scan(time.Now().Add(2*time.Second), silence)
	want(t, rep) // a short quiet moment is not a loss
	rs.scan(time.Now().Add(4*time.Second), silence)
	want(t, rep, "call/alice/false")
	rs.scan(time.Now().Add(9*time.Second), silence)
	want(t, rep) // already reported once: not repeated
	r.touch()
	rs.scan(time.Now(), silence)
	want(t, rep, "call/alice/true") // media came back
}

func TestAClosedConnectionIsReportedAtOnceAndOnlyOnce(t *testing.T) {
	rs, rep := presenceRig()
	r, _ := rs.claim("call", "alice")
	pc := &webrtc.PeerConnection{}
	r.startPublisher(pc)
	r.touch()
	rs.scan(time.Now(), time.Second)
	want(t, rep, "call/alice/true")

	if !r.publisherGone(pc) {
		t.Fatal("closing the live publisher must be reported")
	}
	if r.publisherGone(pc) {
		t.Fatal("it must not be reported twice")
	}
	rs.scan(time.Now(), time.Second)
	want(t, rep) // the scan agrees: nothing more to say
}

func TestAnOldConnectionClosingAfterAReconnectDoesNotMakeTheNewOneLookGone(t *testing.T) {
	rs, rep := presenceRig()
	r, _ := rs.claim("call", "alice")
	oldPC, newPC := &webrtc.PeerConnection{}, &webrtc.PeerConnection{}
	r.startPublisher(oldPC)
	r.touch()
	rs.scan(time.Now(), 3*time.Second)
	want(t, rep, "call/alice/true")

	r.startPublisher(newPC) // the phone changed network and joined again
	if r.publisherGone(oldPC) {
		t.Fatal("the old connection is not the publisher any more: its closing says nothing about alice")
	}
	rs.scan(time.Now(), 3*time.Second)
	want(t, rep, "call/alice/false") // honest: no packets yet on the new connection
	r.touch()
	rs.scan(time.Now(), 3*time.Second)
	want(t, rep, "call/alice/true")
}

func TestOnlyPublishersAreWatchedNotViewersAskingForNames(t *testing.T) {
	rs, rep := presenceRig()
	rs.get("call", "someone") // a viewer asked for this name; nobody published
	rs.scan(time.Now(), time.Second)
	want(t, rep)
}

func TestClosingARoomClosesEveryConnectionInItAndForgetsOnlyThatRoom(t *testing.T) {
	rs := newRooms()
	api := webrtc.NewAPI()
	newPC := func() *webrtc.PeerConnection {
		pc, err := api.NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { pc.Close() })
		return pc
	}
	pub, viewer, other, audioOnly := newPC(), newPC(), newPC(), newPC()

	alice, _ := rs.claim("call1", "alice")
	alice.startPublisher(pub)
	alice.setLayer("f", &simLayer{pc: pub})
	alice.subs["v1"] = &simSub{id: "v1", pc: viewer}
	carol, _ := rs.claim("call1", "carol")
	carol.startPublisher(audioOnly) // sends audio only: it has a connection but no video layer
	bob, _ := rs.claim("call2", "bob")
	bob.startPublisher(other)
	bob.setLayer("f", &simLayer{pc: other})

	if n := rs.closeRoom("call1"); n != 2 {
		t.Fatalf("want two registries closed, got %d", n)
	}
	for name, pc := range map[string]*webrtc.PeerConnection{"publisher": pub, "viewer": viewer, "audio-only publisher": audioOnly} {
		if pc.ConnectionState() != webrtc.PeerConnectionStateClosed {
			t.Fatalf("%s is %s: it must be closed", name, pc.ConnectionState())
		}
	}
	if other.ConnectionState() == webrtc.PeerConnectionStateClosed {
		t.Fatal("another room's connection must be left alone")
	}
	rs.mu.Lock()
	_, stillThere := rs.regs["call1/alice"]
	_, otherThere := rs.regs["call2/bob"]
	rs.mu.Unlock()
	if stillThere || !otherThere {
		t.Fatalf("call1 must be forgotten (%v) and call2 kept (%v)", stillThere, otherThere)
	}
	if n := rs.closeRoom("call1"); n != 0 {
		t.Fatalf("closing a room twice must be harmless, got %d", n)
	}
}
