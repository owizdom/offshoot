package seal

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"testing"

	"github.com/owizdom/offshoot/wire"
	"golang.org/x/crypto/nacl/box"
)

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

// sealRequest builds a coordinator request body exactly as CONTRACT 2.5 says.
func sealRequest(t *testing.T, nodePub *[32]byte, plaintext []byte) wire.Sealed {
	t.Helper()
	ePub, eSec, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var nonce [24]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	ct := box.Seal(nonce[:], plaintext, &nonce, nodePub, eSec)
	return wire.Sealed{EphemeralPublicKey: b64(ePub[:]), Ciphertext: b64(ct)}
}

func mustGenerate(t *testing.T) KeyPair {
	t.Helper()
	k, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestGenerate(t *testing.T) {
	a, b := mustGenerate(t), mustGenerate(t)
	if a.Public == b.Public {
		t.Error("two Generate calls returned the same public key")
	}
	if a.Secret == b.Secret {
		t.Error("two Generate calls returned the same secret key")
	}
	var zero [32]byte
	if a.Public == zero || a.Secret == zero {
		t.Error("Generate returned an all-zero key")
	}
	for _, k := range []KeyPair{a, b} {
		raw, err := base64.StdEncoding.DecodeString(k.PublicBase64())
		if err != nil {
			t.Fatalf("PublicBase64 is not base64 std: %v", err)
		}
		if len(raw) != 32 {
			t.Fatalf("PublicBase64 decodes to %d bytes, want 32", len(raw))
		}
		if !bytes.Equal(raw, k.Public[:]) {
			t.Error("PublicBase64 does not match Public")
		}
	}
}

func TestOpenRoundTrip(t *testing.T) {
	plaintexts := map[string][]byte{
		"json":  []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`),
		"empty": {},
		"large": bytes.Repeat([]byte("x"), 1<<20),
	}
	for name, pt := range plaintexts {
		t.Run(name, func(t *testing.T) {
			k := mustGenerate(t)
			got, err := Open(k, sealRequest(t, &k.Public, pt))
			if err != nil {
				t.Fatalf("Open error: %v", err)
			}
			if !bytes.Equal(got, pt) {
				t.Errorf("Open returned %d bytes, want %d equal bytes", len(got), len(pt))
			}
		})
	}
}

func TestOpenWrongNodeKeyFails(t *testing.T) {
	k, other := mustGenerate(t), mustGenerate(t)
	body := sealRequest(t, &k.Public, []byte("secret"))
	if got, err := Open(other, body); err == nil {
		t.Errorf("Open with the wrong key succeeded: %q", got)
	}
}

func TestOpenErrors(t *testing.T) {
	k := mustGenerate(t)
	good := sealRequest(t, &k.Public, []byte("hello world"))
	raw, err := base64.StdEncoding.DecodeString(good.Ciphertext)
	if err != nil {
		t.Fatal(err)
	}

	flip := func(b []byte, i int) []byte {
		c := append([]byte(nil), b...)
		c[i] ^= 0x01
		return c
	}
	otherPub, _, _ := box.GenerateKey(rand.Reader)

	tests := []struct {
		name string
		body wire.Sealed
	}{
		{"tampered body byte", wire.Sealed{EphemeralPublicKey: good.EphemeralPublicKey, Ciphertext: b64(flip(raw, len(raw)-1))}},
		{"tampered tag region", wire.Sealed{EphemeralPublicKey: good.EphemeralPublicKey, Ciphertext: b64(flip(raw, 24))}},
		{"tampered nonce", wire.Sealed{EphemeralPublicKey: good.EphemeralPublicKey, Ciphertext: b64(flip(raw, 0))}},
		{"truncated tail", wire.Sealed{EphemeralPublicKey: good.EphemeralPublicKey, Ciphertext: b64(raw[:len(raw)-1])}},
		{"shorter than nonce+tag", wire.Sealed{EphemeralPublicKey: good.EphemeralPublicKey, Ciphertext: b64(make([]byte, 24+16-1))}},
		{"nonce only", wire.Sealed{EphemeralPublicKey: good.EphemeralPublicKey, Ciphertext: b64(raw[:24])}},
		{"empty ciphertext", wire.Sealed{EphemeralPublicKey: good.EphemeralPublicKey, Ciphertext: ""}},
		{"ciphertext not base64", wire.Sealed{EphemeralPublicKey: good.EphemeralPublicKey, Ciphertext: "!!!not base64!!!"}},
		{"ephemeral key not base64", wire.Sealed{EphemeralPublicKey: "***", Ciphertext: good.Ciphertext}},
		{"ephemeral key 31 bytes", wire.Sealed{EphemeralPublicKey: b64(make([]byte, 31)), Ciphertext: good.Ciphertext}},
		{"ephemeral key 33 bytes", wire.Sealed{EphemeralPublicKey: b64(make([]byte, 33)), Ciphertext: good.Ciphertext}},
		{"ephemeral key empty", wire.Sealed{EphemeralPublicKey: "", Ciphertext: good.Ciphertext}},
		{"ephemeral key of a different sender", wire.Sealed{EphemeralPublicKey: b64(otherPub[:]), Ciphertext: good.Ciphertext}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := Open(k, tc.body); err == nil {
				t.Errorf("Open succeeded with %q, want error", got)
			}
		})
	}

	// The untampered body must still open, so the cases above fail for their own reason.
	if got, err := Open(k, good); err != nil || string(got) != "hello world" {
		t.Fatalf("control Open = %q, %v", got, err)
	}
}

func TestSealChunk(t *testing.T) {
	node := mustGenerate(t)
	peerPub, peerSec, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	plaintext := []byte("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")

	s1, err := SealChunk(node, b64(peerPub[:]), plaintext)
	if err != nil {
		t.Fatalf("SealChunk error: %v", err)
	}
	if s1.EphemeralPublicKey != node.PublicBase64() {
		t.Errorf("EphemeralPublicKey = %q, want the node public key %q", s1.EphemeralPublicKey, node.PublicBase64())
	}
	raw, err := base64.StdEncoding.DecodeString(s1.Ciphertext)
	if err != nil {
		t.Fatalf("Ciphertext is not base64 std: %v", err)
	}
	if want := 24 + box.Overhead + len(plaintext); len(raw) != want {
		t.Fatalf("decoded ciphertext is %d bytes, want %d (nonce 24 + tag 16 + plaintext)", len(raw), want)
	}
	var nonce [24]byte
	copy(nonce[:], raw[:24])
	got, ok := box.Open(nil, raw[24:], &nonce, &node.Public, peerSec)
	if !ok {
		t.Fatal("peer could not open the chunk with its secret key and the node public key")
	}
	if !bytes.Equal(got, plaintext) {
		t.Errorf("opened %q, want %q", got, plaintext)
	}

	s2, err := SealChunk(node, b64(peerPub[:]), plaintext)
	if err != nil {
		t.Fatal(err)
	}
	if s1.Ciphertext == s2.Ciphertext {
		t.Error("two seals of the same plaintext produced identical ciphertext (nonce reuse)")
	}
	raw2, _ := base64.StdEncoding.DecodeString(s2.Ciphertext)
	if bytes.Equal(raw[:24], raw2[:24]) {
		t.Error("two seals used the same nonce")
	}
}

func TestSealChunkEmptyPlaintext(t *testing.T) {
	node := mustGenerate(t)
	peerPub, peerSec, _ := box.GenerateKey(rand.Reader)
	s, err := SealChunk(node, b64(peerPub[:]), nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(s.Ciphertext)
	if err != nil || len(raw) != 24+box.Overhead {
		t.Fatalf("ciphertext len = %d, err = %v; want %d", len(raw), err, 24+box.Overhead)
	}
	var nonce [24]byte
	copy(nonce[:], raw[:24])
	if got, ok := box.Open(nil, raw[24:], &nonce, &node.Public, peerSec); !ok || len(got) != 0 {
		t.Errorf("open = %q, %v; want empty, true", got, ok)
	}
}

func TestSealChunkBadPeerKey(t *testing.T) {
	node := mustGenerate(t)
	tests := []struct{ name, key string }{
		{"not base64", "%%%"},
		{"empty", ""},
		{"31 bytes", b64(make([]byte, 31))},
		{"33 bytes", b64(make([]byte, 33))},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if s, err := SealChunk(node, tc.key, []byte("x")); err == nil {
				t.Errorf("SealChunk succeeded: %+v", s)
			}
		})
	}
}

// A node-sealed chunk must not be openable by a third party.
func TestSealChunkNotOpenableByOthers(t *testing.T) {
	node := mustGenerate(t)
	peerPub, _, _ := box.GenerateKey(rand.Reader)
	_, strangerSec, _ := box.GenerateKey(rand.Reader)
	s, err := SealChunk(node, b64(peerPub[:]), []byte("private"))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.StdEncoding.DecodeString(s.Ciphertext)
	var nonce [24]byte
	copy(nonce[:], raw[:24])
	if _, ok := box.Open(nil, raw[24:], &nonce, &node.Public, strangerSec); ok {
		t.Error("a stranger's secret key opened the chunk")
	}
}
