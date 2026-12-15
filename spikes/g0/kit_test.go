//go:build spike

// Throwaway proofs for gate G0 of the group-call plan (docs/group-call/12_DELIVERY_PLAN.md). Run with:
//   go test -tags spike -v -count=1 ./spikes/g0/
// validate:allow M05 spike clients: connected() fails the test when a connection does not come up
// validate:allow M06 every spike connection makes exactly one offer
// validate:allow M13 the spikes send synthetic packets: there is no real video to ask a keyframe for

package g0

import (
	"testing"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/webrtc/v4"

	"call-app/internal/red"
)

func newAPI(t *testing.T, configure func(*webrtc.SettingEngine, *webrtc.MediaEngine)) *webrtc.API {
	t.Helper()
	m := &webrtc.MediaEngine{}
	if err := m.RegisterDefaultCodecs(); err != nil {
		t.Fatal(err)
	}
	if err := red.Register(m); err != nil {
		t.Fatal(err)
	}
	ir := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(m, ir); err != nil {
		t.Fatal(err)
	}
	se := webrtc.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	if configure != nil {
		configure(&se, m)
	}
	return webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithInterceptorRegistry(ir), webrtc.WithSettingEngine(se))
}

func newPC(t *testing.T, api *webrtc.API) *webrtc.PeerConnection {
	t.Helper()
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	return pc
}

// exchange runs one offer and one answer in memory. beforeAnswer runs on the answering side after it has read the
// offer, which is when a server attaches its tracks to the offered lines.
func exchange(t *testing.T, offerer, answerer *webrtc.PeerConnection, beforeAnswer func()) (offer, answer webrtc.SessionDescription) {
	t.Helper()
	o, err := offerer.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(offerer)
	if err := offerer.SetLocalDescription(o); err != nil {
		t.Fatal(err)
	}
	<-gathered
	offer = *offerer.LocalDescription()
	if err := answerer.SetRemoteDescription(offer); err != nil {
		t.Fatal(err)
	}
	if beforeAnswer != nil {
		beforeAnswer()
	}
	a, err := answerer.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered = webrtc.GatheringCompletePromise(answerer)
	if err := answerer.SetLocalDescription(a); err != nil {
		t.Fatal(err)
	}
	<-gathered
	answer = *answerer.LocalDescription()
	if err := offerer.SetRemoteDescription(answer); err != nil {
		t.Fatal(err)
	}
	return offer, answer
}

func connected(t *testing.T, pcs ...*webrtc.PeerConnection) time.Duration {
	t.Helper()
	start := time.Now()
	for _, pc := range pcs {
		for deadline := time.Now().Add(15 * time.Second); pc.ConnectionState() != webrtc.PeerConnectionStateConnected; {
			if time.Now().After(deadline) {
				t.Fatalf("not connected after 15 s: %s", pc.ConnectionState())
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	return time.Since(start)
}
