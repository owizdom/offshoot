package attest_test

import (
	"testing"

	"github.com/owizdom/offshoot/attest"
)

func TestDevnetName(t *testing.T) {
	if got := attest.Devnet().Name(); got != "devnet" {
		t.Fatalf("Name() = %q, want %q", got, "devnet")
	}
}

func TestDevnetAllowsLoopbackOnly(t *testing.T) {
	a := attest.Devnet()
	allowed := []string{
		"ws://127.0.0.1:8080/ws/provider",
		"ws://localhost:9/ws/provider",
		"ws://[::1]:8080/ws/provider",
		"http://127.0.0.5:1/",
	}
	for _, u := range allowed {
		if err := a.AllowsCoordinator(u); err != nil {
			t.Errorf("AllowsCoordinator(%q) = %v, want nil", u, err)
		}
	}
	refused := []string{
		"wss://api.darkbloom.dev/ws/provider",
		"ws://api.darkbloom.dev/ws/provider",
		"ws://192.168.1.10:8080/ws/provider",
		"ws://10.0.0.1/ws/provider",
		"ws://example.com/ws/provider",
		"ws://127.0.0.1.example.com/ws/provider",
		"wss://127.0.0.1:8080/ws/provider",
		"",
		"%zz",
		"http://[::1",
	}
	for _, u := range refused {
		if err := a.AllowsCoordinator(u); err == nil {
			t.Errorf("AllowsCoordinator(%q) = nil, want an error", u)
		}
	}
}

func TestDevnetClaims(t *testing.T) {
	c := attest.Devnet().Claims()
	if c.Backend != "mlx-swift" {
		t.Errorf("Backend = %q, want mlx-swift", c.Backend)
	}
	p := c.Privacy
	flags := map[string]bool{
		"TextBackendInprocess": p.TextBackendInprocess,
		"TextProxyDisabled":    p.TextProxyDisabled,
		"SIPEnabled":           p.SIPEnabled,
		"AntiDebugEnabled":     p.AntiDebugEnabled,
		"CoreDumpsDisabled":    p.CoreDumpsDisabled,
		"EnvScrubbed":          p.EnvScrubbed,
	}
	for name, v := range flags {
		if !v {
			t.Errorf("Privacy.%s = false, want true", name)
		}
	}
	if !c.SIPEnabled {
		t.Error("SIPEnabled = false, want true")
	}
	if !c.SecureBootEnabled {
		t.Error("SecureBootEnabled = false, want true")
	}
}

func TestDevnetSign(t *testing.T) {
	sig, err := attest.Devnet().Sign("bm9uY2UtMTIz")
	if err != nil {
		t.Fatalf("Sign returned error: %v", err)
	}
	if sig == "" {
		t.Fatal("Sign returned an empty signature")
	}
}
