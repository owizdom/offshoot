package localapi_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/owizdom/offshoot/engine"
	"github.com/owizdom/offshoot/localapi"
	"github.com/owizdom/offshoot/router"
)

var _ http.Handler = localapi.New(localapi.Config{})

const testKey = "sk-test-KEY-12345"
const remotePeer = "192.168.1.50:40000"

// ---- fake engine ----

type fakeEngine struct {
	models []string
	events []string
	usage  engine.Usage
	err    error

	mu    sync.Mutex
	calls int
}

func (f *fakeEngine) Models(ctx context.Context) ([]engine.ModelInfo, error) {
	var out []engine.ModelInfo
	for _, m := range f.models {
		out = append(out, engine.ModelInfo{ID: m})
	}
	return out, nil
}

func (f *fakeEngine) Chat(ctx context.Context, body []byte, emit func([]byte) error) (engine.Usage, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	for _, e := range f.events {
		if err := emit([]byte(e)); err != nil {
			return engine.Usage{}, err
		}
	}
	return f.usage, f.err
}

func (f *fakeEngine) chatCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// ---- stub upstream ----

type recorded struct {
	Method string
	Path   string
	Header http.Header
	Body   []byte
}

type stub struct {
	*httptest.Server
	mu   sync.Mutex
	reqs []recorded
}

func newStub(t *testing.T, h func(n int, r recorded, w http.ResponseWriter)) *stub {
	t.Helper()
	s := &stub{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		rec := recorded{Method: r.Method, Path: r.URL.Path, Header: r.Header.Clone(), Body: b}
		s.mu.Lock()
		s.reqs = append(s.reqs, rec)
		n := len(s.reqs)
		s.mu.Unlock()
		h(n, rec, w)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *stub) recs() []recorded {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]recorded(nil), s.reqs...)
}

func jsonReply(status int, body string) func(int, recorded, http.ResponseWriter) {
	return func(_ int, _ recorded, w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, body)
	}
}

func newAPI(t *testing.T, cfg localapi.Config) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(localapi.New(cfg))
	t.Cleanup(srv.Close)
	return srv
}

func do(t *testing.T, method, url, body string, hdr map[string]string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

// remoteDo drives the handler directly as a non-loopback peer.
func remoteDo(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = remotePeer
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func errBody(t *testing.T, b []byte) (msg, typ, code string) {
	t.Helper()
	var v struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("error body not JSON: %q", b)
	}
	return v.Error.Message, v.Error.Type, v.Error.Code
}

const chatBody = `{"model":"remote-model","messages":[{"role":"user","content":"hi"}]}`

func localEngine() *fakeEngine {
	return &fakeEngine{models: []string{"local-m"}}
}

// ---- tests ----

func TestHealth(t *testing.T) {
	srv := newAPI(t, localapi.Config{Engine: localEngine(), Route: router.Local})
	for _, p := range []string{"/health", "/v1/health"} {
		resp, _ := do(t, "GET", srv.URL+p, "", nil)
		if resp.StatusCode != 200 {
			t.Errorf("%s: status %d", p, resp.StatusCode)
		}
	}
}

func scriptedEngine() *fakeEngine {
	return &fakeEngine{
		models: []string{"local-m"},
		events: []string{
			`{"choices":[{"delta":{"role":"assistant","content":"Hel"}}]}`,
			`{"choices":[{"delta":{"content":"lo, "}}]}`,
			`{"choices":[{"delta":{"content":"world"}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"length"}]}`,
		},
		usage: engine.Usage{PromptTokens: 7, CompletionTokens: 3},
	}
}

func TestLocalNonStreaming(t *testing.T) {
	up := newStub(t, jsonReply(200, `{}`))
	srv := newAPI(t, localapi.Config{Engine: scriptedEngine(), Route: router.Mine, UpstreamURL: up.URL, AccountKey: testKey})
	resp, b := do(t, "POST", srv.URL+"/v1/chat/completions",
		`{"model":"local-m","messages":[{"role":"user","content":"hi"}]}`,
		map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != 200 {
		t.Fatalf("status %d body %s", resp.StatusCode, b)
	}
	var v struct {
		Object  string `json:"object"`
		Choices []struct {
			Message struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("bad json %q: %v", b, err)
	}
	if v.Object != "chat.completion" {
		t.Errorf("object %q", v.Object)
	}
	if len(v.Choices) != 1 {
		t.Fatalf("choices %d", len(v.Choices))
	}
	c := v.Choices[0]
	if c.Message.Content != "Hello, world" || c.Message.Role != "assistant" || c.FinishReason != "length" {
		t.Errorf("choice %+v", c)
	}
	if v.Usage.PromptTokens != 7 || v.Usage.CompletionTokens != 3 {
		t.Errorf("usage %+v", v.Usage)
	}
	if n := len(up.recs()); n != 0 {
		t.Errorf("upstream saw %d requests", n)
	}
}

func TestLocalStreaming(t *testing.T) {
	eng := scriptedEngine()
	srv := newAPI(t, localapi.Config{Engine: eng, Route: router.Local})
	resp, b := do(t, "POST", srv.URL+"/v1/chat/completions",
		`{"model":"local-m","stream":true,"messages":[]}`,
		map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("content-type %q", ct)
	}
	var want strings.Builder
	for _, e := range eng.events {
		want.WriteString("data: " + e + "\n\n")
	}
	want.WriteString("data: [DONE]\n\n")
	if string(b) != want.String() {
		t.Errorf("body mismatch\n got: %q\nwant: %q", b, want.String())
	}
	if n := strings.Count(string(b), "[DONE]"); n != 1 {
		t.Errorf("[DONE] count %d", n)
	}
}

func TestModelNotFoundRouteLocal(t *testing.T) {
	up := newStub(t, jsonReply(200, `{}`))
	srv := newAPI(t, localapi.Config{Engine: localEngine(), Route: router.Local, UpstreamURL: up.URL, AccountKey: testKey})
	resp, b := do(t, "POST", srv.URL+"/v1/chat/completions", chatBody, map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != 404 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	msg, typ, code := errBody(t, b)
	if code != "model_not_found" || typ != "invalid_request_error" || msg == "" {
		t.Errorf("error %q %q %q", msg, typ, code)
	}
	if len(up.recs()) != 0 {
		t.Error("upstream contacted")
	}
}

func hasHdr(h http.Header, k string) bool {
	_, ok := h[http.CanonicalHeaderKey(k)]
	return ok
}

var requiredFwdHeaders = []string{"X-Darkbloom-Route", "Authorization", "Accept-Encoding", "User-Agent", "Content-Type", "Accept"}

// assertHeaderSet checks the upstream saw every required header and nothing
// outside the allowed set.
func assertHeaderSet(t *testing.T, h http.Header) {
	t.Helper()
	allowed := map[string]bool{"Content-Length": true}
	for _, k := range requiredFwdHeaders {
		allowed[k] = true
		if !hasHdr(h, k) {
			t.Errorf("required header %s missing; got %v", k, h)
		}
	}
	for k := range h {
		if !allowed[http.CanonicalHeaderKey(k)] {
			t.Errorf("unexpected header forwarded: %s", k)
		}
	}
}

func TestForwardAcceptHeader(t *testing.T) {
	for _, tc := range []struct{ name, send, want string }{
		{"absent", "", "*/*"},
		{"event-stream", "text/event-stream", "text/event-stream"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			up := newStub(t, jsonReply(200, `{"ok":true}`))
			srv := newAPI(t, localapi.Config{Engine: localEngine(), Route: router.Mine, UpstreamURL: up.URL, AccountKey: testKey})
			req, err := http.NewRequest("POST", srv.URL+"/v1/chat/completions", strings.NewReader(chatBody))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Del("Accept")
			if tc.send != "" {
				req.Header.Set("Accept", tc.send)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			rs := up.recs()
			if len(rs) != 1 {
				t.Fatalf("upstream saw %d", len(rs))
			}
			if vs := rs[0].Header.Values("Accept"); len(vs) != 1 || vs[0] != tc.want {
				t.Errorf("Accept = %v, want exactly %q", vs, tc.want)
			}
			assertHeaderSet(t, rs[0].Header)
		})
	}
}

func TestForwardMineExactRequest(t *testing.T) {
	up := newStub(t, jsonReply(200, `{"id":"up-1","object":"chat.completion"}`))
	srv := newAPI(t, localapi.Config{Engine: localEngine(), Route: router.Mine, UpstreamURL: up.URL, AccountKey: testKey})
	body := "{ \"model\" :  \"remote-model\",\n \"unknown_key\":{\"a\":1} ,\"messages\":[ ]  }"
	resp, b := do(t, "POST", srv.URL+"/v1/chat/completions", body, map[string]string{
		"Content-Type":      "application/json; charset=utf-8",
		"Cookie":            "session=abc",
		"X-Custom":          "yes",
		"Referer":           "http://example.test/",
		"Origin":            "http://example.test",
		"X-Api-Key":         "client-key",
		"X-Forwarded-For":   "10.1.2.3",
		"Authorization":     "Bearer client-secret",
		"X-Darkbloom-Route": "network",
	})
	if resp.StatusCode != 200 {
		t.Fatalf("status %d body %s", resp.StatusCode, b)
	}
	if string(b) != `{"id":"up-1","object":"chat.completion"}` {
		t.Errorf("relayed body %q", b)
	}
	rs := up.recs()
	if len(rs) != 1 {
		t.Fatalf("upstream saw %d", len(rs))
	}
	r := rs[0]
	if r.Method != "POST" || r.Path != "/v1/chat/completions" {
		t.Errorf("%s %s", r.Method, r.Path)
	}
	if got := r.Header.Get("X-Darkbloom-Route"); got != "self" {
		t.Errorf("route header %q", got)
	}
	if got := r.Header.Get("Authorization"); got != "Bearer "+testKey {
		t.Errorf("authorization %q", got)
	}
	if got := r.Header.Get("Accept-Encoding"); got != "identity" {
		t.Errorf("accept-encoding %q", got)
	}
	if got := r.Header.Get("User-Agent"); !strings.HasPrefix(got, "offshoot-local-router/") {
		t.Errorf("user-agent %q", got)
	}
	if got := r.Header.Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Errorf("content-type %q", got)
	}
	if string(r.Body) != body {
		t.Errorf("body re-encoded: %q", r.Body)
	}
	for _, k := range []string{"Cookie", "X-Custom", "Referer", "Origin", "X-Api-Key", "X-Forwarded-For"} {
		if hasHdr(r.Header, k) {
			t.Errorf("%s forwarded", k)
		}
	}
	assertHeaderSet(t, r.Header)
	if got := r.Header.Get("Accept"); got != "*/*" {
		t.Errorf("accept with no client Accept = %q, want */*", got)
	}
	if vs := r.Header.Values("Authorization"); len(vs) != 1 {
		t.Errorf("authorization values %v", vs)
	}
	if vs := r.Header.Values("X-Darkbloom-Route"); len(vs) != 1 {
		t.Errorf("route values %v", vs)
	}
}

func TestForwardMineFirstPeers(t *testing.T) {
	up := newStub(t, jsonReply(200, `{"ok":true}`))
	h := localapi.New(localapi.Config{Engine: localEngine(), Route: router.MineFirst, UpstreamURL: up.URL, AccountKey: testKey})
	srv := httptest.NewServer(h)
	defer srv.Close()

	resp, _ := do(t, "POST", srv.URL+"/v1/chat/completions", chatBody, map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != 200 {
		t.Fatalf("loopback status %d", resp.StatusCode)
	}
	rec := remoteDo(h, "POST", "/v1/chat/completions", chatBody)
	if rec.Code != 200 {
		t.Fatalf("remote status %d", rec.Code)
	}
	rs := up.recs()
	if len(rs) != 2 {
		t.Fatalf("upstream saw %d", len(rs))
	}
	if got := rs[0].Header.Get("X-Darkbloom-Route"); got != "prefer" {
		t.Errorf("loopback header %q", got)
	}
	if got := rs[1].Header.Get("X-Darkbloom-Route"); got != "self" {
		t.Errorf("remote header %q", got)
	}
}

func TestForwardUnprefixedPath(t *testing.T) {
	up := newStub(t, jsonReply(200, `{}`))
	srv := newAPI(t, localapi.Config{Engine: localEngine(), Route: router.Mine, UpstreamURL: up.URL, AccountKey: testKey})
	resp, _ := do(t, "POST", srv.URL+"/chat/completions", chatBody, map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	rs := up.recs()
	if len(rs) != 1 || rs[0].Path != "/v1/chat/completions" {
		t.Fatalf("recs %+v", rs)
	}
}

func TestStreamingRelay(t *testing.T) {
	chunks := []string{"data: {\"a\":1}\n\n", "data: {\"b\":2}\n\n", "data: [DONE]\n\n"}
	up := newStub(t, func(_ int, _ recorded, w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		for _, c := range chunks {
			io.WriteString(w, c)
			w.(http.Flusher).Flush()
		}
	})
	srv := newAPI(t, localapi.Config{Engine: localEngine(), Route: router.Mine, UpstreamURL: up.URL, AccountKey: testKey})
	resp, b := do(t, "POST", srv.URL+"/v1/chat/completions", chatBody, map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("content-type %q", ct)
	}
	if string(b) != strings.Join(chunks, "") {
		t.Errorf("body %q", b)
	}
}

func TestRetry402PreferThenSelf(t *testing.T) {
	up := newStub(t, func(n int, r recorded, w http.ResponseWriter) {
		if n == 1 {
			jsonReply(402, `{"error":"pay"}`)(n, r, w)
			return
		}
		jsonReply(200, `{"id":"second"}`)(n, r, w)
	})
	srv := newAPI(t, localapi.Config{Engine: localEngine(), Route: router.MineFirst, UpstreamURL: up.URL, AccountKey: testKey})
	resp, b := do(t, "POST", srv.URL+"/v1/chat/completions", chatBody, map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != 200 || string(b) != `{"id":"second"}` {
		t.Fatalf("status %d body %s", resp.StatusCode, b)
	}
	rs := up.recs()
	if len(rs) != 2 {
		t.Fatalf("upstream saw %d", len(rs))
	}
	if rs[0].Header.Get("X-Darkbloom-Route") != "prefer" || rs[1].Header.Get("X-Darkbloom-Route") != "self" {
		t.Errorf("headers %q then %q", rs[0].Header.Get("X-Darkbloom-Route"), rs[1].Header.Get("X-Darkbloom-Route"))
	}
	if string(rs[0].Body) != chatBody || string(rs[1].Body) != chatBody {
		t.Error("retry body differs")
	}
}

func TestRetry402ReturnsOriginalWhenSelfFails(t *testing.T) {
	for _, second := range []int{409, 429, 503} {
		up := newStub(t, func(n int, r recorded, w http.ResponseWriter) {
			if n == 1 {
				jsonReply(402, `{"error":"original-402"}`)(n, r, w)
				return
			}
			jsonReply(second, `{"error":"second"}`)(n, r, w)
		})
		srv := newAPI(t, localapi.Config{Engine: localEngine(), Route: router.MineFirst, UpstreamURL: up.URL, AccountKey: testKey})
		resp, b := do(t, "POST", srv.URL+"/v1/chat/completions", chatBody, map[string]string{"Content-Type": "application/json"})
		if resp.StatusCode != 402 || string(b) != `{"error":"original-402"}` {
			t.Errorf("second=%d: status %d body %s", second, resp.StatusCode, b)
		}
		if n := len(up.recs()); n != 2 {
			t.Errorf("second=%d: upstream saw %d", second, n)
		}
	}
}

func TestNo402RetryForSelf(t *testing.T) {
	up := newStub(t, jsonReply(402, `{"error":"pay"}`))
	srv := newAPI(t, localapi.Config{Engine: localEngine(), Route: router.Mine, UpstreamURL: up.URL, AccountKey: testKey})
	resp, _ := do(t, "POST", srv.URL+"/v1/chat/completions", chatBody, map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != 402 {
		t.Errorf("status %d", resp.StatusCode)
	}
	if n := len(up.recs()); n != 1 {
		t.Errorf("upstream saw %d", n)
	}
}

func TestNoKeyNothingForwarded(t *testing.T) {
	up := newStub(t, jsonReply(200, `{}`))
	srv := newAPI(t, localapi.Config{Engine: localEngine(), Route: router.Mine, UpstreamURL: up.URL, AccountKey: ""})
	resp, b := do(t, "POST", srv.URL+"/v1/chat/completions", chatBody, map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != 404 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	_, _, code := errBody(t, b)
	if code != "account_key_needed" {
		t.Errorf("code %q", code)
	}
	if len(up.recs()) != 0 {
		t.Error("upstream contacted")
	}
}

func TestUpstreamUnreachable(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	srv := newAPI(t, localapi.Config{Engine: localEngine(), Route: router.Mine, UpstreamURL: "http://" + addr, AccountKey: testKey})
	resp, b := do(t, "POST", srv.URL+"/v1/chat/completions", chatBody, map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != 502 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	_, typ, code := errBody(t, b)
	if code != "darkbloom_unreachable" || typ != "server_error" {
		t.Errorf("type %q code %q", typ, code)
	}
}

func TestUpstreamKeyRefused(t *testing.T) {
	for _, st := range []int{401, 403} {
		up := newStub(t, jsonReply(st, `{"error":"nope"}`))
		srv := newAPI(t, localapi.Config{Engine: localEngine(), Route: router.Mine, UpstreamURL: up.URL, AccountKey: testKey})
		resp, b := do(t, "POST", srv.URL+"/v1/chat/completions", chatBody, map[string]string{"Content-Type": "application/json"})
		if resp.StatusCode != 502 {
			t.Errorf("upstream %d: status %d", st, resp.StatusCode)
			continue
		}
		_, typ, code := errBody(t, b)
		if code != "account_key_refused" || typ != "server_error" {
			t.Errorf("upstream %d: type %q code %q", st, typ, code)
		}
	}
}

func TestUpstreamErrorKeyRedacted(t *testing.T) {
	up := newStub(t, jsonReply(500, `{"error":{"message":"bad key `+testKey+` seen"}}`))
	srv := newAPI(t, localapi.Config{Engine: localEngine(), Route: router.Mine, UpstreamURL: up.URL, AccountKey: testKey})
	resp, b := do(t, "POST", srv.URL+"/v1/chat/completions", chatBody, map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != 500 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if strings.Contains(string(b), testKey) {
		t.Errorf("key leaked: %s", b)
	}
	if !strings.Contains(string(b), "[account key]") {
		t.Errorf("no redaction marker: %s", b)
	}
}

func TestUpstreamRedirectNotFollowed(t *testing.T) {
	second := newStub(t, jsonReply(200, `{"followed":true}`))
	up := newStub(t, func(_ int, _ recorded, w http.ResponseWriter) {
		w.Header().Set("Location", second.URL+"/v1/chat/completions")
		w.WriteHeader(302)
	})
	srv := newAPI(t, localapi.Config{Engine: localEngine(), Route: router.Mine, UpstreamURL: up.URL, AccountKey: testKey})
	do(t, "POST", srv.URL+"/v1/chat/completions", chatBody, map[string]string{"Content-Type": "application/json"})
	if n := len(second.recs()); n != 0 {
		t.Errorf("redirect followed, second stub saw %d", n)
	}
	if n := len(up.recs()); n != 1 {
		t.Errorf("first stub saw %d", n)
	}
}

// ---- /v1/models ----

func modelsStub(t *testing.T, self, network string, status int) *stub {
	return newStub(t, func(n int, r recorded, w http.ResponseWriter) {
		body := network
		if hasHdr(r.Header, "X-Darkbloom-Route") {
			body = self
		}
		jsonReply(status, body)(n, r, w)
	})
}

const (
	selfList = `{"object":"list","data":[{"id":"b"},{"id":"c"}]}`
	netList  = `{"object":"list","data":[{"id":"c"},{"id":"d"}]}`
)

type modelEntry struct{ ID, OwnedBy string }

func listModels(t *testing.T, resp []byte) []modelEntry {
	t.Helper()
	var v struct {
		Object string `json:"object"`
		Data   []struct {
			ID      string `json:"id"`
			OwnedBy string `json:"owned_by"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp, &v); err != nil {
		t.Fatalf("bad json %q", resp)
	}
	if v.Object != "list" {
		t.Errorf("object %q", v.Object)
	}
	var out []modelEntry
	for _, d := range v.Data {
		out = append(out, modelEntry{d.ID, d.OwnedBy})
	}
	return out
}

func eq(a, b []modelEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func abEngine() *fakeEngine { return &fakeEngine{models: []string{"a", "b"}} }

func countNetworkLists(s *stub) int {
	n := 0
	for _, r := range s.recs() {
		if !hasHdr(r.Header, "X-Darkbloom-Route") {
			n++
		}
	}
	return n
}

func TestModelsMineFirstLoopback(t *testing.T) {
	up := modelsStub(t, selfList, netList, 200)
	srv := newAPI(t, localapi.Config{Engine: abEngine(), Route: router.MineFirst, UpstreamURL: up.URL, AccountKey: testKey})
	resp, b := do(t, "GET", srv.URL+"/v1/models", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	want := []modelEntry{{"a", "this-pc"}, {"b", "this-pc"}, {"c", "mine"}, {"d", "darkbloom"}}
	if got := listModels(t, b); !eq(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
	for _, r := range up.recs() {
		if r.Method != "GET" || r.Path != "/v1/models" {
			t.Errorf("upstream %s %s", r.Method, r.Path)
		}
		if hasHdr(r.Header, "X-Darkbloom-Route") && r.Header.Get("X-Darkbloom-Route") != "self" {
			t.Errorf("route header %q", r.Header.Get("X-Darkbloom-Route"))
		}
		if r.Header.Get("Authorization") != "Bearer "+testKey {
			t.Errorf("authorization %q", r.Header.Get("Authorization"))
		}
	}
}

func TestModelsMine(t *testing.T) {
	up := modelsStub(t, selfList, netList, 200)
	srv := newAPI(t, localapi.Config{Engine: abEngine(), Route: router.Mine, UpstreamURL: up.URL, AccountKey: testKey})
	_, b := do(t, "GET", srv.URL+"/v1/models", "", nil)
	want := []modelEntry{{"a", "this-pc"}, {"b", "this-pc"}, {"c", "mine"}}
	if got := listModels(t, b); !eq(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
	if n := countNetworkLists(up); n != 0 {
		t.Errorf("network list requested %d times", n)
	}
}

func TestModelsMineFirstNonLoopback(t *testing.T) {
	up := modelsStub(t, selfList, netList, 200)
	h := localapi.New(localapi.Config{Engine: abEngine(), Route: router.MineFirst, UpstreamURL: up.URL, AccountKey: testKey})
	rec := remoteDo(h, "GET", "/v1/models", "")
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	want := []modelEntry{{"a", "this-pc"}, {"b", "this-pc"}, {"c", "mine"}}
	if got := listModels(t, rec.Body.Bytes()); !eq(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
	if n := countNetworkLists(up); n != 0 {
		t.Errorf("network list requested %d times", n)
	}
}

func TestModelsLocalAndNoKey(t *testing.T) {
	cases := []struct {
		name  string
		route router.Route
		key   string
	}{
		{"local", router.Local, testKey},
		{"no key", router.MineFirst, ""},
	}
	for _, c := range cases {
		up := modelsStub(t, selfList, netList, 200)
		srv := newAPI(t, localapi.Config{Engine: abEngine(), Route: c.route, UpstreamURL: up.URL, AccountKey: c.key})
		resp, b := do(t, "GET", srv.URL+"/v1/models", "", nil)
		if resp.StatusCode != 200 {
			t.Errorf("%s: status %d", c.name, resp.StatusCode)
		}
		want := []modelEntry{{"a", "this-pc"}, {"b", "this-pc"}}
		if got := listModels(t, b); !eq(got, want) {
			t.Errorf("%s: got %v want %v", c.name, got, want)
		}
		if n := len(up.recs()); n != 0 {
			t.Errorf("%s: upstream saw %d", c.name, n)
		}
	}
}

func TestModelsUpstreamFailing(t *testing.T) {
	up := modelsStub(t, `{"error":"x"}`, `{"error":"x"}`, 500)
	srv := newAPI(t, localapi.Config{Engine: abEngine(), Route: router.MineFirst, UpstreamURL: up.URL, AccountKey: testKey})
	resp, b := do(t, "GET", srv.URL+"/v1/models", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	want := []modelEntry{{"a", "this-pc"}, {"b", "this-pc"}}
	if got := listModels(t, b); !eq(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
}

// ---- body limit ----

type repeatReader struct{}

func (repeatReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	return len(p), nil
}

func TestBodyOver32MiB(t *testing.T) {
	up := newStub(t, jsonReply(200, `{}`))
	h := localapi.New(localapi.Config{Engine: localEngine(), Route: router.Mine, UpstreamURL: up.URL, AccountKey: testKey})
	prefix := `{"model":"remote-model","messages":[],"pad":"`
	r := io.MultiReader(strings.NewReader(prefix), io.LimitReader(repeatReader{}, (32<<20+1)-int64(len(prefix))))
	req := httptest.NewRequest("POST", "/v1/chat/completions", r)
	req.RemoteAddr = "127.0.0.1:5000"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 413 {
		t.Fatalf("status %d", rec.Code)
	}
	if n := len(up.recs()); n != 0 {
		t.Errorf("upstream saw %d", n)
	}
}
