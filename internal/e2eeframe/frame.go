// Package e2eeframe writes and reads the frame format of the apps' end-to-end encryption (ADR 22), as the frame
// cryptor of the WebRTC plugin lays it out. The server holds no key and never uses it; tests and headless clients do.
//
//	frame = [clear header][AES-GCM ciphertext][16-byte tag][12-byte IV][12][key index]
package e2eeframe

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/sha256"
	"errors"
)

const (
	ClearVP8Key   = 10
	ClearVP8Delta = 3
	ClearOpus     = 1
)

const (
	ivLen      = 12
	tagLen     = 16
	iterations = 100000
)

// Key derives the 128-bit frame key from the shared material, as the plugin's cryptor does.
func Key(material, salt []byte) ([]byte, error) {
	return pbkdf2.Key(sha256.New, string(material), salt, iterations, 16)
}

func aead(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// Seal encrypts frame behind its first clear bytes. The caller must never use one iv twice with the same key.
func Seal(key, iv []byte, keyIndex byte, frame []byte, clear int) ([]byte, error) {
	if len(iv) != ivLen || clear < 0 || clear > len(frame) {
		return nil, errors.New("e2eeframe: bad iv or clear length")
	}
	g, err := aead(key)
	if err != nil {
		return nil, err
	}
	out := append([]byte{}, frame[:clear]...)
	out = g.Seal(out, iv, frame[clear:], frame[:clear])
	out = append(out, iv...)
	return append(out, ivLen, keyIndex), nil
}

// Open reverses Seal with the key named by the frame's last byte.
func Open(keys map[byte][]byte, sealed []byte, clear int) (frame []byte, keyIndex byte, err error) {
	n := len(sealed)
	if clear < 0 || n < clear+tagLen+ivLen+2 || sealed[n-2] != ivLen {
		return nil, 0, errors.New("e2eeframe: not a sealed frame")
	}
	keyIndex = sealed[n-1]
	key, ok := keys[keyIndex]
	if !ok {
		return nil, keyIndex, errors.New("e2eeframe: no key for this index")
	}
	g, err := aead(key)
	if err != nil {
		return nil, keyIndex, err
	}
	iv := sealed[n-2-ivLen : n-2]
	frame, err = g.Open(append([]byte{}, sealed[:clear]...), iv, sealed[clear:n-2-ivLen], sealed[:clear])
	if err != nil {
		return nil, keyIndex, err
	}
	return frame, keyIndex, nil
}
