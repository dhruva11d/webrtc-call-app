// Package e2eeenvelope opens and seals the envelope that carries a call key from one device to another, as the apps do
// (docs/group-call/16 section 4.3). The server never does either: it holds no private key and passes envelopes on
// unread. Tests and headless clients use this.
//
//	shared    = ECDH P-256(ephemeral, recipient)
//	wrap key  = HKDF-SHA256(shared, no salt, "call-key-v1|CALL|EPOCH") -> AES-256-GCM
//	ciphertext = 12-byte IV, then the sealed call key; additional data "CALL|EPOCH|FROM|TO"
//	signature = ECDSA P-256 over "call-key-sig-v1|CALL|EPOCH|FROM|TO|", ephemeral public, ciphertext (r and s, 64 bytes)
package e2eeenvelope

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"
)

const ivLen = 12

// Envelope is what travels in call.key; []byte is base64 in JSON.
type Envelope struct {
	EphemeralPublic []byte `json:"ephemeral_public"`
	Ciphertext      []byte `json:"ciphertext"`
	Signature       []byte `json:"signature"`
}

// Route names the call, the epoch and the two devices; an envelope opens only for the route it was made for.
type Route struct {
	CallID, FromDevice, ToDevice string
	Epoch                        int
}

var errBad = errors.New("e2eeenvelope: the envelope is not genuine")

func (r Route) aad() []byte {
	return []byte(fmt.Sprintf("%s|%d|%s|%s", r.CallID, r.Epoch, r.FromDevice, r.ToDevice))
}

func (r Route) signed(e Envelope) []byte {
	out := []byte("call-key-sig-v1|" + string(r.aad()) + "|")
	out = append(out, e.EphemeralPublic...)
	return append(out, e.Ciphertext...)
}

func (r Route) aead(private *ecdh.PrivateKey, public []byte) (cipher.AEAD, error) {
	other, err := ecdh.P256().NewPublicKey(public)
	if err != nil {
		return nil, err
	}
	shared, err := private.ECDH(other)
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Key(sha256.New, shared, nil, fmt.Sprintf("call-key-v1|%s|%d", r.CallID, r.Epoch), 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// Seal makes the envelope for one device, with a fresh key pair and IV.
func Seal(r Route, recipientPublic []byte, sender *ecdsa.PrivateKey, callKey []byte) (Envelope, error) {
	ephemeral, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return Envelope{}, err
	}
	g, err := r.aead(ephemeral, recipientPublic)
	if err != nil {
		return Envelope{}, err
	}
	iv := make([]byte, ivLen)
	if _, err := rand.Read(iv); err != nil {
		return Envelope{}, err
	}
	e := Envelope{EphemeralPublic: ephemeral.PublicKey().Bytes(), Ciphertext: g.Seal(iv, iv, callKey, r.aad())}
	digest := sha256.Sum256(r.signed(e))
	x, y, err := ecdsa.Sign(rand.Reader, sender, digest[:])
	if err != nil {
		return Envelope{}, err
	}
	e.Signature = append(x.FillBytes(make([]byte, 32)), y.FillBytes(make([]byte, 32))...)
	return e, nil
}

// Open checks the sender's signature first and only then decrypts.
func Open(r Route, e Envelope, recipient *ecdh.PrivateKey, senderSignPublic []byte) ([]byte, error) {
	public, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), senderSignPublic)
	if err != nil || len(e.Signature) != 64 || len(e.Ciphertext) < ivLen {
		return nil, errBad
	}
	digest := sha256.Sum256(r.signed(e))
	if !ecdsa.Verify(public, digest[:], new(big.Int).SetBytes(e.Signature[:32]), new(big.Int).SetBytes(e.Signature[32:])) {
		return nil, errBad
	}
	g, err := r.aead(recipient, e.EphemeralPublic)
	if err != nil {
		return nil, errBad
	}
	key, err := g.Open(nil, e.Ciphertext[:ivLen], e.Ciphertext[ivLen:], r.aad())
	if err != nil {
		return nil, errBad
	}
	return key, nil
}
