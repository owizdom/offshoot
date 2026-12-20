package localapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/owizdom/offshoot/router"
)

type modelEntry struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
}

func (s *server) serveModels(w http.ResponseWriter, r *http.Request) {
	seen := map[string]bool{}
	data := []modelEntry{}
	add := func(ids []string, owner string) {
		for _, id := range ids {
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			data = append(data, modelEntry{ID: id, Object: "model", OwnedBy: owner})
		}
	}
	if s.cfg.Engine != nil {
		if ms, err := s.cfg.Engine.Models(r.Context()); err == nil {
			ids := make([]string, 0, len(ms))
			for _, m := range ms {
				ids = append(ids, m.ID)
			}
			add(ids, "this-pc")
		}
	}
	if s.cfg.Route != router.Local && s.canForward() {
		add(s.upstreamModels(r.Context(), "self", r.Header), "mine")
		if router.Effective(s.cfg.Route, router.IsLoopback(r.RemoteAddr)) == router.MineFirst {
			add(s.upstreamModels(r.Context(), "", r.Header), "darkbloom")
		}
	}
	b, _ := json.Marshal(map[string]any{"object": "list", "data": data})
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}

// upstreamModels lists model ids from upstream; any failure yields nil.
func (s *server) upstreamModels(ctx context.Context, route string, in http.Header) []string {
	req, err := s.newUpstream(ctx, http.MethodGet, "/v1/models", route, nil, in)
	if err != nil {
		return nil
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return nil
	}
	var v struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.Unmarshal(b, &v) != nil {
		return nil
	}
	ids := make([]string, 0, len(v.Data))
	for _, d := range v.Data {
		ids = append(ids, d.ID)
	}
	return ids
}
