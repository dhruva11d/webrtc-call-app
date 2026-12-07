package h264

import "testing"

type bitWriter struct {
	b   []byte
	pos int
}

func (w *bitWriter) bit(v uint32) {
	if w.pos&7 == 0 {
		w.b = append(w.b, 0)
	}
	if v&1 == 1 {
		w.b[len(w.b)-1] |= 1 << (7 - uint(w.pos&7))
	}
	w.pos++
}

func (w *bitWriter) bits(v uint32, n int) {
	for i := n - 1; i >= 0; i-- {
		w.bit(v >> uint(i))
	}
}

func (w *bitWriter) ue(v uint32) {
	v++
	n := 0
	for t := v; t > 1; t >>= 1 {
		n++
	}
	w.bits(0, n)
	w.bits(v, n+1)
}

// sps builds a frame_mbs_only SPS; cropRight and cropBottom are in crop units.
func sps(profile, widthMbs, heightMbs, cropRight, cropBottom int) []byte {
	w := &bitWriter{}
	w.bits(0x67, 8)
	w.bits(uint32(profile), 8)
	w.bits(0, 8)
	w.bits(41, 8)
	w.ue(0)
	if profile >= 100 {
		w.ue(1)
		w.ue(0)
		w.ue(0)
		w.bit(0)
		w.bit(0)
	}
	w.ue(0)
	w.ue(2)
	w.ue(1)
	w.bit(0)
	w.ue(uint32(widthMbs - 1))
	w.ue(uint32(heightMbs - 1))
	w.bit(1)
	w.bit(1)
	if cropRight+cropBottom > 0 {
		w.bit(1)
		w.ue(0)
		w.ue(uint32(cropRight))
		w.ue(0)
		w.ue(uint32(cropBottom))
	} else {
		w.bit(0)
	}
	w.bit(0)
	w.bit(1)
	return w.b
}

func TestParseSPSSizes(t *testing.T) {
	cases := []struct {
		name         string
		sps          []byte
		wantW, wantH int
		wantProfile  int
	}{
		{"1080p high crops 8 rows", sps(100, 120, 68, 0, 4), 1920, 1080, 100},
		{"portrait 4K high", sps(100, 135, 240, 0, 0), 2160, 3840, 100},
		{"baseline 360x640 crops 8 columns", sps(66, 23, 40, 4, 0), 360, 640, 66},
		{"portrait 1080p", sps(100, 68, 120, 4, 0), 1080, 1920, 100},
	}
	for _, c := range cases {
		got, ok := ParseSPS(c.sps)
		if !ok || got.Width != c.wantW || got.Height != c.wantH || got.Profile != c.wantProfile {
			t.Errorf("%s: got %+v ok=%v, want %dx%d profile %d", c.name, got, ok, c.wantW, c.wantH, c.wantProfile)
		}
	}
}

func TestParseSPSInsideSTAPA(t *testing.T) {
	s := sps(100, 120, 68, 0, 4)
	pps := []byte{0x68, 0xce, 0x3c, 0x80}
	stap := []byte{0x78, byte(len(s) >> 8), byte(len(s))}
	stap = append(stap, s...)
	stap = append(stap, 0, byte(len(pps)))
	stap = append(stap, pps...)
	got, ok := ParseSPS(stap)
	if !ok || got.Width != 1920 || got.Height != 1080 {
		t.Fatalf("STAP-A: got %+v ok=%v", got, ok)
	}
}

func TestParseSPSRefusesNonSPSAndTruncated(t *testing.T) {
	if _, ok := ParseSPS([]byte{0x68, 0xce, 0x3c, 0x80}); ok {
		t.Fatal("a PPS is not an SPS")
	}
	if _, ok := ParseSPS([]byte{0x7C, 0x85, 0x88, 0x84}); ok {
		t.Fatal("an FU-A fragment is not an SPS")
	}
	full := sps(100, 120, 68, 0, 4)
	if _, ok := ParseSPS(full[:6]); ok {
		t.Fatal("a truncated SPS must not produce a size")
	}
	if _, ok := ParseSPS(nil); ok {
		t.Fatal("empty payload")
	}
}

func TestUnescapeRemovesEmulationPrevention(t *testing.T) {
	got := unescape([]byte{0x01, 0x00, 0x00, 0x03, 0x01, 0x00, 0x00, 0x03, 0x00})
	want := []byte{0x01, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00}
	if string(got) != string(want) {
		t.Fatalf("got %x want %x", got, want)
	}
}
