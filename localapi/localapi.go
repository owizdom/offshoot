// Package localapi is the OpenAI-compatible HTTP surface of the node. It
// serves models from the local engine and, when the route allows, forwards
// requests the engine cannot take to the owner's Darkbloom account.
package localapi

import (
	"io"
	"net/http"
	"strings"

	"github.com/owizdom/offshoot/engine"
	"github.com/owizdom/offshoot/router"
)

const (
	version      = "0.1.0"
	maxBodyBytes = 32 << 20
)

// Config configures the handler.
type Config struct {
	Engine      engine.Engine
	Route       router.Route
	UpstreamURL string       // for example https://api.darkbloom.dev ; "" disables forwarding
	AccountKey  string       // "" means no key saved
	Client      *http.Client // for upstream calls; nil means a default client
}

type server struct {
	cfg    Config
	client *http.Client
}

// New returns the local API handler.
func New(cfg Config) http.Handler {
	s := &server{cfg: cfg}
	var c http.Client
	if cfg.Client != nil {
		c = *cfg.Client
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	s.client = &c
	return s
}

func (s *server) canForward() bool {
	return s.cfg.AccountKey != "" && s.cfg.UpstreamURL != ""
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && (path == "/health" || path == "/v1/health"):
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	case r.Method == http.MethodGet && path == "/v1/models":
		s.serveModels(w, r)
	case r.Method == http.MethodPost && isInference(path):
		s.serveInference(w, r)
	default:
		writeError(w, http.StatusNotFound, "not_found", "no such endpoint: "+r.Method+" "+path)
	}
}

func isInference(path string) bool {
	switch strings.TrimPrefix(path, "/v1") {
	case "/chat/completions", "/completions", "/responses":
		return true
	}
	return false
}

func (s *server) serveInference(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "could not read request body")
		return
	}
	if len(body) > maxBodyBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "request_too_large", "request body exceeds 32 MiB")
		return
	}
	loopback := router.IsLoopback(r.RemoteAddr)
	path := r.URL.Path

	if strings.TrimPrefix(path, "/v1") == "/chat/completions" && s.cfg.Engine != nil {
		var req struct {
			Model  string `json:"model"`
			Stream bool   `json:"stream"`
		}
		if jsonUnmarshal(body, &req) == nil && s.hasModel(r, req.Model) {
			s.serveLocal(w, r, body, req.Model, req.Stream)
			return
		}
	}

	const localStatus = http.StatusNotFound
	plan := router.Decide(s.cfg.Route, s.canForward(), loopback, r.Method, path, localStatus)
	if plan.Forward {
		s.forward(w, r, body, path, plan.Header)
		return
	}
	if s.cfg.Route != router.Local && s.cfg.AccountKey == "" && s.cfg.UpstreamURL != "" {
		writeError(w, localStatus, "account_key_needed", "no Darkbloom account key is saved, so the request cannot leave this PC")
		return
	}
	writeError(w, localStatus, "model_not_found", "the requested model is not served by this PC")
}

func (s *server) hasModel(r *http.Request, id string) bool {
	if id == "" {
		return false
	}
	ms, err := s.cfg.Engine.Models(r.Context())
	if err != nil {
		return false
	}
	for _, m := range ms {
		if m.ID == id {
			return true
		}
	}
	return false
}
