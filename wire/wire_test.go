package wire

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"
)

func decode(t *testing.T, msg any) map[string]any {
	t.Helper()
	b, err := Marshal(msg)
	if err != nil {
		t.Fatalf("Marshal(%T) error: %v", msg, err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("Marshal(%T) output is not a JSON object: %v: %s", msg, err, b)
	}
	return m
}

func keys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sub(t *testing.T, m map[string]any, key string) map[string]any {
	t.Helper()
	v, ok := m[key]
	if !ok {
		t.Fatalf("missing key %q in %v", key, keys(m))
	}
	o, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("key %q is %T, want object", key, v)
	}
	return o
}

func assertKeys(t *testing.T, what string, m map[string]any, want ...string) {
	t.Helper()
	sort.Strings(want)
	got := keys(m)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("%s keys = %v, want exactly %v", what, got, want)
	}
}

func sampleRegister() Register {
	return Register{
		Hardware: Hardware{
			MachineModel: "PC", ChipName: "Ryzen", ChipFamily: "x86", ChipTier: "mid",
			MemoryGB: 32, MemoryAvailableGB: 20.5,
			CPUCores: CPUCores{Total: 16, Performance: 8, Efficiency: 8},
			GPUCores: 24, MemoryBandwidthGBs: 100.5,
		},
		Models: []Model{{
			ID: "m1", SizeBytes: 12345, ModelType: "text", Quantization: "4bit",
		}},
		Backend: "mlx-swift", Version: "0.1.0", PublicKey: "AAAA",
		EncryptedResponseChunks: true,
		PrivacyCapabilities: PrivacyCapabilities{
			TextBackendInprocess: true, TextProxyDisabled: true, SIPEnabled: true,
			AntiDebugEnabled: true, CoreDumpsDisabled: true, EnvScrubbed: true,
		},
	}
}

func TestMarshalRegister(t *testing.T) {
	m := decode(t, sampleRegister())
	if m["type"] != "register" {
		t.Fatalf("type = %v, want register", m["type"])
	}
	assertKeys(t, "register", m, "type", "hardware", "models", "backend", "version",
		"public_key", "encrypted_response_chunks", "privacy_capabilities")
	if m["backend"] != "mlx-swift" || m["public_key"] != "AAAA" || m["version"] != "0.1.0" {
		t.Errorf("scalar values wrong: %v", m)
	}
	if m["encrypted_response_chunks"] != true {
		t.Errorf("encrypted_response_chunks = %v, want true", m["encrypted_response_chunks"])
	}

	hw := sub(t, m, "hardware")
	assertKeys(t, "hardware", hw, "machine_model", "chip_name", "chip_family", "chip_tier",
		"memory_gb", "memory_available_gb", "cpu_cores", "gpu_cores", "memory_bandwidth_gbs")
	if hw["memory_gb"] != float64(32) {
		t.Errorf("memory_gb = %v, want 32", hw["memory_gb"])
	}
	if hw["memory_available_gb"] != 20.5 {
		t.Errorf("memory_available_gb = %v, want 20.5", hw["memory_available_gb"])
	}
	cores := sub(t, hw, "cpu_cores")
	assertKeys(t, "cpu_cores", cores, "total", "performance", "efficiency")
	if cores["total"] != float64(16) || cores["performance"] != float64(8) || cores["efficiency"] != float64(8) {
		t.Errorf("cpu_cores values wrong: %v", cores)
	}

	models, ok := m["models"].([]any)
	if !ok || len(models) != 1 {
		t.Fatalf("models = %v, want 1-element array", m["models"])
	}
	mo := models[0].(map[string]any)
	assertKeys(t, "model (optional fields unset)", mo, "id", "size_bytes", "model_type", "quantization")

	pc := sub(t, m, "privacy_capabilities")
	assertKeys(t, "privacy_capabilities", pc, "text_backend_inprocess", "text_proxy_disabled",
		"sip_enabled", "anti_debug_enabled", "core_dumps_disabled", "env_scrubbed")
	for k, v := range pc {
		if v != true {
			t.Errorf("privacy_capabilities.%s = %v, want true", k, v)
		}
	}
}

func TestMarshalRegisterModelOptionalFields(t *testing.T) {
	r := sampleRegister()
	r.Models = []Model{{
		ID: "m1", SizeBytes: 1, ModelType: "text", Quantization: "4bit",
		WeightHash: "abc123", EstimatedMemoryGB: 2.5,
	}}
	mo := decode(t, r)["models"].([]any)[0].(map[string]any)
	assertKeys(t, "model (optional fields set)", mo, "id", "size_bytes", "model_type",
		"quantization", "weight_hash", "estimated_memory_gb")
	if mo["weight_hash"] != "abc123" || mo["estimated_memory_gb"] != 2.5 {
		t.Errorf("optional values wrong: %v", mo)
	}

	// Each optional field is independent.
	r.Models = []Model{{ID: "a", WeightHash: "h"}, {ID: "b", EstimatedMemoryGB: 1}}
	ms := decode(t, r)["models"].([]any)
	a, b := ms[0].(map[string]any), ms[1].(map[string]any)
	if _, ok := a["estimated_memory_gb"]; ok {
		t.Errorf("estimated_memory_gb present when zero: %v", a)
	}
	if _, ok := a["weight_hash"]; !ok {
		t.Errorf("weight_hash missing when set: %v", a)
	}
	if _, ok := b["weight_hash"]; ok {
		t.Errorf("weight_hash present when empty: %v", b)
	}
	if _, ok := b["estimated_memory_gb"]; !ok {
		t.Errorf("estimated_memory_gb missing when set: %v", b)
	}
}

func TestMarshalHeartbeat(t *testing.T) {
	model := "m1"
	hb := Heartbeat{
		Status:      "serving",
		ActiveModel: &model,
		Stats:       Stats{RequestsServed: 7, TokensGenerated: 99},
		SystemMetrics: SystemMetrics{
			MemoryPressure: 0.25, CPUUsage: 0.5, ThermalState: "nominal",
		},
		BackendCapacity: &BackendCapacity{
			Slots: []Slot{{
				Model: "m1", State: "running", NumRunning: 1, NumWaiting: 2,
				ActiveTokens: 10, MaxTokensPotential: 100,
			}},
			GPUMemoryActiveGB: 1.5, GPUMemoryPeakGB: 2.5, GPUMemoryCacheGB: 0.5,
			TotalMemoryGB: 32, CapacitySeq: 3,
		},
	}
	m := decode(t, hb)
	if m["type"] != "heartbeat" {
		t.Fatalf("type = %v, want heartbeat", m["type"])
	}
	assertKeys(t, "heartbeat", m, "type", "status", "active_model", "stats",
		"system_metrics", "backend_capacity")
	if m["status"] != "serving" {
		t.Errorf("status = %v", m["status"])
	}
	if m["active_model"] != "m1" {
		t.Errorf("active_model = %v, want m1", m["active_model"])
	}
	st := sub(t, m, "stats")
	assertKeys(t, "stats", st, "requests_served", "tokens_generated")
	if st["requests_served"] != float64(7) || st["tokens_generated"] != float64(99) {
		t.Errorf("stats values wrong: %v", st)
	}
	sm := sub(t, m, "system_metrics")
	assertKeys(t, "system_metrics", sm, "memory_pressure", "cpu_usage", "thermal_state")
	if sm["thermal_state"] != "nominal" || sm["memory_pressure"] != 0.25 || sm["cpu_usage"] != 0.5 {
		t.Errorf("system_metrics values wrong: %v", sm)
	}
	bc := sub(t, m, "backend_capacity")
	assertKeys(t, "backend_capacity", bc, "slots", "gpu_memory_active_gb", "gpu_memory_peak_gb",
		"gpu_memory_cache_gb", "total_memory_gb", "capacity_seq")
	if bc["capacity_seq"] != float64(3) || bc["total_memory_gb"] != float64(32) {
		t.Errorf("backend_capacity values wrong: %v", bc)
	}
	slots, ok := bc["slots"].([]any)
	if !ok || len(slots) != 1 {
		t.Fatalf("slots = %v, want 1-element array", bc["slots"])
	}
	slot := slots[0].(map[string]any)
	assertKeys(t, "slot", slot, "model", "state", "num_running", "num_waiting",
		"active_tokens", "max_tokens_potential")
	if slot["model"] != "m1" || slot["state"] != "running" || slot["num_running"] != float64(1) ||
		slot["num_waiting"] != float64(2) || slot["active_tokens"] != float64(10) ||
		slot["max_tokens_potential"] != float64(100) {
		t.Errorf("slot values wrong: %v", slot)
	}
}

func TestMarshalHeartbeatActiveModelNull(t *testing.T) {
	m := decode(t, Heartbeat{Status: "idle", BackendCapacity: &BackendCapacity{}})
	v, ok := m["active_model"]
	if !ok {
		t.Fatalf("active_model key missing; must be present as null: %v", keys(m))
	}
	if v != nil {
		t.Errorf("active_model = %v, want null", v)
	}
}

func TestMarshalAttestationResponseBoolsAlwaysPresent(t *testing.T) {
	tests := []struct {
		name string
		in   AttestationResponse
		want [3]bool
	}{
		{"all false", AttestationResponse{Nonce: "n", Signature: "s", PublicKey: "k"}, [3]bool{false, false, false}},
		{"all true", AttestationResponse{Nonce: "n", Signature: "s", PublicKey: "k", SIPEnabled: true, SecureBootEnabled: true, RDMADisabled: true}, [3]bool{true, true, true}},
		{"mixed", AttestationResponse{Nonce: "n", Signature: "s", PublicKey: "k", SecureBootEnabled: true}, [3]bool{false, true, false}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := decode(t, tc.in)
			if m["type"] != "attestation_response" {
				t.Fatalf("type = %v", m["type"])
			}
			assertKeys(t, "attestation_response", m, "type", "nonce", "signature", "public_key",
				"sip_enabled", "secure_boot_enabled", "rdma_disabled")
			got := [3]bool{}
			for i, k := range []string{"sip_enabled", "secure_boot_enabled", "rdma_disabled"} {
				b, ok := m[k].(bool)
				if !ok {
					t.Fatalf("%s = %v (%T), want bool", k, m[k], m[k])
				}
				got[i] = b
			}
			if got != tc.want {
				t.Errorf("booleans = %v, want %v", got, tc.want)
			}
			if m["nonce"] != "n" || m["signature"] != "s" || m["public_key"] != "k" {
				t.Errorf("string values wrong: %v", m)
			}
		})
	}
}

func TestMarshalInferenceFrames(t *testing.T) {
	t.Run("accepted", func(t *testing.T) {
		m := decode(t, InferenceAccepted{RequestID: "r1"})
		assertKeys(t, "inference_accepted", m, "type", "request_id")
		if m["type"] != "inference_accepted" || m["request_id"] != "r1" {
			t.Errorf("got %v", m)
		}
	})
	t.Run("chunk", func(t *testing.T) {
		m := decode(t, InferenceResponseChunk{
			RequestID:     "r1",
			EncryptedData: Sealed{EphemeralPublicKey: "EPK", Ciphertext: "CT"},
		})
		assertKeys(t, "inference_response_chunk", m, "type", "request_id", "encrypted_data")
		if _, ok := m["data"]; ok {
			t.Errorf("chunk must not carry a plaintext data key")
		}
		if m["type"] != "inference_response_chunk" || m["request_id"] != "r1" {
			t.Errorf("got %v", m)
		}
		ed := sub(t, m, "encrypted_data")
		assertKeys(t, "encrypted_data", ed, "ephemeral_public_key", "ciphertext")
		if ed["ephemeral_public_key"] != "EPK" || ed["ciphertext"] != "CT" {
			t.Errorf("encrypted_data values wrong: %v", ed)
		}
	})
	t.Run("complete", func(t *testing.T) {
		m := decode(t, InferenceComplete{RequestID: "r1", Usage: Usage{PromptTokens: 5, CompletionTokens: 9}})
		assertKeys(t, "inference_complete", m, "type", "request_id", "usage")
		if m["type"] != "inference_complete" || m["request_id"] != "r1" {
			t.Errorf("got %v", m)
		}
		u := sub(t, m, "usage")
		assertKeys(t, "usage", u, "prompt_tokens", "completion_tokens")
		if u["prompt_tokens"] != float64(5) || u["completion_tokens"] != float64(9) {
			t.Errorf("usage values wrong: %v", u)
		}
	})
	t.Run("error", func(t *testing.T) {
		m := decode(t, InferenceError{RequestID: "r1", Error: "boom", StatusCode: 499, FailureCode: "cancelled"})
		assertKeys(t, "inference_error", m, "type", "request_id", "error", "status_code", "failure_code")
		if m["type"] != "inference_error" || m["request_id"] != "r1" || m["error"] != "boom" ||
			m["status_code"] != float64(499) || m["failure_code"] != "cancelled" {
			t.Errorf("got %v", m)
		}
	})
}

func TestMarshalAcceptsValueAndPointer(t *testing.T) {
	model := "m"
	tests := []struct {
		name string
		val  any
		ptr  any
		typ  string
	}{
		{"register", sampleRegister(), func() any { v := sampleRegister(); return &v }(), "register"},
		{"heartbeat", Heartbeat{Status: "idle", ActiveModel: &model}, &Heartbeat{Status: "idle", ActiveModel: &model}, "heartbeat"},
		{"attestation_response", AttestationResponse{Nonce: "n"}, &AttestationResponse{Nonce: "n"}, "attestation_response"},
		{"inference_accepted", InferenceAccepted{RequestID: "r"}, &InferenceAccepted{RequestID: "r"}, "inference_accepted"},
		{"inference_response_chunk", InferenceResponseChunk{RequestID: "r"}, &InferenceResponseChunk{RequestID: "r"}, "inference_response_chunk"},
		{"inference_complete", InferenceComplete{RequestID: "r"}, &InferenceComplete{RequestID: "r"}, "inference_complete"},
		{"inference_error", InferenceError{RequestID: "r"}, &InferenceError{RequestID: "r"}, "inference_error"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			v, p := decode(t, tc.val), decode(t, tc.ptr)
			if v["type"] != tc.typ || p["type"] != tc.typ {
				t.Errorf("types = %v / %v, want %q", v["type"], p["type"], tc.typ)
			}
			vb, _ := json.Marshal(v)
			pb, _ := json.Marshal(p)
			if string(vb) != string(pb) {
				t.Errorf("value and pointer encodings differ:\n%s\n%s", vb, pb)
			}
		})
	}
}

func TestMarshalRejectsUnsupported(t *testing.T) {
	tests := []struct {
		name string
		v    any
	}{
		{"string", "hello"},
		{"nil", nil},
		{"int", 3},
		{"map", map[string]any{"type": "register"}},
		{"inbound cancel", Cancel{RequestID: "r"}},
		{"inbound cancel pointer", &Cancel{RequestID: "r"}},
		{"inbound challenge", AttestationChallenge{Nonce: "n"}},
		{"inbound request", InferenceRequest{RequestID: "r"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if b, err := Marshal(tc.v); err == nil {
				t.Errorf("Marshal(%T) = %s, want error", tc.v, b)
			}
		})
	}
}

func TestPeekType(t *testing.T) {
	good := []struct{ in, want string }{
		{`{"type":"cancel","request_id":"r"}`, "cancel"},
		{`{"request_id":"r","extra":{"type":"nested"},"type":"inference_request"}`, "inference_request"},
		{`{"type":"something_unknown"}`, "something_unknown"},
	}
	for _, tc := range good {
		got, err := PeekType([]byte(tc.in))
		if err != nil || got != tc.want {
			t.Errorf("PeekType(%s) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
	bad := []string{``, `not json`, `{"request_id":"r"}`, `{}`, `{"type":`, `[1,2]`}
	for _, in := range bad {
		if got, err := PeekType([]byte(in)); err == nil {
			t.Errorf("PeekType(%q) = %q, nil; want error", in, got)
		}
	}
}

func TestUnmarshalInbound(t *testing.T) {
	t.Run("attestation_challenge", func(t *testing.T) {
		var c AttestationChallenge
		in := `{"type":"attestation_challenge","nonce":"bm9uY2U=","timestamp":"2026-01-02T03:04:05Z","future_key":{"a":1}}`
		if err := Unmarshal([]byte(in), &c); err != nil {
			t.Fatal(err)
		}
		if c.Nonce != "bm9uY2U=" || c.Timestamp != "2026-01-02T03:04:05Z" {
			t.Errorf("got %+v", c)
		}
	})
	t.Run("inference_request", func(t *testing.T) {
		var r InferenceRequest
		in := `{"type":"inference_request","request_id":"req-1","encrypted_body":{"ephemeral_public_key":"EPK","ciphertext":"CT","x":1},"temperature":0.3,"model":"m"}`
		if err := Unmarshal([]byte(in), &r); err != nil {
			t.Fatal(err)
		}
		if r.RequestID != "req-1" || r.EncryptedBody.EphemeralPublicKey != "EPK" || r.EncryptedBody.Ciphertext != "CT" {
			t.Errorf("got %+v", r)
		}
	})
	t.Run("cancel", func(t *testing.T) {
		var c Cancel
		if err := Unmarshal([]byte(`{"type":"cancel","request_id":"req-9","why":"user"}`), &c); err != nil {
			t.Fatal(err)
		}
		if c.RequestID != "req-9" {
			t.Errorf("got %+v", c)
		}
	})
	t.Run("malformed", func(t *testing.T) {
		var c Cancel
		if err := Unmarshal([]byte(`not json`), &c); err == nil {
			t.Error("want error for non-JSON frame")
		}
	})
}

func TestTypeConstants(t *testing.T) {
	want := map[string]string{
		TypeRegister:               "register",
		TypeHeartbeat:              "heartbeat",
		TypeAttestationResponse:    "attestation_response",
		TypeInferenceAccepted:      "inference_accepted",
		TypeInferenceResponseChunk: "inference_response_chunk",
		TypeInferenceComplete:      "inference_complete",
		TypeInferenceError:         "inference_error",
		TypeAttestationChallenge:   "attestation_challenge",
		TypeInferenceRequest:       "inference_request",
		TypeCancel:                 "cancel",
	}
	for got, w := range want {
		if got != w {
			t.Errorf("constant = %q, want %q", got, w)
		}
	}
}
