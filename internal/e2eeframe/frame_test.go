package e2eeframe

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

type vector struct {
	Name     string `json:"name"`
	Material string `json:"material_hex"`
	IV       string `json:"iv_hex"`
	KeyIndex byte   `json:"key_index"`
	Clear    int    `json:"clear"`
	Plain    string `json:"plain_hex"`
	Sealed   string `json:"sealed_hex"`
}

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestTheSharedVectorsAreWrittenAndReadExactly(t *testing.T) {
	data, err := os.ReadFile("../../testdata/e2ee_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Salt    string   `json:"salt"`
		Vectors []vector `json:"vectors"`
	}
	if err := json.Unmarshal(data, &file); err != nil || len(file.Vectors) == 0 {
		t.Fatalf("no vectors: %v", err)
	}
	for _, v := range file.Vectors {
		material, plain, sealed, iv := unhex(t, v.Material), unhex(t, v.Plain), unhex(t, v.Sealed), unhex(t, v.IV)
		key, err := Key(material, []byte(file.Salt))
		if err != nil {
			t.Fatal(err)
		}
		got, err := Seal(key, iv, v.KeyIndex, plain, v.Clear)
		if err != nil || !bytes.Equal(got, sealed) {
			t.Fatalf("%s: wrote %x, %v; want %x", v.Name, got, err, sealed)
		}
		back, idx, err := Open(map[byte][]byte{v.KeyIndex: key}, sealed, v.Clear)
		if err != nil || idx != v.KeyIndex || !bytes.Equal(back, plain) {
			t.Fatalf("%s: read %x (key %d), %v", v.Name, back, idx, err)
		}

		// the clear header is covered by the tag, a wrong key opens nothing, and an unknown key is named
		changed := append([]byte{}, sealed...)
		changed[1] ^= 0x01
		if _, _, err := Open(map[byte][]byte{v.KeyIndex: key}, changed, v.Clear); err == nil {
			t.Errorf("%s: a changed header byte was accepted", v.Name)
		}
		other, _ := Key(append([]byte{0xff}, material[1:]...), []byte(file.Salt))
		if _, _, err := Open(map[byte][]byte{v.KeyIndex: other}, sealed, v.Clear); err == nil {
			t.Errorf("%s: a wrong key was accepted", v.Name)
		}
		if _, idx, err := Open(map[byte][]byte{v.KeyIndex + 1: key}, sealed, v.Clear); err == nil || idx != v.KeyIndex {
			t.Errorf("%s: an unknown key index: %d, %v", v.Name, idx, err)
		}
	}
}

func TestAShortOrMalformedFrameIsRefused(t *testing.T) {
	key := make([]byte, 16)
	for _, in := range [][]byte{nil, {1, 2}, bytes.Repeat([]byte{12}, 29)} {
		if _, _, err := Open(map[byte][]byte{12: key}, in, 0); err == nil {
			t.Errorf("%d bytes accepted", len(in))
		}
	}
	if _, err := Seal(key, make([]byte, 11), 0, []byte("frame"), 1); err == nil {
		t.Error("a short iv was accepted")
	}
	if _, err := Seal(key, make([]byte, 12), 0, []byte("ab"), 3); err == nil {
		t.Error("more clear bytes than the frame was accepted")
	}
}
