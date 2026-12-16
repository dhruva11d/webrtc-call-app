package e2eeenvelope

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"os"
	"testing"
)

// T-E2EE-02: the shared vector opens here, as it does in the Dart and TypeScript code.
func TestTheSharedEnvelopeVectorOpensOnlyForItsRoute(t *testing.T) {
	data, err := os.ReadFile("../../testdata/e2ee_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Envelope struct {
			CallID     string                  `json:"call_id"`
			Epoch      int                     `json:"epoch"`
			From       string                  `json:"from_device"`
			To         string                  `json:"to_device"`
			CallKey    []byte                  `json:"call_key"`
			Recipient  struct{ D []byte }      `json:"recipient"`
			SenderSign struct{ Public []byte } `json:"sender_sign"`
			Sealed     Envelope                `json:"sealed"`
		} `json:"envelope"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	v := file.Envelope
	private, err := ecdh.P256().NewPrivateKey(v.Recipient.D)
	if err != nil {
		t.Fatal(err)
	}
	route := Route{CallID: v.CallID, Epoch: v.Epoch, FromDevice: v.From, ToDevice: v.To}
	got, err := Open(route, v.Sealed, private, v.SenderSign.Public)
	if err != nil || !bytes.Equal(got, v.CallKey) {
		t.Fatalf("%x, %v", got, err)
	}

	for name, wrong := range map[string]Route{
		"another call":   {CallID: "x", Epoch: v.Epoch, FromDevice: v.From, ToDevice: v.To},
		"another epoch":  {CallID: v.CallID, Epoch: v.Epoch + 1, FromDevice: v.From, ToDevice: v.To},
		"another sender": {CallID: v.CallID, Epoch: v.Epoch, FromDevice: v.To, ToDevice: v.To},
		"another reader": {CallID: v.CallID, Epoch: v.Epoch, FromDevice: v.From, ToDevice: v.From},
	} {
		if _, err := Open(wrong, v.Sealed, private, v.SenderSign.Public); err == nil {
			t.Fatalf("opened for %s", name)
		}
	}
	changed := v.Sealed
	changed.Ciphertext = append([]byte{}, v.Sealed.Ciphertext...)
	changed.Ciphertext[20] ^= 1
	if _, err := Open(route, changed, private, v.SenderSign.Public); err == nil {
		t.Fatal("opened a changed envelope")
	}
}

func TestAnEnvelopeMadeHereOpensAndSomebodyElsesSignatureIsRefused(t *testing.T) {
	recipient, _ := ecdh.P256().GenerateKey(rand.Reader)
	sender, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	stranger, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	public := func(k *ecdsa.PrivateKey) []byte {
		b, err := k.PublicKey.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	route := Route{CallID: "c", Epoch: 1, FromDevice: "a", ToDevice: "b"}
	key := bytes.Repeat([]byte{7}, 32)
	e, err := Seal(route, recipient.PublicKey().Bytes(), sender, key)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Open(route, e, recipient, public(sender)); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("%x, %v", got, err)
	}
	if _, err := Open(route, e, recipient, public(stranger)); err == nil {
		t.Fatal("accepted another sender's key")
	}
	if wire, _ := json.Marshal(e); len(wire) > 1024 {
		t.Fatalf("%d bytes: over the server's limit", len(wire))
	}
}
