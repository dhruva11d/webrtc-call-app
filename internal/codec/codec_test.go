package codec

import "testing"

func TestKeyframeSelectsByMime(t *testing.T) {
	vp8Key := []byte{0x10, 0x10, 0x00, 0x00}
	h264SPS := []byte{0x67, 0x42, 0x00, 0x1f}

	if f := Keyframe("video/VP8"); f == nil || !f(vp8Key) || f(h264SPS) {
		t.Fatal("video/VP8 must use the VP8 detector")
	}
	if f := Keyframe("video/H264"); f == nil || !f(h264SPS) || f(vp8Key) {
		t.Fatal("video/H264 must use the H.264 detector")
	}
	if Keyframe("video/AV1") != nil {
		t.Fatal("an unsupported codec must have no detector, so the SFU refuses it instead of guessing")
	}
	if !Same("video/h264", "video/H264") || Same("video/VP8", "video/H264") {
		t.Fatal("mime comparison is case-insensitive")
	}
}
