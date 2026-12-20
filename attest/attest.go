// Package attest produces the claims a provider presents to the coordinator.
package attest

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net"
	"net/url"

	"github.com/owizdom/offshoot/wire"
)

// Claims are the platform facts reported at register time and in every
// attestation response.
type Claims struct {
	Backend                                     string
	Privacy                                     wire.PrivacyCapabilities
	SIPEnabled, SecureBootEnabled, RDMADisabled bool
}

// Attester supplies claims and challenge signatures.
type Attester interface {
	Name() string
	// AllowsCoordinator returns nil only if this attester may be presented
	// to the coordinator at rawURL.
	AllowsCoordinator(rawURL string) error
	Claims() Claims
	// Sign returns the challenge signature for nonce (base64 text).
	Sign(nonce string) (string, error)
}

type devnet struct{}

// Devnet returns the self-asserting attester. Every claim it makes is
// self-asserted: nothing on this machine backs it. It exists only so a node
// can talk to a local coordinator, and it refuses any coordinator whose host
// is not loopback.
func Devnet() Attester { return devnet{} }

func (devnet) Name() string { return "devnet" }

var errNotLoopback = errors.New("the devnet attester only talks to a loopback coordinator (ws:// or http:// on localhost or a loopback IP)")

// AllowsCoordinator accepts only ws or http URLs whose host is exactly
// "localhost" or a loopback IP literal.
func (devnet) AllowsCoordinator(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "http") {
		return errNotLoopback
	}
	host := u.Hostname()
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return errNotLoopback
}

// Claims returns self-asserted devnet claims. They are not backed by any
// hardware or OS check.
func (devnet) Claims() Claims {
	return Claims{
		Backend: "mlx-swift",
		Privacy: wire.PrivacyCapabilities{
			TextBackendInprocess: true,
			TextProxyDisabled:    true,
			SIPEnabled:           true,
			AntiDebugEnabled:     true,
			CoreDumpsDisabled:    true,
			EnvScrubbed:          true,
		},
		SIPEnabled:        true,
		SecureBootEnabled: true,
		RDMADisabled:      true,
	}
}

// Sign returns base64 of SHA-256 over a fixed prefix and the nonce. It is
// not a real signature; it only proves the challenge was seen, and is valid
// only for a local devnet coordinator.
func (devnet) Sign(nonce string) (string, error) {
	sum := sha256.Sum256([]byte("offshoot-devnet:" + nonce))
	return base64.StdEncoding.EncodeToString(sum[:]), nil
}
