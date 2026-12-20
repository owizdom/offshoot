// Package seal implements the NaCl crypto_box sealing of CONTRACT 2.5.
package seal

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/owizdom/offshoot/wire"
	"golang.org/x/crypto/nacl/box"
)

const nonceSize = 24

type KeyPair struct{ Public, Secret [32]byte }

// Generate makes a fresh X25519 key pair.
func Generate() (KeyPair, error) {
	pub, sec, err := box.GenerateKey(rand.Reader)
	if err != nil {
		return KeyPair{}, err
	}
	return KeyPair{Public: *pub, Secret: *sec}, nil
}

func (k KeyPair) PublicBase64() string {
	return base64.StdEncoding.EncodeToString(k.Public[:])
}

func decodeKey(s string) (*[32]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("seal: bad public key encoding: %w", err)
	}
	if len(raw) != 32 {
		return nil, fmt.Errorf("seal: public key is %d bytes, want 32", len(raw))
	}
	var k [32]byte
	copy(k[:], raw)
	return &k, nil
}

// Open opens a coordinator request body sealed to k.
func Open(k KeyPair, body wire.Sealed) ([]byte, error) {
	peer, err := decodeKey(body.EphemeralPublicKey)
	if err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(body.Ciphertext)
	if err != nil {
		return nil, fmt.Errorf("seal: bad ciphertext encoding: %w", err)
	}
	if len(raw) < nonceSize+box.Overhead {
		return nil, errors.New("seal: ciphertext too short")
	}
	var nonce [nonceSize]byte
	copy(nonce[:], raw[:nonceSize])
	out, ok := box.Open(nil, raw[nonceSize:], &nonce, peer, &k.Secret)
	if !ok {
		return nil, errors.New("seal: cannot open body")
	}
	return out, nil
}

// SealChunk seals plaintext from k to the request's ephemeral public key.
func SealChunk(k KeyPair, requestEphemeralPublicKey string, plaintext []byte) (wire.Sealed, error) {
	peer, err := decodeKey(requestEphemeralPublicKey)
	if err != nil {
		return wire.Sealed{}, err
	}
	var nonce [nonceSize]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return wire.Sealed{}, err
	}
	ct := box.Seal(nonce[:], plaintext, &nonce, peer, &k.Secret)
	return wire.Sealed{
		EphemeralPublicKey: k.PublicBase64(),
		Ciphertext:         base64.StdEncoding.EncodeToString(ct),
	}, nil
}
