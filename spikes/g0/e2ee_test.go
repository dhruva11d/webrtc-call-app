//go:build spike

package g0

// G0-e, the Go side: a test-only writer and reader of the frame format of the plugin's browser cryptor
// (dart_webrtc 1.9.0, e2ee.frame_cryptor.dart), and the check that the server's keyframe test still works on encrypted frames.
//
//	frame = [clear header][AES-GCM ciphertext][16-byte tag][12-byte IV][12][key index]
//	clear header: VP8 key frame 10 bytes, delta frame 3 bytes, audio 1 byte (it is the additional data of the tag)
//	key = PBKDF2-SHA256(material, salt, 100000 iterations), 128 bit

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math/rand"
	"testing"

	"call-app/internal/vp8"
)

const (
	e2eeSalt  = "g0-lab-salt"
	e2eeIVLen = 12
	e2eeTag   = 16
)

func e2eeKey(t testing.TB, material []byte) []byte {
	t.Helper()
	key, err := pbkdf2.Key(sha256.New, string(material), []byte(e2eeSalt), 100000, 16)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func e2eeAEAD(t testing.TB, key []byte) cipher.AEAD {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	return gcm
}

func sealFrame(t testing.TB, key, iv []byte, keyIndex byte, frame []byte, clear int) []byte {
	t.Helper()
	ct := e2eeAEAD(t, key).Seal(nil, iv, frame[clear:], frame[:clear])
	out := append([]byte{}, frame[:clear]...)
	out = append(out, ct...)
	out = append(out, iv...)
	return append(out, e2eeIVLen, keyIndex)
}

func openFrame(t testing.TB, keys map[byte][]byte, sealed []byte, clear int) (frame []byte, keyIndex byte, err error) {
	t.Helper()
	n := len(sealed)
	if n < clear+e2eeTag+e2eeIVLen+2 || sealed[n-2] != e2eeIVLen {
		return nil, 0, errors.New("not a sealed frame")
	}
	keyIndex = sealed[n-1]
	key, ok := keys[keyIndex]
	if !ok {
		return nil, keyIndex, errors.New("no key for this index")
	}
	iv := sealed[n-2-e2eeIVLen : n-2]
	plain, err := e2eeAEAD(t, key).Open(nil, iv, sealed[clear:n-2-e2eeIVLen], sealed[:clear])
	if err != nil {
		return nil, keyIndex, err
	}
	return append(append([]byte{}, sealed[:clear]...), plain...), keyIndex, nil
}

// The vector was made with Node's OpenSSL (a third implementation next to the browser's WebCrypto and this one).
const (
	vecMaterial = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"
	vecPlain    = "5042009d012ae001100100070e151c232a31383f464d545b626970777e858c939aa1a8afb6bdc4cbd2d9e0e7eef5fc030a11"
	vecSealed   = "5042009d012ae00110015f35e3a4e7f9d02ef72fd376ce52d84cf1edf80bd02611e7e3168368aa7db0b3fc49ae830532b13c01d5c0fda0c36c16f7ce4bbe2e160dfea0a1a2a3a4a5a6a7a8a9aaab0c03"
	vecIV       = "a0a1a2a3a4a5a6a7a8a9aaab"
)

func TestG0eFrameFormatMatchesOpenSSL(t *testing.T) {
	material, _ := hex.DecodeString(vecMaterial)
	plain, _ := hex.DecodeString(vecPlain)
	sealed, _ := hex.DecodeString(vecSealed)
	iv, _ := hex.DecodeString(vecIV)
	key := e2eeKey(t, material)

	got := sealFrame(t, key, iv, 3, plain, 10)
	if !bytes.Equal(got, sealed) {
		t.Fatalf("Go wrote a different frame than OpenSSL\n go: %x\n ssl: %x", got, sealed)
	}
	back, idx, err := openFrame(t, map[byte][]byte{3: key}, sealed, 10)
	if err != nil || idx != 3 || !bytes.Equal(back, plain) {
		t.Fatalf("Go could not read the OpenSSL frame: idx=%d err=%v", idx, err)
	}
	t.Logf("a %d byte frame becomes %d bytes: %d added (tag %d, IV %d, trailer 2)", len(plain), len(sealed), len(sealed)-len(plain), e2eeTag, e2eeIVLen)
	if len(sealed)-len(plain) != 30 {
		t.Fatalf("the format adds %d bytes, the design says 30", len(sealed)-len(plain))
	}

	// the clear header is part of the tag: changing one of its bytes must fail
	bad := append([]byte{}, sealed...)
	bad[1] ^= 0x01
	if _, _, err := openFrame(t, map[byte][]byte{3: key}, bad, 10); err == nil {
		t.Fatal("a changed header byte was accepted")
	}
	// a wrong key fails; an unknown key index is reported as such
	other := e2eeKey(t, append([]byte{0xff}, material[1:]...))
	if _, _, err := openFrame(t, map[byte][]byte{3: other}, sealed, 10); err == nil {
		t.Fatal("a wrong key was accepted")
	}
	if _, idx, err := openFrame(t, map[byte][]byte{4: key}, sealed, 10); err == nil || idx != 3 {
		t.Fatalf("an unknown key index must be reported as index 3, got %d, %v", idx, err)
	}
}

// vp8Payload is what the packetizer sends first for a frame: one descriptor byte (start of partition, partition 0), then the frame.
func vp8Payload(frame []byte) []byte {
	return append([]byte{0x10}, frame...)
}

func TestG0eServerStillFindsKeyframesInEncryptedFrames(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	key := e2eeKey(t, bytes.Repeat([]byte{0x42}, 32))
	const frames = 4000

	run := func(clearFor func(isKey bool) int) (wrong, keyframes int) {
		for i := 0; i < frames; i++ {
			isKey := i%10 == 0
			frame := make([]byte, 60+rng.Intn(400))
			rng.Read(frame)
			if isKey {
				frame[0] &^= 0x01 // VP8 frame tag: bit 0 is 0 for a key frame
			} else {
				frame[0] |= 0x01
			}
			iv := make([]byte, e2eeIVLen)
			binary.BigEndian.PutUint32(iv[4:], uint32(i))
			sealed := sealFrame(t, key, iv, 0, frame, clearFor(isKey))
			if vp8.IsKeyframe(vp8Payload(sealed)) != isKey {
				wrong++
			}
			if isKey {
				keyframes++
			}
		}
		return
	}

	wrong, keys := run(func(isKey bool) int {
		if isKey {
			return 10
		}
		return 3
	})
	t.Logf("with the clear bytes (10 for a key frame, 3 for a delta frame): %d wrong answers out of %d frames (%d key frames)", wrong, frames, keys)
	if wrong != 0 {
		t.Fatalf("the server's keyframe test failed on %d encrypted frames that kept the clear header", wrong)
	}

	wrong, _ = run(func(bool) int { return 0 })
	t.Logf("everything encrypted: %d wrong answers out of %d frames", wrong, frames)
	if wrong < frames/4 {
		t.Fatalf("with the whole frame encrypted the keyframe flag should be noise, but only %d of %d answers were wrong", wrong, frames)
	}
}
