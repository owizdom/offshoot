package link_test

import (
	"context"
	"encoding/base64"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/owizdom/offshoot/attest"
	"github.com/owizdom/offshoot/engine"
	"github.com/owizdom/offshoot/link"
	"github.com/owizdom/offshoot/seal"
	"github.com/owizdom/offshoot/wire"
)

// fakeEngine is a scripted engine.Engine.
type fakeEngine struct {
	mu      sync.Mutex
	bodies  [][]byte
	events  [][]byte
	usage   engine.Usage
	err     error
	block   bool          // block until ctx is cancelled or release is closed
	release chan struct{} // closes to let a blocked Chat return usage
	barrier int32         // when > 0, Chat waits until this many calls are in flight
	started chan struct{} // one send per Chat call (buffered)
	ctxDone chan struct{} // one send per Chat whose ctx was cancelled (buffered)
	inFlite atomic.Int32
	entered atomic.Int32 // calls ever started; never decremented, so the barrier latches
}

func newFakeEngine() *fakeEngine {
	return &fakeEngine{
		events: [][]byte{
			[]byte(`{"id":"c1","choices":[{"delta":{"content":"hel"}}]}`),
			[]byte(`{"id":"c1","choices":[{"delta":{"content":"lo"}}]}`),
		},
		usage:   engine.Usage{PromptTokens: 7, CompletionTokens: 3},
		release: make(chan struct{}),
		started: make(chan struct{}, 16),
		ctxDone: make(chan struct{}, 16),
	}
}

func (e *fakeEngine) Models(ctx context.Context) ([]engine.ModelInfo, error) {
	return []engine.ModelInfo{{ID: "model-a"}, {ID: "model-b"}}, nil
}

func (e *fakeEngine) calls() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.bodies)
}

func (e *fakeEngine) Chat(ctx context.Context, body []byte, emit func([]byte) error) (engine.Usage, error) {
	e.mu.Lock()
	e.bodies = append(e.bodies, append([]byte(nil), body...))
	e.mu.Unlock()
	e.started <- struct{}{}
	e.inFlite.Add(1)
	e.entered.Add(1)
	defer e.inFlite.Add(-1)

	if e.barrier > 0 {
		for e.entered.Load() < e.barrier {
			select {
			case <-ctx.Done():
				e.ctxDone <- struct{}{}
				return engine.Usage{}, &engine.Error{Status: 499, FailureCode: "cancelled", Message: "cancelled"}
			case <-time.After(5 * time.Millisecond):
			}
		}
	}
	if e.block {
		select {
		case <-ctx.Done():
			e.ctxDone <- struct{}{}
			return engine.Usage{}, &engine.Error{Status: 499, FailureCode: "cancelled", Message: "cancelled"}
		case <-e.release:
			return e.usage, nil
		}
	}
	for _, ev := range e.events {
		if err := emit(ev); err != nil {
			return engine.Usage{}, err
		}
	}
	if e.err != nil {
		return engine.Usage{}, e.err
	}
	return e.usage, nil
}

type harness struct {
	t      *testing.T
	fc     *fakeCoord
	eng    *fakeEngine
	keys   seal.KeyPair
	pub    string
	cancel context.CancelFunc
	done   chan error
	once   sync.Once
	err    error
}

func testModels() []wire.Model {
	return []wire.Model{
		{ID: "model-a", SizeBytes: 1 << 20, ModelType: "text", Quantization: "4bit"},
		{ID: "model-b", SizeBytes: 2 << 20, ModelType: "text", Quantization: "4bit"},
	}
}

func baseConfig(t *testing.T, url string, eng engine.Engine) link.Config {
	t.Helper()
	keys, err := seal.Generate()
	if err != nil {
		t.Fatal(err)
	}
	return link.Config{
		URL:            url,
		Keys:           keys,
		Attester:       attest.Devnet(),
		Engine:         eng,
		Hardware:       wire.Hardware{MachineModel: "Test PC", ChipName: "Test", MemoryGB: 32},
		Models:         testModels(),
		Version:        "test-1.2.3",
		HeartbeatEvery: time.Hour,
		ReconnectMin:   10 * time.Millisecond,
		ReconnectMax:   50 * time.Millisecond,
	}
}

func startNode(t *testing.T, eng *fakeEngine, mutate func(*link.Config)) *harness {
	t.Helper()
	fc := newFakeCoord(t)
	cfg := baseConfig(t, fc.url(), eng)
	if mutate != nil {
		mutate(&cfg)
	}
	ctx, cancel := context.WithCancel(context.Background())
	h := &harness{t: t, fc: fc, eng: eng, keys: cfg.Keys, pub: cfg.Keys.PublicBase64(),
		cancel: cancel, done: make(chan error, 1)}
	go func() { h.done <- link.Run(ctx, cfg) }()
	t.Cleanup(func() { h.stop() })
	return h
}

// stop cancels Run and waits for it to return; safe to call twice.
func (h *harness) stop() error {
	h.once.Do(func() {
		h.cancel()
		select {
		case h.err = <-h.done:
		case <-time.After(3 * time.Second):
			h.t.Error("link.Run did not return within 3s of cancellation")
			h.err = errors.New("run did not return")
		}
	})
	return h.err
}

func (h *harness) sendJob(id string, body []byte) *[32]byte {
	h.t.Helper()
	sealed, sec := sealRequest(h.t, h.pub, body)
	h.fc.send(map[string]any{"type": "inference_request", "request_id": id, "encrypted_body": sealed})
	return sec
}

var chatBody = []byte(`{"model":"model-a","messages":[{"role":"user","content":"hi"}],"stream":false}`)

func TestRegisterIsFirstFrame(t *testing.T) {
	h := startNode(t, newFakeEngine(), nil)
	h.fc.waitType("register")
	settle()
	fs := h.fc.snapshot()
	m := fs[0].m
	if m["type"] != "register" {
		t.Fatalf("first frame type = %v, want register", m["type"])
	}
	if n := len(ofType(fs, "register")); n != 1 {
		t.Errorf("register frames on one connection = %d, want 1", n)
	}
	if m["backend"] != "mlx-swift" {
		t.Errorf("backend = %v", m["backend"])
	}
	if m["public_key"] != h.pub {
		t.Errorf("public_key = %v, want %s", m["public_key"], h.pub)
	}
	if m["encrypted_response_chunks"] != true {
		t.Errorf("encrypted_response_chunks = %v", m["encrypted_response_chunks"])
	}
	if m["version"] != "test-1.2.3" {
		t.Errorf("version = %v", m["version"])
	}
	pc, _ := m["privacy_capabilities"].(map[string]any)
	for _, k := range []string{"text_backend_inprocess", "text_proxy_disabled", "sip_enabled",
		"anti_debug_enabled", "core_dumps_disabled", "env_scrubbed"} {
		if pc[k] != true {
			t.Errorf("privacy_capabilities.%s = %v, want true", k, pc[k])
		}
	}
	hw, _ := m["hardware"].(map[string]any)
	if hw["memory_gb"] != float64(32) {
		t.Errorf("hardware.memory_gb = %v, want 32", hw["memory_gb"])
	}
	models, _ := m["models"].([]any)
	if len(models) == 0 {
		t.Fatal("register has no models")
	}
	if id := models[0].(map[string]any)["id"]; id != "model-a" {
		t.Errorf("models[0].id = %v, want model-a", id)
	}
	for _, k := range []string{"attestation", "auth_token", "app_attest_protocol"} {
		if _, has := m[k]; has {
			t.Errorf("register carries forbidden key %q", k)
		}
	}
}

func TestChallengeIsAnswered(t *testing.T) {
	h := startNode(t, newFakeEngine(), nil)
	h.fc.waitType("register")
	nonce := base64.StdEncoding.EncodeToString([]byte("nonce-0123456789"))
	h.fc.send(map[string]any{"type": "attestation_challenge", "nonce": nonce,
		"timestamp": time.Now().UTC().Format(time.RFC3339)})
	m := h.fc.waitType("attestation_response").m
	if m["nonce"] != nonce {
		t.Errorf("nonce = %v, want %s", m["nonce"], nonce)
	}
	if m["public_key"] != h.pub {
		t.Errorf("public_key = %v, want %s", m["public_key"], h.pub)
	}
	if s, _ := m["signature"].(string); s == "" {
		t.Error("signature is empty")
	}
	if m["sip_enabled"] != true {
		t.Errorf("sip_enabled = %v", m["sip_enabled"])
	}
	if m["secure_boot_enabled"] != true {
		t.Errorf("secure_boot_enabled = %v", m["secure_boot_enabled"])
	}
	if _, has := m["rdma_disabled"]; !has {
		t.Error("rdma_disabled key missing")
	}
}

func TestHeartbeatsWhenIdle(t *testing.T) {
	h := startNode(t, newFakeEngine(), func(c *link.Config) { c.HeartbeatEvery = 40 * time.Millisecond })
	eventually(t, 4*time.Second, func() bool { return len(ofType(h.fc.snapshot(), "heartbeat")) >= 4 },
		"fewer than 4 heartbeats")
	hbs := ofType(h.fc.snapshot(), "heartbeat")
	if len(hbs) > 4 {
		hbs = hbs[:4]
	}
	for i, hb := range hbs {
		if hb["status"] != "idle" {
			t.Errorf("heartbeat %d status = %v, want idle", i, hb["status"])
		}
		am, has := hb["active_model"]
		if !has || am != nil {
			t.Errorf("heartbeat %d active_model = %v (present=%v), want null", i, am, has)
		}
		sm, _ := hb["system_metrics"].(map[string]any)
		if sm["thermal_state"] != "nominal" {
			t.Errorf("heartbeat %d thermal_state = %v", i, sm["thermal_state"])
		}
		bc, _ := hb["backend_capacity"].(map[string]any)
		slots, _ := bc["slots"].([]any)
		if len(slots) != 2 {
			t.Fatalf("heartbeat %d has %d slots, want 2", i, len(slots))
		}
		for j, want := range []string{"model-a", "model-b"} {
			s := slots[j].(map[string]any)
			if s["model"] != want || s["state"] != "idle" {
				t.Errorf("heartbeat %d slot %d = %v, want %s idle", i, j, s, want)
			}
		}
		seq, _ := bc["capacity_seq"].(float64)
		if seq != float64(i+1) {
			t.Errorf("heartbeat %d capacity_seq = %v, want %d", i, seq, i+1)
		}
	}
	var reg, hbAt []time.Time
	for _, f := range h.fc.snapshot() {
		switch f.m["type"] {
		case "register":
			reg = append(reg, f.at)
		case "heartbeat":
			hbAt = append(hbAt, f.at)
		}
	}
	if len(reg) == 0 || len(hbAt) < 4 {
		t.Fatalf("register frames %d heartbeats %d", len(reg), len(hbAt))
	}
	if d := hbAt[0].Sub(reg[0]); d < 25*time.Millisecond {
		t.Errorf("first heartbeat %v after register, want >= 25ms (one interval first)", d)
	}
	for i := 1; i < 4; i++ {
		gap := hbAt[i].Sub(hbAt[i-1])
		if gap < 20*time.Millisecond || gap > 400*time.Millisecond {
			t.Errorf("gap before heartbeat %d = %v, want within [20ms, 400ms]", i, gap)
		}
	}
}

func TestJobHappyPath(t *testing.T) {
	eng := newFakeEngine()
	h := startNode(t, eng, nil)
	h.fc.waitType("register")
	sec := h.sendJob("req-1", chatBody)
	term := h.fc.waitTerminal("req-1")
	settle()
	fs := h.fc.snapshot()

	if term["type"] != "inference_complete" {
		t.Fatalf("terminal = %v, want inference_complete", term)
	}
	if n := len(terminals(fs, "req-1")); n != 1 {
		t.Errorf("terminal frames = %d, want 1", n)
	}
	if n := len(ofType(fs, "inference_error")); n != 0 {
		t.Errorf("inference_error frames = %d, want 0", n)
	}
	eng.mu.Lock()
	bodies := append([][]byte(nil), eng.bodies...)
	eng.mu.Unlock()
	if len(bodies) != 1 || string(bodies[0]) != string(chatBody) {
		t.Fatalf("engine bodies = %q, want exactly %q", bodies, chatBody)
	}
	var seq []string
	for _, m := range forReq(fs, "req-1") {
		seq = append(seq, m["type"].(string))
	}
	want := []string{"inference_accepted", "inference_response_chunk", "inference_response_chunk", "inference_complete"}
	if len(seq) != len(want) {
		t.Fatalf("frame order = %v, want %v", seq, want)
	}
	for i := range want {
		if seq[i] != want[i] {
			t.Fatalf("frame order = %v, want %v", seq, want)
		}
	}
	var chunks []map[string]any
	for _, m := range forReq(fs, "req-1") {
		if m["type"] == "inference_response_chunk" {
			chunks = append(chunks, m)
		}
	}
	for i, ev := range eng.events {
		got := openChunk(t, chunks[i], h.pub, sec)
		if exp := "data: " + string(ev) + "\n\n"; got != exp {
			t.Errorf("chunk %d plaintext = %q, want %q", i, got, exp)
		}
	}
	u, _ := term["usage"].(map[string]any)
	if u["prompt_tokens"] != float64(7) || u["completion_tokens"] != float64(3) {
		t.Errorf("usage = %v, want prompt 7 completion 3", u)
	}
}

func TestHeartbeatServingWhileJobRuns(t *testing.T) {
	eng := newFakeEngine()
	eng.block = true
	h := startNode(t, eng, func(c *link.Config) { c.HeartbeatEvery = 20 * time.Millisecond })
	h.fc.waitType("register")
	h.sendJob("req-s", chatBody)
	select {
	case <-eng.started:
	case <-time.After(3 * time.Second):
		t.Fatal("engine never started")
	}
	hb, at := h.fc.waitFrame(0, "no serving heartbeat", func(f frame) bool {
		return f.m["type"] == "heartbeat" && f.m["status"] == "serving"
	})
	bc, _ := hb.m["backend_capacity"].(map[string]any)
	slots, _ := bc["slots"].([]any)
	var slotA map[string]any
	for _, s := range slots {
		if sm := s.(map[string]any); sm["model"] == "model-a" {
			slotA = sm
		}
	}
	if slotA == nil || slotA["state"] != "running" || slotA["num_running"] != float64(1) {
		t.Errorf("model-a slot = %v, want running with num_running 1", slotA)
	}
	close(eng.release)
	h.fc.waitTerminal("req-s")
	next := len(h.fc.snapshot())
	_ = at
	h.fc.waitFrame(next, "no idle heartbeat after job", func(f frame) bool {
		return f.m["type"] == "heartbeat" && f.m["status"] == "idle"
	})
}

func TestEngineFailure(t *testing.T) {
	eng := newFakeEngine()
	eng.events = nil
	eng.err = &engine.Error{Status: 503, FailureCode: "capacity", Message: "busy"}
	h := startNode(t, eng, nil)
	h.fc.waitType("register")
	h.sendJob("req-f", chatBody)
	term := h.fc.waitTerminal("req-f")
	settle()
	fs := h.fc.snapshot()
	if term["type"] != "inference_error" {
		t.Fatalf("terminal = %v, want inference_error", term)
	}
	if term["failure_code"] != "capacity" || term["status_code"] != float64(503) {
		t.Errorf("error frame = %v, want capacity/503", term)
	}
	if n := len(terminals(fs, "req-f")); n != 1 {
		t.Errorf("terminal frames = %d, want 1", n)
	}
	if n := len(ofType(fs, "inference_complete")); n != 0 {
		t.Errorf("inference_complete frames = %d, want 0", n)
	}
}

func TestUndecryptableBody(t *testing.T) {
	eng := newFakeEngine()
	h := startNode(t, eng, nil)
	h.fc.waitType("register")
	h.fc.send(map[string]any{"type": "inference_request", "request_id": "req-bad", "encrypted_body": garbageSealed(t)})
	term := h.fc.waitTerminal("req-bad")
	settle()
	if term["type"] != "inference_error" || term["failure_code"] != "encryption_failure" || term["status_code"] != float64(400) {
		t.Errorf("terminal = %v, want inference_error encryption_failure 400", term)
	}
	if n := len(terminals(h.fc.snapshot(), "req-bad")); n != 1 {
		t.Errorf("terminal frames = %d, want 1", n)
	}
	if n := eng.calls(); n != 0 {
		t.Errorf("engine called %d times, want 0", n)
	}
}

func TestCancelStopsEngine(t *testing.T) {
	eng := newFakeEngine()
	eng.block = true
	h := startNode(t, eng, nil)
	h.fc.waitType("register")
	h.sendJob("req-c", chatBody)
	select {
	case <-eng.started:
	case <-time.After(3 * time.Second):
		t.Fatal("engine never started")
	}
	h.fc.send(map[string]any{"type": "cancel", "request_id": "req-c"})
	select {
	case <-eng.ctxDone:
	case <-time.After(3 * time.Second):
		t.Fatal("engine context was not cancelled")
	}
	term := h.fc.waitTerminal("req-c")
	settle()
	fs := h.fc.snapshot()
	if term["type"] != "inference_error" || term["failure_code"] != "cancelled" || term["status_code"] != float64(499) {
		t.Errorf("terminal = %v, want inference_error cancelled 499", term)
	}
	if n := len(terminals(fs, "req-c")); n != 1 {
		t.Errorf("terminal frames = %d, want 1", n)
	}
}

func TestConcurrentJobs(t *testing.T) {
	eng := newFakeEngine()
	eng.barrier = 2 // each call waits until both are in flight
	h := startNode(t, eng, nil)
	h.fc.waitType("register")
	secs := map[string]*[32]byte{}
	for _, id := range []string{"req-1", "req-2"} {
		secs[id] = h.sendJob(id, chatBody)
	}
	for id := range secs {
		term := h.fc.waitTerminal(id)
		if term["type"] != "inference_complete" {
			t.Errorf("%s terminal = %v, want inference_complete", id, term)
		}
	}
	settle()
	fs := h.fc.snapshot()
	for id, sec := range secs {
		var types []string
		for _, m := range forReq(fs, id) {
			types = append(types, m["type"].(string))
			if m["type"] == "inference_response_chunk" {
				openChunk(t, m, h.pub, sec)
			}
		}
		if len(types) != 4 || types[0] != "inference_accepted" || types[3] != "inference_complete" {
			t.Errorf("%s frames = %v", id, types)
		}
	}
}

func TestUnknownInboundFramesAreIgnored(t *testing.T) {
	h := startNode(t, newFakeEngine(), nil)
	h.fc.waitType("register")
	for _, ty := range []string{"desired_models", "trust_status", "load_model"} {
		h.fc.send(map[string]any{"type": ty, "extra": 1})
	}
	h.fc.sendRaw("this is {not json")
	settle()
	nonce := base64.StdEncoding.EncodeToString([]byte("after-unknown"))
	h.fc.send(map[string]any{"type": "attestation_challenge", "nonce": nonce,
		"timestamp": time.Now().UTC().Format(time.RFC3339)})
	if m := h.fc.waitType("attestation_response").m; m["nonce"] != nonce {
		t.Errorf("nonce = %v, want %s", m["nonce"], nonce)
	}
	if n := h.fc.connCount(); n != 1 {
		t.Errorf("connections = %d, want 1 (session must survive unknown frames)", n)
	}
}

func TestReconnectRegistersAgain(t *testing.T) {
	h := startNode(t, newFakeEngine(), nil)
	h.fc.waitType("register")
	h.fc.closeConn()
	eventually(t, 4*time.Second, func() bool {
		for _, f := range h.fc.snapshot() {
			if f.conn == 2 && f.m["type"] == "register" {
				return true
			}
		}
		return false
	}, "no register on a second connection")
}

func TestRunReturnsCanceled(t *testing.T) {
	h := startNode(t, newFakeEngine(), nil)
	h.fc.waitType("register")
	if err := h.stop(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run returned %v, want context.Canceled", err)
	}
}

// refuser is an Attester that refuses every URL.
type refuser struct {
	mu   sync.Mutex
	seen []string
}

func (r *refuser) Name() string { return "refuser" }
func (r *refuser) AllowsCoordinator(u string) error {
	r.mu.Lock()
	r.seen = append(r.seen, u)
	r.mu.Unlock()
	return errors.New("refused")
}
func (r *refuser) Claims() attest.Claims       { return attest.Claims{Backend: "mlx-swift"} }
func (r *refuser) Sign(string) (string, error) { return "sig", nil }

func TestRefusalOfNonLoopbackURLs(t *testing.T) {
	for _, u := range []string{
		"wss://api.darkbloom.dev/ws/provider",
		"ws://example.com/ws/provider",
	} {
		cfg := baseConfig(t, u, newFakeEngine())
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		start := time.Now()
		err := link.Run(ctx, cfg)
		el := time.Since(start)
		cancel()
		if err == nil {
			t.Errorf("%s: Run returned nil, want an error", u)
			continue
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: Run returned a context error %v, want a refusal", u, err)
		}
		if el >= time.Second {
			t.Errorf("%s: Run took %v, want < 1s", u, el)
		}
	}
}

func TestRefusingAttesterNeverDials(t *testing.T) {
	fc := newFakeCoord(t)
	cfg := baseConfig(t, fc.url(), newFakeEngine())
	r := &refuser{}
	cfg.Attester = r
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	err := link.Run(ctx, cfg)
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run returned %v, want a refusal error", err)
	}
	if el := time.Since(start); el >= time.Second {
		t.Errorf("Run took %v, want < 1s", el)
	}
	settle()
	if n := fc.connCount(); n != 0 {
		t.Errorf("fake coordinator saw %d connections, want 0", n)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.seen) == 0 || r.seen[0] != fc.url() {
		t.Errorf("attester asked about %v, want %s", r.seen, fc.url())
	}
}
