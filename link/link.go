// Package link holds a provider session with a coordinator.
package link

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/owizdom/offshoot/attest"
	"github.com/owizdom/offshoot/engine"
	"github.com/owizdom/offshoot/seal"
	"github.com/owizdom/offshoot/wire"
)

// Config configures Run.
type Config struct {
	URL            string // ws://host:port/ws/provider
	Keys           seal.KeyPair
	Attester       attest.Attester
	Engine         engine.Engine
	Hardware       wire.Hardware
	Models         []wire.Model
	Version        string
	HeartbeatEvery time.Duration // default 5 s
	ReconnectMin   time.Duration // default 1 s, doubles to ReconnectMax
	ReconnectMax   time.Duration // default 30 s
	Logf           func(format string, args ...any)
}

func (c *Config) logf(format string, args ...any) {
	if c.Logf != nil {
		c.Logf(format, args...)
	}
}

// Run holds a provider session until ctx is cancelled, reconnecting after a
// dropped socket. It returns ctx.Err() on cancellation, and returns an error
// without dialling if cfg.Attester refuses cfg.URL.
func Run(ctx context.Context, cfg Config) error {
	if cfg.Attester == nil {
		return errors.New("link: no attester configured")
	}
	if err := cfg.Attester.AllowsCoordinator(cfg.URL); err != nil {
		return err
	}
	if cfg.HeartbeatEvery <= 0 {
		cfg.HeartbeatEvery = 5 * time.Second
	}
	if cfg.ReconnectMin <= 0 {
		cfg.ReconnectMin = time.Second
	}
	if cfg.ReconnectMax <= 0 {
		cfg.ReconnectMax = 30 * time.Second
	}
	if cfg.ReconnectMax < cfg.ReconnectMin {
		cfg.ReconnectMax = cfg.ReconnectMin
	}
	backoff := cfg.ReconnectMin
	// The attester approved cfg.URL only. The default client follows HTTP
	// redirects, which would carry the handshake (and the attester's
	// self-asserted claims) to a host nobody approved, so a redirect fails
	// the dial and goes through the normal backoff.
	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return errors.New("link: coordinator redirected the websocket dial")
	}}
	for {
		registered := false
		conn, _, err := websocket.Dial(ctx, cfg.URL, &websocket.DialOptions{HTTPClient: hc})
		if err != nil {
			cfg.logf("link: dial: %v", err)
		} else {
			conn.SetReadLimit(32 << 20)
			registered, err = runSession(ctx, cfg, conn)
			cfg.logf("link: session ended: %v", err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if registered {
			backoff = cfg.ReconnectMin
		}
		t := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
		backoff *= 2
		if backoff > cfg.ReconnectMax {
			backoff = cfg.ReconnectMax
		}
	}
}
