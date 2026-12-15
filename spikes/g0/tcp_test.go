//go:build spike

// validate:allow M13 the spikes write synthetic packets: there is no real video to ask a keyframe for

package g0

import (
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

func tcpMux(t *testing.T) (*net.TCPAddr, func(*webrtc.SettingEngine, *webrtc.MediaEngine)) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	mux := webrtc.NewICETCPMux(nil, ln, 8)
	t.Cleanup(func() { mux.Close() })
	return ln.Addr().(*net.TCPAddr), func(se *webrtc.SettingEngine, _ *webrtc.MediaEngine) {
		se.SetICETCPMux(mux)
		se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeTCP4})
	}
}

func onlyTCP(se *webrtc.SettingEngine, _ *webrtc.MediaEngine) {
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeTCP4})
}

// G0-f (server half): a client that can only use TCP joins a server that listens on one TCP port, and audio flows
// both ways. Nothing uses UDP.
func TestG0fTcpOnlyClientJoinsAndExchangesMedia(t *testing.T) {
	addr, serverTCP := tcpMux(t)
	server := newPC(t, newAPI(t, serverTCP))
	client := newPC(t, newAPI(t, onlyTCP))
	opus := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}

	up, err := webrtc.NewTrackLocalStaticRTP(opus, "audio", "up")
	if err != nil {
		t.Fatal(err)
	}
	down, err := webrtc.NewTrackLocalStaticRTP(opus, "audio", "down")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.AddTrack(up); err != nil {
		t.Fatal(err)
	}
	var serverGot, clientGot atomic.Int32
	server.OnTrack(func(remote *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			if _, _, err := remote.ReadRTP(); err != nil {
				return
			}
			serverGot.Add(1)
		}
	})
	client.OnTrack(func(remote *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			if _, _, err := remote.ReadRTP(); err != nil {
				return
			}
			clientGot.Add(1)
		}
	})
	_, answer := exchange(t, client, server, func() {
		if _, err := server.AddTrack(down); err != nil {
			t.Fatal(err)
		}
	})
	t.Logf("server listens on %s; answer lists candidates:", addr)
	for _, l := range strings.Split(answer.SDP, "\n") {
		if strings.HasPrefix(l, "a=candidate") {
			t.Logf("  %s", strings.TrimSpace(l))
		}
	}
	took := connected(t, client, server)
	t.Logf("connected %v after the answer", took.Round(time.Millisecond))

	var seq uint16
	var ts uint32
	for i := 0; i < 100; i++ {
		seq++
		ts += 960
		up.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: seq, Timestamp: ts}, Payload: []byte{1, 2, 3}})
		down.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: seq, Timestamp: ts}, Payload: []byte{4, 5, 6}})
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	t.Logf("packets received over TCP: server %d, client %d (100 sent each way)", serverGot.Load(), clientGot.Load())
	if serverGot.Load() < 80 || clientGot.Load() < 80 {
		t.Fatalf("media did not flow over TCP both ways")
	}
	pair, err := client.SCTP().Transport().ICETransport().GetSelectedCandidatePair()
	if err == nil && pair != nil {
		t.Logf("selected pair: local %s %s, remote %s %s", pair.Local.Protocol, pair.Local.Address, pair.Remote.Protocol, pair.Remote.Address)
		if !strings.EqualFold(pair.Local.Protocol.String(), "tcp") {
			t.Errorf("the selected pair is %s, want tcp", pair.Local.Protocol)
		}
	} else {
		t.Logf("selected pair not readable here (%v); the TCP-only settings make UDP impossible anyway", err)
	}
}

// G0-f (address half): the public address set for UDP must also be the one advertised on the TCP candidate, or a
// phone on the internet would be told the server's private address.
func TestG0fPublicAddressAppearsOnTheTcpCandidate(t *testing.T) {
	_, serverTCP := tcpMux(t)
	server := newPC(t, newAPI(t, func(se *webrtc.SettingEngine, m *webrtc.MediaEngine) {
		serverTCP(se, m)
		se.SetNAT1To1IPs([]string{"203.0.113.9"}, webrtc.ICECandidateTypeHost)
	}))
	client := newPC(t, newAPI(t, onlyTCP))
	if _, err := client.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendrecv}); err != nil {
		t.Fatal(err)
	}
	_, answer := exchange(t, client, server, func() {
		track, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "audio", "x")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := server.AddTrack(track); err != nil {
			t.Fatal(err)
		}
	})
	found, wrong := false, false
	for _, l := range strings.Split(answer.SDP, "\n") {
		if !strings.HasPrefix(l, "a=candidate") || !strings.Contains(l, " tcp ") {
			continue
		}
		t.Logf("  %s", strings.TrimSpace(l))
		if strings.Contains(l, "203.0.113.9") {
			found = true
		} else {
			wrong = true
		}
	}
	if !found {
		t.Errorf("no TCP candidate carries the public address")
	}
	if wrong {
		t.Logf("note: other TCP candidates still carry local addresses")
	}
}
