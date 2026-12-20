package localapi

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
)

const maxErrBody = 1 << 20

func (s *server) upstreamURL(path string) string {
	return strings.TrimRight(s.cfg.UpstreamURL, "/") + "/v1" + strings.TrimPrefix(path, "/v1")
}

// newUpstream builds an upstream request carrying exactly the contract
// headers. route "" omits X-Darkbloom-Route.
func (s *server) newUpstream(ctx context.Context, method, path, route string, body []byte, in http.Header) (*http.Request, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.upstreamURL(path), rd)
	if err != nil {
		return nil, err
	}
	if route != "" {
		req.Header.Set("X-Darkbloom-Route", route)
	}
	req.Header.Set("Authorization", "Bearer "+s.cfg.AccountKey)
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("User-Agent", "offshoot-local-router/"+version)
	ct, accept := "application/json", "*/*"
	if v := in.Get("Content-Type"); v != "" {
		ct = v
	}
	if v := in.Get("Accept"); v != "" {
		accept = v
	}
	if body != nil {
		req.Header.Set("Content-Type", ct)
	}
	req.Header.Set("Accept", accept)
	return req, nil
}

func (s *server) redact(b []byte) []byte {
	if s.cfg.AccountKey == "" {
		return b
	}
	return bytes.ReplaceAll(b, []byte(s.cfg.AccountKey), []byte("[account key]"))
}

func (s *server) forward(w http.ResponseWriter, r *http.Request, body []byte, path, route string) {
	resp, err := s.send(r, body, path, route)
	if err != nil {
		writeError(w, http.StatusBadGateway, "darkbloom_unreachable", "could not reach Darkbloom")
		return
	}
	if resp.StatusCode == http.StatusPaymentRequired && route == "prefer" {
		orig, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrBody))
		resp.Body.Close()
		second, err := s.send(r, body, path, "self")
		if err == nil {
			switch second.StatusCode {
			case 409, 429, 503:
				second.Body.Close()
			default:
				s.relay(w, second)
				return
			}
		}
		s.writeRaw(w, http.StatusPaymentRequired, resp.Header.Get("Content-Type"), orig)
		return
	}
	s.relay(w, resp)
}

func (s *server) send(r *http.Request, body []byte, path, route string) (*http.Response, error) {
	req, err := s.newUpstream(r.Context(), http.MethodPost, path, route, body, r.Header)
	if err != nil {
		return nil, err
	}
	return s.client.Do(req)
}

func (s *server) writeRaw(w http.ResponseWriter, status int, ct string, body []byte) {
	if ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(status)
	_, _ = w.Write(s.redact(body))
}

// relay writes an upstream response to the client.
func (s *server) relay(w http.ResponseWriter, resp *http.Response) {
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrBody))
		writeError(w, http.StatusBadGateway, "account_key_refused", "Darkbloom refused the saved account key")
		return
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		b, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrBody))
		s.writeRaw(w, resp.StatusCode, resp.Header.Get("Content-Type"), b)
		return
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(resp.StatusCode)
	fl, _ := w.(http.Flusher)
	buf := make([]byte, 8192)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}
