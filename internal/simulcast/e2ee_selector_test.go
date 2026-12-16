package simulcast

import (
	"bytes"
	"encoding/binary"
	"math/rand"
	"testing"

	"github.com/pion/rtp"

	"call-app/internal/codec"
	"call-app/internal/e2eeframe"
)

// T-E2EE-01: the server holds no key. It must still find keyframes and switch layers when everything after the first
// bytes of a frame is ciphertext, and it must pass every packet on unchanged.
func TestTheSelectorSwitchesLayersOnEncryptedFramesAndPassesThemOnUnchanged(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	key := make([]byte, 16)
	rng.Read(key)

	var sent [][]byte
	s := &selector{target: "q", isKey: codec.Keyframe("video/VP8"), write: func(p *rtp.Packet) error {
		sent = append(sent, append([]byte{}, p.Payload...))
		return nil
	}}

	var n uint32
	seq := map[string]uint16{}
	// frame sends one encrypted frame of a layer in two packets and returns the two payloads.
	frame := func(rid string, keyframe bool) [2][]byte {
		n++
		plain := make([]byte, 200+rng.Intn(600))
		rng.Read(plain)
		clear := e2eeframe.ClearVP8Delta
		plain[0] |= 0x01 // VP8 frame tag: bit 0 is 0 for a keyframe
		if keyframe {
			plain[0] &^= 0x01
			clear = e2eeframe.ClearVP8Key
		}
		iv := make([]byte, 12)
		binary.BigEndian.PutUint32(iv[8:], n)
		sealed, err := e2eeframe.Seal(key, iv, 0, plain, clear)
		if err != nil {
			t.Fatal(err)
		}
		half := len(sealed) / 2
		// the payload descriptor: start of the frame on the first packet, a continuation on the second
		parts := [2][]byte{append([]byte{0x10}, sealed[:half]...), append([]byte{0x00}, sealed[half:]...)}
		for _, p := range parts {
			seq[rid]++
			s.forward(rid, &rtp.Packet{Header: rtp.Header{SequenceNumber: seq[rid], Timestamp: n * 3000}, Payload: p}, "")
		}
		return parts
	}
	expect := func(what string, parts ...[2][]byte) {
		t.Helper()
		var want [][]byte
		for _, p := range parts {
			want = append(want, p[0], p[1])
		}
		if len(sent) != len(want) {
			t.Fatalf("%s: %d packets passed on, want %d", what, len(sent), len(want))
		}
		for i := range want {
			if !bytes.Equal(sent[i], want[i]) {
				t.Fatalf("%s: packet %d was changed", what, i)
			}
		}
		sent = nil
	}

	for i := 0; i < 50; i++ {
		frame("q", false)
	}
	expect("delta frames before any keyframe") // nothing: random ciphertext is never taken for a keyframe
	expect("the first keyframe and what follows", frame("q", true), frame("q", false), frame("q", false))

	s.setTarget("f")
	var small [][2][]byte
	for i := 0; i < 50; i++ {
		frame("f", false)
		small = append(small, frame("q", false))
	}
	expect("waiting for the big layer's keyframe", small...)
	big := [][2][]byte{frame("f", true)}
	for i := 0; i < 50; i++ {
		frame("q", false)
		big = append(big, frame("f", false))
	}
	expect("switched to the big layer", big...)
}
