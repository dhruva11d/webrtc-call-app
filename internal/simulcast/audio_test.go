package simulcast

// validate:allow M05 a short test client: connected() fails the test if the connection does not come up
// validate:allow M06 each test connection makes exactly one offer
// validate:allow M13 sends and receives audio only: there is no video to ask a keyframe for

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"call-app/internal/netem"
	"call-app/internal/red"
	"call-app/internal/rtc"
)

const testLoss = 15

// testClient is a phone: protected means its offer asks for redundant audio and resends. The shaper drops
// what it sends, once told to.
func testClient(t *testing.T, protected bool) (*webrtc.PeerConnection, *netem.ShapedConn) {
	t.Helper()
	m := &webrtc.MediaEngine{}
	if err := m.RegisterDefaultCodecs(); err != nil {
		t.Fatal(err)
	}
	if protected {
		if err := red.Register(m); err != nil {
			t.Fatal(err)
		}
	}
	ir := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(m, ir); err != nil {
		t.Fatal(err)
	}
	raw, err := net.ListenPacket("udp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	shaper := netem.NewShapedConn(raw)
	mux := ice.NewUDPMuxDefault(ice.UDPMuxParams{UDPConn: shaper})
	se := webrtc.SettingEngine{}
	se.SetICEUDPMux(mux)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	pc, err := webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithInterceptorRegistry(ir), webrtc.WithSettingEngine(se)).
		NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close(); mux.Close(); shaper.Close() })
	return pc, shaper
}

func signal(t *testing.T, pc *webrtc.PeerConnection, url string) http.Header {
	t.Helper()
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
	res, err := http.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var answer webrtc.SessionDescription
	if err := json.NewDecoder(res.Body).Decode(&answer); err != nil {
		t.Fatalf("%s answered %d: %v", url, res.StatusCode, err)
	}
	if err := pc.SetRemoteDescription(answer); err != nil {
		t.Fatal(err)
	}
	return res.Header
}

func connected(t *testing.T, pc *webrtc.PeerConnection) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); pc.ConnectionState() != webrtc.PeerConnectionStateConnected; {
		if time.Now().After(deadline) {
			t.Fatalf("not connected: %s", pc.ConnectionState())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// missingVoice sends numbered frames from one client to another through the server, with loss on both
// legs, and returns the percentage of frames that never arrived in any form.
func missingVoice(t *testing.T, base, room string, protected bool) float64 {
	t.Helper()
	sender, uplink := testClient(t, protected)
	codec := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}
	if protected {
		codec = red.Capability
	}
	track, err := webrtc.NewTrackLocalStaticRTP(codec, "audio", "voice")
	if err != nil {
		t.Fatal(err)
	}
	rtpSender, err := sender.AddTrack(track)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			if _, _, err := rtpSender.ReadRTCP(); err != nil {
				return
			}
		}
	}()
	signal(t, sender, base+"/simulcast?room="+room+"&user=a")
	connected(t, sender)

	viewer, _ := testClient(t, protected)
	for _, kind := range []webrtc.RTPCodecType{webrtc.RTPCodecTypeVideo, webrtc.RTPCodecTypeAudio} {
		if _, err := viewer.AddTransceiverFromKind(kind, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	got := map[uint32]bool{}
	viewer.OnTrack(func(remote *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			pkt, _, err := remote.ReadRTP()
			if err != nil {
				return
			}
			mu.Lock()
			if remote.Codec().MimeType == red.MimeType {
				// Two 4-byte frames after a 4-byte and a 1-byte header: the previous one, then this one.
				if len(pkt.Payload) == 13 {
					got[binary.BigEndian.Uint32(pkt.Payload[5:])] = true
					got[binary.BigEndian.Uint32(pkt.Payload[9:])] = true
				}
			} else if len(pkt.Payload) == 4 {
				got[binary.BigEndian.Uint32(pkt.Payload)] = true
			}
			mu.Unlock()
		}
	})
	header := signal(t, viewer, base+"/simulcast-sub?room="+room+"&from=a")
	connected(t, viewer)

	res, err := http.Post(base+"/simulcast-impair?id="+header.Get("X-Sub-Id")+"&loss=15", "", nil)
	if err != nil || res.StatusCode != http.StatusNoContent {
		t.Fatalf("impair: %v %v", res, err)
	}
	uplink.Set(testLoss, 0)

	const frames, tail = 600, 60
	for n := uint32(1); n <= frames+tail; n++ {
		var payload []byte
		if protected {
			payload = binary.BigEndian.AppendUint32([]byte{0x80 | 111, 960 >> 6, 0, 4, 111}, n-1)
		}
		payload = binary.BigEndian.AppendUint32(payload, n)
		if err := track.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: uint16(n), Timestamp: n * 960}, Payload: payload}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(time.Second)

	mu.Lock()
	defer mu.Unlock()
	missing := 0
	for n := uint32(1); n <= frames; n++ {
		if !got[n] {
			missing++
		}
	}
	return 100 * float64(missing) / frames
}

func TestRedundantAudioAndResendsSurvivePacketLossOnBothLegs(t *testing.T) {
	mux := http.NewServeMux()
	Routes(mux, rtc.NewAPI(rtc.Options{}), nil, t.TempDir(), true)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	plain := missingVoice(t, server.URL, "audio-plain", false)
	protected := missingVoice(t, server.URL, "audio-protected", true)
	t.Logf("voice frames missing with %d%% loss on each leg: unprotected %.1f%%, protected %.1f%%", testLoss, plain, protected)
	if plain < 15 {
		t.Fatalf("the test is not dropping packets: only %.1f%% missing without protection", plain)
	}
	if protected > 3 {
		t.Fatalf("protected voice lost %.1f%% of its frames", protected)
	}
}
