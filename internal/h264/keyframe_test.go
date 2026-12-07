package h264

import "testing"

func TestIsKeyframeStart(t *testing.T) {
	stapSPSPPS := []byte{0x78, 0x00, 0x03, 0x67, 0x42, 0x00, 0x00, 0x02, 0x68, 0xCE}
	stapNoSPS := []byte{0x78, 0x00, 0x02, 0x68, 0xCE, 0x00, 0x02, 0x06, 0x05}
	cases := []struct {
		name    string
		payload []byte
		want    bool
	}{
		{"SPS alone", []byte{0x67, 0x42, 0x00, 0x1f}, true},
		{"STAP-A starting with SPS", stapSPSPPS, true},
		{"STAP-A without SPS", stapNoSPS, false},
		{"PPS alone", []byte{0x68, 0xCE, 0x3C, 0x80}, false},
		{"IDR slice alone", []byte{0x65, 0x88, 0x84, 0x00}, false},
		{"IDR slice in FU-A start", []byte{0x7C, 0x85, 0x88, 0x84}, false},
		{"non-IDR slice", []byte{0x41, 0x9A, 0x00, 0x00}, false},
		{"STAP-A with size past the end", []byte{0x78, 0x00, 0x20, 0x67}, false},
		{"STAP-A with zero size", []byte{0x78, 0x00, 0x00, 0x67}, false},
		{"empty", nil, false},
	}
	for _, c := range cases {
		if got := IsKeyframeStart(c.payload); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
