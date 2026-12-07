package simulcast

import (
	"testing"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"call-app/internal/codec"
)

var (
	h264SPS      = []byte{0x67, 0x42, 0x00, 0x1f}
	h264IDRStart = []byte{0x7C, 0x85, 0x88, 0x84}
	h264Delta    = []byte{0x41, 0x9A, 0x00, 0x00}
)

func TestH264SwitchWaitsForSPSNotIDR(t *testing.T) {
	h := newHarness("h")
	h.s.isKey = codec.Keyframe("video/H264")

	h.s.handle("h", mk(1, 100, h264IDRStart))
	if len(h.out) != 0 || len(h.moves) != 0 {
		t.Fatal("an IDR slice without the SPS before it is not a safe switch point")
	}
	if len(h.asks) != 1 {
		t.Fatalf("a keyframe must be requested, asks=%v", h.asks)
	}
	h.s.handle("h", mk(2, 200, h264SPS))
	h.s.handle("h", mk(3, 200, h264IDRStart))
	h.s.handle("h", mk(4, 300, h264Delta))
	if len(h.moves) != 1 || len(h.out) != 3 {
		t.Fatalf("switch at the SPS then forward the rest: moves=%v forwarded=%d", h.moves, len(h.out))
	}
}

func TestDispatchSkipsViewerWithOtherCodec(t *testing.T) {
	var got []*rtp.Packet
	mkSub := func(mime string) *simSub {
		s := &simSub{id: mime, mime: mime}
		s.sel = &selector{target: "h", write: func(p *rtp.Packet) error { got = append(got, p); return nil }}
		return s
	}
	vp8Viewer, h264Viewer := mkSub("video/VP8"), mkSub("video/H264")
	r := &simRegistry{
		layers: map[string]*simLayer{"h": {codec: webrtc.RTPCodecCapability{MimeType: "video/H264"}}},
		subs:   map[string]*simSub{"a": vp8Viewer, "b": h264Viewer},
	}
	r.dispatch("h", mk(1, 100, h264SPS))
	h264Viewer.sel.isKey = codec.Keyframe("video/H264")
	vp8Viewer.sel.isKey = codec.Keyframe("video/VP8")
	r.dispatch("h", mk(2, 100, h264SPS))

	if len(got) != 1 {
		t.Fatalf("only the H264 viewer may receive H264 packets, delivered %d", len(got))
	}
	if !vp8Viewer.mismatched.Load() {
		t.Fatal("the VP8 viewer must be told to reload")
	}
}
