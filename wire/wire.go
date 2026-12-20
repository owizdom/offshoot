// Package wire defines the provider WebSocket frames and their JSON encoding.
package wire

import (
	"encoding/json"
	"errors"
	"fmt"
)

const (
	TypeRegister               = "register"
	TypeHeartbeat              = "heartbeat"
	TypeAttestationResponse    = "attestation_response"
	TypeInferenceAccepted      = "inference_accepted"
	TypeInferenceResponseChunk = "inference_response_chunk"
	TypeInferenceComplete      = "inference_complete"
	TypeInferenceError         = "inference_error"
	TypeAttestationChallenge   = "attestation_challenge"
	TypeInferenceRequest       = "inference_request"
	TypeCancel                 = "cancel"
)

type CPUCores struct {
	Total       int `json:"total"`
	Performance int `json:"performance"`
	Efficiency  int `json:"efficiency"`
}

type Hardware struct {
	MachineModel       string   `json:"machine_model"`
	ChipName           string   `json:"chip_name"`
	ChipFamily         string   `json:"chip_family"`
	ChipTier           string   `json:"chip_tier"`
	MemoryGB           int      `json:"memory_gb"`
	MemoryAvailableGB  float64  `json:"memory_available_gb"`
	CPUCores           CPUCores `json:"cpu_cores"`
	GPUCores           int      `json:"gpu_cores"`
	MemoryBandwidthGBs float64  `json:"memory_bandwidth_gbs"`
}

type Model struct {
	ID                string  `json:"id"`
	SizeBytes         int64   `json:"size_bytes"`
	ModelType         string  `json:"model_type"`
	Quantization      string  `json:"quantization"`
	WeightHash        string  `json:"weight_hash,omitempty"`
	EstimatedMemoryGB float64 `json:"estimated_memory_gb,omitempty"`
}

type PrivacyCapabilities struct {
	TextBackendInprocess bool `json:"text_backend_inprocess"`
	TextProxyDisabled    bool `json:"text_proxy_disabled"`
	SIPEnabled           bool `json:"sip_enabled"`
	AntiDebugEnabled     bool `json:"anti_debug_enabled"`
	CoreDumpsDisabled    bool `json:"core_dumps_disabled"`
	EnvScrubbed          bool `json:"env_scrubbed"`
}

type Register struct {
	Hardware                Hardware            `json:"hardware"`
	Models                  []Model             `json:"models"`
	Backend                 string              `json:"backend"`
	Version                 string              `json:"version,omitempty"`
	PublicKey               string              `json:"public_key"`
	EncryptedResponseChunks bool                `json:"encrypted_response_chunks"`
	PrivacyCapabilities     PrivacyCapabilities `json:"privacy_capabilities"`
}

type Stats struct {
	RequestsServed  int64 `json:"requests_served"`
	TokensGenerated int64 `json:"tokens_generated"`
}

type SystemMetrics struct {
	MemoryPressure float64 `json:"memory_pressure"`
	CPUUsage       float64 `json:"cpu_usage"`
	ThermalState   string  `json:"thermal_state"`
}

type Slot struct {
	Model              string `json:"model"`
	State              string `json:"state"`
	NumRunning         int    `json:"num_running"`
	NumWaiting         int    `json:"num_waiting"`
	ActiveTokens       int64  `json:"active_tokens"`
	MaxTokensPotential int64  `json:"max_tokens_potential"`
}

type BackendCapacity struct {
	Slots             []Slot  `json:"slots"`
	GPUMemoryActiveGB float64 `json:"gpu_memory_active_gb"`
	GPUMemoryPeakGB   float64 `json:"gpu_memory_peak_gb"`
	GPUMemoryCacheGB  float64 `json:"gpu_memory_cache_gb"`
	TotalMemoryGB     float64 `json:"total_memory_gb"`
	CapacitySeq       uint64  `json:"capacity_seq"`
}

type Heartbeat struct {
	Status          string           `json:"status"`
	ActiveModel     *string          `json:"active_model"`
	Stats           Stats            `json:"stats"`
	SystemMetrics   SystemMetrics    `json:"system_metrics"`
	BackendCapacity *BackendCapacity `json:"backend_capacity,omitempty"`
}

type AttestationResponse struct {
	Nonce             string `json:"nonce"`
	Signature         string `json:"signature"`
	PublicKey         string `json:"public_key"`
	SIPEnabled        bool   `json:"sip_enabled"`
	SecureBootEnabled bool   `json:"secure_boot_enabled"`
	RDMADisabled      bool   `json:"rdma_disabled"`
}

type Sealed struct {
	EphemeralPublicKey string `json:"ephemeral_public_key"`
	Ciphertext         string `json:"ciphertext"`
}

type InferenceAccepted struct {
	RequestID string `json:"request_id"`
}

type InferenceResponseChunk struct {
	RequestID     string `json:"request_id"`
	EncryptedData Sealed `json:"encrypted_data"`
}

type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

type InferenceComplete struct {
	RequestID string `json:"request_id"`
	Usage     Usage  `json:"usage"`
}

type InferenceError struct {
	RequestID   string `json:"request_id"`
	Error       string `json:"error"`
	StatusCode  int    `json:"status_code"`
	FailureCode string `json:"failure_code"`
}

type AttestationChallenge struct {
	Nonce     string `json:"nonce"`
	Timestamp string `json:"timestamp"`
}

type InferenceRequest struct {
	RequestID     string `json:"request_id"`
	EncryptedBody Sealed `json:"encrypted_body"`
}

type Cancel struct {
	RequestID string `json:"request_id"`
}

// Marshal encodes one outbound message with its top-level "type".
func Marshal(msg any) ([]byte, error) {
	switch m := msg.(type) {
	case Register:
		return encode(TypeRegister, &m)
	case *Register:
		return encode(TypeRegister, m)
	case Heartbeat:
		return encode(TypeHeartbeat, &m)
	case *Heartbeat:
		return encode(TypeHeartbeat, m)
	case AttestationResponse:
		return encode(TypeAttestationResponse, &m)
	case *AttestationResponse:
		return encode(TypeAttestationResponse, m)
	case InferenceAccepted:
		return encode(TypeInferenceAccepted, &m)
	case *InferenceAccepted:
		return encode(TypeInferenceAccepted, m)
	case InferenceResponseChunk:
		return encode(TypeInferenceResponseChunk, &m)
	case *InferenceResponseChunk:
		return encode(TypeInferenceResponseChunk, m)
	case InferenceComplete:
		return encode(TypeInferenceComplete, &m)
	case *InferenceComplete:
		return encode(TypeInferenceComplete, m)
	case InferenceError:
		return encode(TypeInferenceError, &m)
	case *InferenceError:
		return encode(TypeInferenceError, m)
	}
	return nil, fmt.Errorf("wire: cannot marshal %T", msg)
}

// encode marshals body, then splices the type key in front of its fields.
func encode(typ string, body any) ([]byte, error) {
	if isNilPtr(body) {
		return nil, errors.New("wire: nil message")
	}
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	tag, err := json.Marshal(typ)
	if err != nil {
		return nil, err
	}
	if len(b) < 2 || b[0] != '{' {
		return nil, errors.New("wire: message did not encode as an object")
	}
	out := make([]byte, 0, len(b)+len(tag)+9)
	out = append(out, `{"type":`...)
	out = append(out, tag...)
	if len(b) > 2 {
		out = append(out, ',')
	}
	out = append(out, b[1:]...)
	return out, nil
}

func isNilPtr(v any) bool {
	switch p := v.(type) {
	case *Register:
		return p == nil
	case *Heartbeat:
		return p == nil
	case *AttestationResponse:
		return p == nil
	case *InferenceAccepted:
		return p == nil
	case *InferenceResponseChunk:
		return p == nil
	case *InferenceComplete:
		return p == nil
	case *InferenceError:
		return p == nil
	}
	return false
}

// PeekType returns the top-level "type" of a frame.
func PeekType(frame []byte) (string, error) {
	var h struct {
		Type *string `json:"type"`
	}
	if err := json.Unmarshal(frame, &h); err != nil {
		return "", err
	}
	if h.Type == nil || *h.Type == "" {
		return "", errors.New("wire: frame has no type")
	}
	return *h.Type, nil
}

// Unmarshal decodes an inbound frame into *AttestationChallenge,
// *InferenceRequest or *Cancel. Unknown keys are ignored.
func Unmarshal(frame []byte, into any) error {
	switch into.(type) {
	case *AttestationChallenge, *InferenceRequest, *Cancel:
		return json.Unmarshal(frame, into)
	}
	return fmt.Errorf("wire: cannot unmarshal into %T", into)
}
