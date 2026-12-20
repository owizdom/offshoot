package link_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/owizdom/offshoot/attest"
	"github.com/owizdom/offshoot/link"
)

func TestRunDoesNotFollowRedirects(t *testing.T) {
	for _, code := range []int{http.StatusTemporaryRedirect, http.StatusFound, http.StatusMovedPermanently} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			target := newFakeCoord(t)
			var hits atomic.Int32
			redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				http.Redirect(w, r, "http"+strings.TrimPrefix(target.url(), "ws"), code)
			}))
			t.Cleanup(redir.Close)

			cfg := baseConfig(t, "ws"+strings.TrimPrefix(redir.URL, "http")+"/ws/provider", newFakeEngine())
			cfg.Attester = attest.Devnet()
			cfg.ReconnectMin = 10 * time.Millisecond
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- link.Run(ctx, cfg) }()
			for i := 0; i < 6; i++ {
				time.Sleep(50 * time.Millisecond)
			}
			cancel()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("link.Run did not return after cancel")
			}
			if hits.Load() < 1 {
				t.Error("redirecting server was never contacted")
			}
			if n := target.connCount(); n != 0 {
				t.Errorf("redirect target accepted %d connections, want 0", n)
			}
			if n := len(target.snapshot()); n != 0 {
				t.Errorf("redirect target received %d frames, want 0", n)
			}
		})
	}
}
