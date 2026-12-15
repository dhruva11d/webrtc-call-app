//go:build spike

// validate:allow M13 the spikes write synthetic packets: there is no real video to ask a keyframe for

package g0

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

const audioLevelURI = "urn:ietf:params:rtp-hdrext:ssrc-audio-level"

func extensionID(params []webrtc.RTPHeaderExtensionParameter) int {
	for _, e := range params {
		if e.URI == audioLevelURI {
			return e.ID
		}
	}
	return 0
}

// G0-c: the server can read the level of every voice packet if both ends agree on the audio-level header extension.
// Today the server registers none, so the first subtest shows what happens without registration.
func TestG0cAudioLevelReachesTheServer(t *testing.T) {
	register := func(se *webrtc.SettingEngine, m *webrtc.MediaEngine) {
		if err := m.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: audioLevelURI}, webrtc.RTPCodecTypeAudio); err != nil {
			t.Fatal(err)
		}
	}
	opus := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}

	t.Run("server without registration drops the extension (today)", func(t *testing.T) {
		client := newPC(t, newAPI(t, register))
		server := newPC(t, newAPI(t, nil))
		track, err := webrtc.NewTrackLocalStaticRTP(opus, "audio", "mic")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.AddTrack(track); err != nil {
			t.Fatal(err)
		}
		offer, answer := exchange(t, client, server, nil)
		t.Logf("offer asks for audio level: %v; answer keeps it: %v", containsURI(offer.SDP), containsURI(answer.SDP))
		if containsURI(answer.SDP) {
			t.Errorf("answer kept the audio level extension although the server never registered it")
		}
	})

	t.Run("server with registration reads every level", func(t *testing.T) {
		client := newPC(t, newAPI(t, register))
		server := newPC(t, newAPI(t, register))
		track, err := webrtc.NewTrackLocalStaticRTP(opus, "audio", "mic")
		if err != nil {
			t.Fatal(err)
		}
		sender, err := client.AddTrack(track)
		if err != nil {
			t.Fatal(err)
		}

		var mu sync.Mutex
		var got []rtp.AudioLevelExtension
		server.OnTrack(func(remote *webrtc.TrackRemote, recv *webrtc.RTPReceiver) {
			id := extensionID(recv.GetParameters().HeaderExtensions)
			for {
				pkt, _, err := remote.ReadRTP()
				if err != nil {
					return
				}
				raw := pkt.GetExtension(uint8(id))
				if id == 0 || raw == nil {
					continue
				}
				var ext rtp.AudioLevelExtension
				if ext.Unmarshal(raw) == nil {
					mu.Lock()
					got = append(got, ext)
					mu.Unlock()
				}
			}
		})
		_, answer := exchange(t, client, server, nil)
		t.Logf("answer keeps audio level: %v", containsURI(answer.SDP))
		connected(t, client, server)

		id := extensionID(sender.GetParameters().HeaderExtensions)
		if id == 0 {
			t.Fatalf("the client was not given an id for the audio level extension")
		}
		t.Logf("negotiated extension id %d", id)
		send := func(level uint8, voice bool, count int, seq *uint16, ts *uint32) {
			for i := 0; i < count; i++ {
				*seq++
				*ts += 960
				p := &rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: *seq, Timestamp: *ts}, Payload: []byte{1, 2, 3}}
				raw, err := (&rtp.AudioLevelExtension{Level: level, Voice: voice}).Marshal()
				if err != nil {
					t.Fatal(err)
				}
				if err := p.SetExtension(uint8(id), raw); err != nil {
					t.Fatal(err)
				}
				track.WriteRTP(p)
				time.Sleep(20 * time.Millisecond)
			}
		}
		var seq uint16
		var ts uint32
		send(12, true, 40, &seq, &ts)
		send(110, false, 40, &seq, &ts)

		mu.Lock()
		defer mu.Unlock()
		loud, quiet := 0, 0
		for _, e := range got {
			if e.Level == 12 && e.Voice {
				loud++
			}
			if e.Level == 110 && !e.Voice {
				quiet++
			}
		}
		t.Logf("server read %d levels: %d loud-voiced, %d quiet-unvoiced (40 of each were sent)", len(got), loud, quiet)
		if loud < 30 || quiet < 30 {
			t.Fatalf("the server did not read the levels that were sent")
		}
	})
}

func containsURI(sdp string) bool { return strings.Contains(sdp, audioLevelURI) }
