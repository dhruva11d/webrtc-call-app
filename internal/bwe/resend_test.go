package bwe

import (
	"testing"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

func TestVoiceKeepsAShortResendHistoryAndVideoALongOne(t *testing.T) {
	for _, c := range []struct {
		name   string
		mime   string
		asked  uint16
		resent bool
	}{
		{"voice from a moment ago", "audio/opus", 590, true},
		{"redundant voice from a moment ago", "audio/red", 590, true},
		{"voice from ten seconds ago", "audio/opus", 100, false},
		{"video from 500 packets ago", "video/VP8", 100, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, ir := &webrtc.MediaEngine{}, &interceptor.Registry{}
			if err := addDefaultInterceptors(m, ir); err != nil {
				t.Fatal(err)
			}
			chain, err := ir.Build("")
			if err != nil {
				t.Fatal(err)
			}
			defer chain.Close()

			sent := make(chan uint16, 2000)
			info := &interceptor.StreamInfo{SSRC: 7, MimeType: c.mime, ClockRate: 48000, RTCPFeedback: []interceptor.RTCPFeedback{{Type: "nack"}}}
			out := chain.BindLocalStream(info, interceptor.RTPWriterFunc(func(h *rtp.Header, p []byte, _ interceptor.Attributes) (int, error) {
				sent <- h.SequenceNumber
				return len(p), nil
			}))
			defer chain.UnbindLocalStream(info)
			for seq := uint16(0); seq < 600; seq++ {
				if _, err := out.Write(&rtp.Header{Version: 2, SSRC: 7, SequenceNumber: seq}, []byte{1, 2, 3}, interceptor.Attributes{}); err != nil {
					t.Fatal(err)
				}
				<-sent
			}

			nack, err := rtcp.Marshal([]rtcp.Packet{&rtcp.TransportLayerNack{MediaSSRC: 7, Nacks: []rtcp.NackPair{{PacketID: c.asked}}}})
			if err != nil {
				t.Fatal(err)
			}
			in := chain.BindRTCPReader(interceptor.RTCPReaderFunc(func(b []byte, a interceptor.Attributes) (int, interceptor.Attributes, error) {
				return copy(b, nack), a, nil
			}))
			if _, _, err := in.Read(make([]byte, 1500), interceptor.Attributes{}); err != nil {
				t.Fatal(err)
			}

			wait := 300 * time.Millisecond
			if c.resent {
				wait = 5 * time.Second
			}
			select {
			case seq := <-sent:
				if !c.resent || seq != c.asked {
					t.Fatalf("packet %d was resent", seq)
				}
			case <-time.After(wait):
				if c.resent {
					t.Fatalf("packet %d was not resent", c.asked)
				}
			}
		})
	}
}
