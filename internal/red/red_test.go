package red

import (
	"bytes"
	"testing"
)

// previous frame "old" (payload type 111, 960 samples earlier), then the current frame "new".
var packet = []byte{0x80 | 111, 960 >> 6, (960 & 0x3f) << 2, 3, 111, 'o', 'l', 'd', 'n', 'e', 'w'}

func TestConvert(t *testing.T) {
	for _, c := range []struct {
		name           string
		in             []byte
		isRED, wantRED bool
		opusPT         uint8
		want           []byte
	}{
		{"redundant to redundant is untouched", packet, true, true, 111, packet},
		{"redundant to a viewer without it keeps the current frame", packet, true, false, 111, []byte("new")},
		{"plain to redundant gets a header", []byte("new"), false, true, 111, []byte{111, 'n', 'e', 'w'}},
		{"plain to plain is untouched", []byte("new"), false, false, 111, []byte("new")},
		{"the viewer's own Opus number is named", packet, true, true, 109,
			[]byte{0x80 | 109, 960 >> 6, 0, 3, 109, 'o', 'l', 'd', 'n', 'e', 'w'}},
	} {
		before := append([]byte(nil), c.in...)
		got, ok := Convert(c.in, c.isRED, c.wantRED, c.opusPT)
		if !ok || !bytes.Equal(got, c.want) {
			t.Errorf("%s: got %v (ok=%v), want %v", c.name, got, ok, c.want)
		}
		if !bytes.Equal(c.in, before) {
			t.Errorf("%s: the shared input was changed", c.name)
		}
	}
}

func TestADamagedPayloadIsRefused(t *testing.T) {
	for _, p := range [][]byte{nil, {0x80}, {0x80 | 111, 0, 0}, {0x80 | 111, 0, 3, 255, 111, 1}} {
		if _, ok := Convert(p, true, false, 111); ok {
			t.Errorf("%v was accepted", p)
		}
	}
}

func TestOffered(t *testing.T) {
	offer := "m=audio 9 X 111 63\r\na=rtpmap:111 opus/48000/2\r\na=rtpmap:63 red/48000/2\r\nm=video 9 X 98\r\na=rtpmap:98 red/90000\r\n"
	if pt, redundant := Offered(offer); pt != 111 || !redundant {
		t.Fatalf("got %d %v", pt, redundant)
	}
	// Video's own "red" must not count as redundant audio.
	if _, redundant := Offered("a=rtpmap:109 opus/48000/2\r\na=rtpmap:98 red/90000\r\n"); redundant {
		t.Fatal("video red taken for audio")
	}
}
