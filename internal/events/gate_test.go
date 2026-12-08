// validate:allow M06 every headless publisher makes exactly one offer, so offers cannot overlap
// validate:allow M13 the publishers send audio only: there is no video to freeze, so no PLI to answer
package events

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"call-app/internal/auth"
	"call-app/internal/calls"
	"call-app/internal/db/dbtest"
	"call-app/internal/roomauth"
	"call-app/internal/simulcast"
)

// newMediaRig is the real call server: the same wiring cmd/api uses, with the SFU in the same process.
func newMediaRig(t *testing.T) *rig {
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
	r.http = httptest.NewUnstartedServer(mux)
	ctx, stop := context.WithCancel(context.Background())
	rooms, err := MountMedia(mux, r.srv, MediaOptions{Secret: mediaSecret, SFUURL: "http://" + r.http.Listener.Addr().String(), LogDir: t.TempDir()}, ctx)
	if err != nil {
		t.Fatal(err)
	}
	r.http.Start()
	go (&Sweeper{Calls: r.store, Notify: r.hub, Rooms: rooms, Every: 200 * time.Millisecond}).Run(ctx)
	t.Cleanup(func() {
		stop()
		r.http.Close()
		simulcast.SetRoomCapacity(0)
	})
	return r
}

// publisher is a headless phone: one Opus track sent to the SFU, as a real phone sends its microphone.
type publisher struct {
	pc     *webrtc.PeerConnection
	paused atomic.Bool
	stop   chan struct{}
	state  chan webrtc.PeerConnectionState
}

// join sends an offer to the SFU with the ticket in the header and returns the SFU's HTTP status.
func join(t *testing.T, sfuURL, room, as, ticket string) (*publisher, int) {
	t.Helper()
	engine := &webrtc.MediaEngine{}
	if err := engine.RegisterDefaultCodecs(); err != nil {
		t.Fatal(err)
	}
	pc, err := webrtc.NewAPI(webrtc.WithMediaEngine(engine)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	p := &publisher{pc: pc, stop: make(chan struct{}), state: make(chan webrtc.PeerConnectionState, 16)}
	t.Cleanup(func() { close(p.stop); pc.Close() })
	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) { p.state <- s })

	track, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "audio", "mic")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pc.AddTrack(track); err != nil {
		t.Fatal(err)
	}
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gathered

	body, _ := json.Marshal(pc.LocalDescription())
	req, _ := http.NewRequest("POST", sfuURL+"/simulcast?room="+room+"&user="+as, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+ticket)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode
	}
	var answer webrtc.SessionDescription
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		t.Fatal(err)
	}
	if err := pc.SetRemoteDescription(answer); err != nil {
		t.Fatal(err)
	}
	go func() {
		var seq uint16
		var ts uint32
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-p.stop:
				return
			case <-tick.C:
				if p.paused.Load() {
					continue
				}
				seq++
				ts += 960
				track.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: seq, Timestamp: ts}, Payload: []byte{0xf8, 0xff, 0xfe}})
			}
		}
	}()
	return p, http.StatusOK
}

// within waits up to d for a call.state and returns how long it took.
func (p *phone) within(d time.Duration, callID, state, reason string) time.Duration {
	p.t.Helper()
	start := time.Now()
	deadline := time.After(d)
	for {
		select {
		case m, ok := <-p.in:
			if !ok {
				p.t.Fatalf("the socket closed while waiting for %s", state)
			}
			if m["type"] == "call.state" && m["call_id"] == callID {
				got, _ := m["end_reason"].(string)
				if m["state"] != state || got != reason {
					p.t.Fatalf("want %s/%s, got %v", state, reason, m)
				}
				return time.Since(start)
			}
		case <-deadline:
			p.t.Fatalf("no call.state %s within %v", state, d)
		}
	}
}

func (p *publisher) waitFor(t *testing.T, d time.Duration, states ...webrtc.PeerConnectionState) webrtc.PeerConnectionState {
	t.Helper()
	deadline := time.After(d)
	for {
		select {
		case s := <-p.state:
			for _, want := range states {
				if s == want {
					return s
				}
			}
		case <-deadline:
			t.Fatalf("connection never reached %v", states)
		}
	}
}

// The gate of phase P3: a headless two-client call through the new flow, a third join refused, and the
// other side told within 5 seconds when a person's media goes away.
func TestAHeadlessCallFromTicketsToActiveToPeerLeftToHangUp(t *testing.T) {
	r := newMediaRig(t)
	meena, ravi := r.pair("meena", "ravi")
	mp, _ := r.online(meena)
	rp, _ := r.online(ravi)

	id := ring(t, mp, rp, ravi, "s1")
	rp.send(msg{"type": "call.accept", "id": "a1", "call_id": id})
	rp.state(id, "connecting", "")
	rTok, rRoom, rAs, _ := ticket(t, rp.expect("call.accepted"))
	mp.state(id, "connecting", "")
	mTok, mRoom, mAs, _ := ticket(t, mp.expect("call.accepted"))
	if rRoom != mRoom {
		t.Fatalf("one room for the call: %s %s", rRoom, mRoom)
	}
	sfu := "http://" + r.http.Listener.Addr().String()

	meenaMedia, status := join(t, sfu, mRoom, mAs, mTok)
	if status != http.StatusOK {
		t.Fatalf("meena was refused: %d", status)
	}
	raviMedia, status := join(t, sfu, rRoom, rAs, rTok)
	if status != http.StatusOK {
		t.Fatalf("ravi was refused: %d", status)
	}
	meenaMedia.waitFor(t, 10*time.Second, webrtc.PeerConnectionStateConnected)
	raviMedia.waitFor(t, 10*time.Second, webrtc.PeerConnectionStateConnected)

	// Both are sending: the SFU saw it, so the call is active without either phone saying so.
	took := mp.within(10*time.Second, id, "active", "")
	rp.within(10*time.Second, id, "active", "")
	t.Logf("active %v after both phones were connected", took)

	// A third person with a perfectly valid ticket is refused by the SFU itself.
	checker, _ := roomauth.New(mediaSecret)
	if _, status := join(t, sfu, mRoom, "ffffffffffffffffffffffffffffffff", checker.CallToken(mRoom, "ffffffffffffffffffffffffffffffff", time.Minute)); status != http.StatusConflict {
		t.Fatalf("a third publisher must be refused with 409, got %d", status)
	}

	// Ravi's phone dies without a word: it just stops sending. Meena must hear about it within 5 s.
	raviMedia.paused.Store(true)
	gone := mp.within(5*time.Second, id, "reconnecting", "")
	rp.within(time.Second, id, "reconnecting", "")
	t.Logf("peer left shown after %v of silence", gone)
	if gone < 2*time.Second {
		t.Fatalf("detected after %v: faster than the 3 s silence rule, so it was not the silence that was measured", gone)
	}

	// His phone comes back: the same call goes on.
	raviMedia.paused.Store(false)
	mp.within(5*time.Second, id, "active", "")
	rp.within(5*time.Second, id, "active", "")

	// A clean leave: he closes his connection. No silence to wait for.
	raviMedia.pc.Close()
	left := mp.within(5*time.Second, id, "reconnecting", "")
	rp.within(time.Second, id, "reconnecting", "")
	t.Logf("peer left shown after %v when the connection was closed", left)
	if left >= 3*time.Second {
		t.Fatalf("a closed connection must be noticed at once, took %v", left)
	}

	// Meena hangs up: the call ends for both, and the SFU closes her connection and the room.
	mp.send(msg{"type": "call.end", "id": "e1", "call_id": id})
	mp.state(id, "ended", "completed")
	rp.state(id, "ended", "completed")
	meenaMedia.waitFor(t, 5*time.Second, webrtc.PeerConnectionStateClosed, webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateDisconnected)
}
