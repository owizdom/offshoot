# CONTRACT

Authoritative for every track of spec 0001. Wire facts were read from the upstream tree at `dccc9ee0` (session) and `4510163c` (local router). They describe behaviour; no upstream code is copied into this repository.

## 1. Rules for every agent

- Write only inside your track's owned directories. Never edit `go.mod`, `go.sum`, `docs/` or another track's files; report instead.
- Never copy code, comments or test fixtures from `.ref/`. You do not need to open `.ref/`; this file carries the facts.
- No cgo. No OS-specific imports outside files guarded by build tags. The code must compile for `windows/amd64`.
- Dependencies available: the standard library, `github.com/coder/websocket`, `golang.org/x/crypto/nacl/box`. Nothing else.
- Tests use the standard `testing` package only, bind listeners to `127.0.0.1:0`, never sleep longer than 50 ms per wait step, and never call the network beyond loopback.
- Run no git commands.

## 2. Wire facts

### 2.1 Transport

- Provider endpoint: WebSocket `GET /ws/provider`, no headers, query or subprotocol.
- Every frame is a TEXT frame holding one flat JSON object with a top-level string `type`.
- Unknown inbound types and unknown keys are ignored, never fatal.
- Coordinator read limit is 10 MiB per frame. The node accepts inbound frames up to 32 MiB.
- The coordinator pings every 30 s; the WebSocket library must answer pings.

### 2.2 Provider to coordinator

`register` (first frame, exactly once per connection):

```
type, hardware{machine_model, chip_name, chip_family, chip_tier, memory_gb(int),
  memory_available_gb, cpu_cores{total, performance, efficiency}, gpu_cores,
  memory_bandwidth_gbs},
models[{id, size_bytes, model_type, quantization, weight_hash?, estimated_memory_gb?}],
backend, version?, public_key, encrypted_response_chunks(bool),
privacy_capabilities{text_backend_inprocess, text_proxy_disabled, sip_enabled,
  anti_debug_enabled, core_dumps_disabled, env_scrubbed}
```

- `public_key` is the node's X25519 public key, base64 standard with padding, 32 raw bytes.
- `version` is at most 128 bytes.
- No `attestation`, `auth_token` or `app_attest_protocol` is sent.
- There is no acknowledgement frame. A rejected register is a close frame (1008 or 1013).

`heartbeat` (default every 5 s, first one after one interval):

```
type, status("idle"|"serving"|"draining"), active_model(string|null),
stats{requests_served, tokens_generated},
system_metrics{memory_pressure, cpu_usage, thermal_state},
backend_capacity{slots[{model, state("idle"|"running"), num_running, num_waiting,
  active_tokens, max_tokens_potential}], gpu_memory_active_gb, gpu_memory_peak_gb,
  gpu_memory_cache_gb, total_memory_gb, capacity_seq}
```

- One slot per advertised model. `state` is `running` while that model has a job, else `idle`.
- `capacity_seq` starts at 1 and increases by 1 with every heartbeat.
- `thermal_state` is `"nominal"`.

`attestation_response` (within 30 s of each challenge):

```
type, nonce(echoed), signature(non-empty), public_key(the registered key),
sip_enabled, secure_boot_enabled, rdma_disabled
```

`inference_accepted`: `type, request_id`. Sent once, before the first chunk.

`inference_response_chunk`: `type, request_id, encrypted_data{ephemeral_public_key, ciphertext}`. No plaintext `data` key.

`inference_complete`: `type, request_id, usage{prompt_tokens, completion_tokens}`. Exactly one terminal frame per request.

`inference_error`: `type, request_id, error, status_code, failure_code`. `failure_code` is one of `invalid_request`, `model_unavailable`, `capacity`, `cancelled`, `encryption_failure`, `generation_failure`, `internal_failure`.

### 2.3 Coordinator to provider

- `attestation_challenge`: `type, nonce(base64), timestamp(RFC 3339)`. Sent right after register, then every 5 minutes. Six unanswered challenges close the socket.
- `inference_request`: `type, request_id, encrypted_body{ephemeral_public_key, ciphertext}`, plus optional keys the node ignores.
- `cancel`: `type, request_id`. No acknowledgement type exists. A cancelled job ends with `inference_error` and `failure_code: "cancelled"`, status 499.
- `desired_models`, `load_model`, `prefetch_model`, `trust_status`, `runtime_status`, `capacity_probe`: ignored.

### 2.4 Job flow

1. Open `encrypted_body` (2.5). The plaintext is the consumer's OpenAI chat-completions JSON.
2. Send `inference_accepted`.
3. Run the engine. Each engine SSE event is one chunk whose plaintext is the text `data: <json>\n\n`.
4. Send `inference_complete` with usage, or `inference_error`.

The provider always streams from the engine, even when the consumer asked for `stream: false`; the coordinator reassembles. The provider never sends `data: [DONE]`; the coordinator writes it.

A body that fails to open is `inference_error` with `failure_code: "encryption_failure"`, status 400.

### 2.5 Sealing

NaCl `crypto_box` (X25519, XSalsa20-Poly1305). Keys are 32 raw bytes, base64 standard with padding. No associated data.

- Request: the coordinator makes a fresh key pair per request. `ephemeral_public_key` is its public key. `ciphertext` is base64 of a 24-byte random nonce followed by the box output (which includes the 16-byte tag). The node opens it with its own secret key and that public key.
- Response chunk: the node seals with its own static secret key and the request's `ephemeral_public_key`, with a fresh random 24-byte nonce per chunk. `encrypted_data.ephemeral_public_key` is the node's registered public key. `ciphertext` has the same layout.

### 2.6 Devnet claims

The public coordinator routes text only to a provider that reports all of: `backend: "mlx-swift"`, a valid `public_key`, `encrypted_response_chunks: true`, all six `privacy_capabilities` true, and challenge answers with `sip_enabled: true` and `secure_boot_enabled: true`. offshoot cannot back these on Windows. They come only from the devnet attester, which refuses any coordinator URL whose host is not loopback.

## 3. Go seams

Module `github.com/owizdom/offshoot`. Signatures below are binding; unexported detail is the implementer's.

```go
package wire

const (
    TypeRegister = "register"; TypeHeartbeat = "heartbeat"
    TypeAttestationResponse = "attestation_response"
    TypeInferenceAccepted = "inference_accepted"
    TypeInferenceResponseChunk = "inference_response_chunk"
    TypeInferenceComplete = "inference_complete"; TypeInferenceError = "inference_error"
    TypeAttestationChallenge = "attestation_challenge"
    TypeInferenceRequest = "inference_request"; TypeCancel = "cancel"
)

type CPUCores struct{ Total, Performance, Efficiency int }
type Hardware struct {
    MachineModel, ChipName, ChipFamily, ChipTier string
    MemoryGB int; MemoryAvailableGB float64
    CPUCores CPUCores; GPUCores int; MemoryBandwidthGBs float64
}
type Model struct {
    ID string; SizeBytes int64; ModelType, Quantization string
    WeightHash string        // omitted when empty
    EstimatedMemoryGB float64 // omitted when zero
}
type PrivacyCapabilities struct {
    TextBackendInprocess, TextProxyDisabled, SIPEnabled bool
    AntiDebugEnabled, CoreDumpsDisabled, EnvScrubbed bool
}
type Register struct {
    Hardware Hardware; Models []Model; Backend, Version, PublicKey string
    EncryptedResponseChunks bool; PrivacyCapabilities PrivacyCapabilities
}
type Stats struct{ RequestsServed, TokensGenerated int64 }
type SystemMetrics struct{ MemoryPressure, CPUUsage float64; ThermalState string }
type Slot struct {
    Model, State string; NumRunning, NumWaiting int
    ActiveTokens, MaxTokensPotential int64
}
type BackendCapacity struct {
    Slots []Slot
    GPUMemoryActiveGB, GPUMemoryPeakGB, GPUMemoryCacheGB, TotalMemoryGB float64
    CapacitySeq uint64
}
type Heartbeat struct {
    Status string; ActiveModel *string // encodes null when nil
    Stats Stats; SystemMetrics SystemMetrics; BackendCapacity *BackendCapacity
}
type AttestationResponse struct {
    Nonce, Signature, PublicKey string
    SIPEnabled, SecureBootEnabled, RDMADisabled bool // always encoded
}
type Sealed struct{ EphemeralPublicKey, Ciphertext string }
type InferenceAccepted struct{ RequestID string }
type InferenceResponseChunk struct{ RequestID string; EncryptedData Sealed }
type Usage struct{ PromptTokens, CompletionTokens int }
type InferenceComplete struct{ RequestID string; Usage Usage }
type InferenceError struct {
    RequestID, Error string; StatusCode int; FailureCode string
}
type AttestationChallenge struct{ Nonce, Timestamp string }
type InferenceRequest struct{ RequestID string; EncryptedBody Sealed }
type Cancel struct{ RequestID string }

// Marshal encodes one outbound message (a value or pointer of the provider-to-
// coordinator types above) as a JSON object with the right "type" and the
// snake_case keys of section 2. Any other value is an error.
func Marshal(msg any) ([]byte, error)
// PeekType returns the top-level "type" of a frame.
func PeekType(frame []byte) (string, error)
// Unmarshal decodes an inbound frame into *AttestationChallenge,
// *InferenceRequest or *Cancel, ignoring unknown keys.
func Unmarshal(frame []byte, into any) error
```

```go
package seal

type KeyPair struct{ Public, Secret [32]byte }
func Generate() (KeyPair, error)
func (k KeyPair) PublicBase64() string
// Open opens a coordinator request body sealed to k.
func Open(k KeyPair, body wire.Sealed) ([]byte, error)
// SealChunk seals plaintext from k to the request's ephemeral public key.
// The result carries k's own public key.
func SealChunk(k KeyPair, requestEphemeralPublicKey string, plaintext []byte) (wire.Sealed, error)
```

```go
package engine

type Usage struct{ PromptTokens, CompletionTokens int }
type ModelInfo struct{ ID string }
// Error is returned by Chat for upstream failures.
type Error struct{ Status int; FailureCode, Message string }
func (e *Error) Error() string

type Engine interface {
    Models(ctx context.Context) ([]ModelInfo, error)
    // Chat runs one chat completion. body is OpenAI chat-completions JSON.
    // emit is called once per upstream SSE data event, in order, with the
    // event's JSON payload (no "data: " prefix, no trailing newlines). The
    // "[DONE]" sentinel is never emitted. If emit returns an error, Chat
    // stops and returns it. Cancelling ctx stops the upstream call.
    Chat(ctx context.Context, body []byte, emit func(event []byte) error) (Usage, error)
}
// NewOpenAI talks to an OpenAI-compatible server at baseURL (for example
// http://127.0.0.1:8081). It POSTs baseURL + "/v1/chat/completions".
func NewOpenAI(baseURL string, client *http.Client) Engine
```

- `NewOpenAI.Chat` rewrites the body to set `stream: true` and `stream_options.include_usage: true`, keeping every other key.
- Usage is read from the last event that has a non-null `usage` object.
- Failure codes: upstream 404 is `model_unavailable`; 429 and 503 are `capacity`; 400 and 422 are `invalid_request`; any other non-2xx, a transport error or a stream that ends without usage is `generation_failure`. A cancelled context is `cancelled` with status 499.
- `Models` reads `GET baseURL + "/v1/models"` (`data[].id`).

```go
package attest

type Claims struct {
    Backend string
    Privacy wire.PrivacyCapabilities
    SIPEnabled, SecureBootEnabled, RDMADisabled bool
}
type Attester interface {
    Name() string
    // AllowsCoordinator returns nil only if this attester may be presented
    // to the coordinator at rawURL.
    AllowsCoordinator(rawURL string) error
    Claims() Claims
    // Sign returns the challenge signature for nonce (base64 text).
    Sign(nonce string) (string, error)
}
// Devnet returns the self-asserting attester of section 2.6. Name is
// "devnet". AllowsCoordinator accepts only ws:// or http:// URLs whose host
// is "localhost" or a loopback IP literal.
func Devnet() Attester
```

```go
package link

type Config struct {
    URL            string        // ws://host:port/ws/provider
    Keys           seal.KeyPair
    Attester       attest.Attester
    Engine         engine.Engine
    Hardware       wire.Hardware
    Models         []wire.Model
    Version        string
    HeartbeatEvery time.Duration // default 5 s
    ReconnectMin   time.Duration // default 1 s, doubles to ReconnectMax
    ReconnectMax   time.Duration // default 30 s
    Logf           func(format string, args ...any) // may be nil
}
// Run holds a provider session until ctx is cancelled, reconnecting after a
// dropped socket. It returns ctx.Err() on cancellation, and returns an error
// without dialling if cfg.Attester refuses cfg.URL.
func Run(ctx context.Context, cfg Config) error
```

- Jobs run concurrently, one goroutine per request. `cancel` cancels that job's context.
- All socket writes go through one writer so frames never interleave.

```go
package router

type Route string
const ( Local Route = "local"; Mine Route = "mine"; MineFirst Route = "mine-first" )
// Plan is what to do when the local engine cannot take a request.
type Plan struct {
    Forward bool   // pass the request on
    Header  string // X-Darkbloom-Route value: "self" or "prefer"
}
func Decide(route Route, hasKey, peerLoopback bool, method, path string, localStatus int) Plan
// Effective returns the route in force for a peer.
func Effective(route Route, peerLoopback bool) Route
// IsLoopback classifies a peer address ("ip:port" or "[ip]:port").
func IsLoopback(remoteAddr string) bool
```

```go
package localapi

type Config struct {
    Engine      engine.Engine
    Route       router.Route
    UpstreamURL string       // for example https://api.darkbloom.dev ; "" disables forwarding
    AccountKey  string       // "" means no key saved
    Client      *http.Client // for upstream calls; nil means a default client
}
func New(cfg Config) http.Handler
```

## 4. Local router rules

Routes: `local` (nothing leaves), `mine` (send `self`), `mine-first` (send `prefer`).

Decision (`router.Decide`):

- Forward only POST to `/v1/chat/completions`, `/v1/completions`, `/v1/responses`, or the same without `/v1`.
- Forward only when the local answer's status is 404, 429 or 503. Never on 400, 401, 413, 422, 499 or other 5xx.
- Never forward when the route is `local` or no account key is saved.
- A peer that is not loopback gets `mine-first` downgraded to `mine`. Loopback is IPv4 `127.0.0.0/8`, IPv6 `::1`, and `::ffff:127.x.y.z`.

Upstream request:

- URL is `UpstreamURL` plus the `/v1/...` form of the path. Method POST. Body is the original bytes, unchanged.
- Headers sent: `X-Darkbloom-Route`, `Authorization: Bearer <key>`, `Accept-Encoding: identity`, `User-Agent: offshoot-local-router/<version>`, the client's `Content-Type` (default `application/json`) and `Accept` (default `*/*`). No other client header is forwarded.
- A 2xx response is relayed as it arrives, including SSE.
- Redirects are not followed.

402 rule: a `prefer` request answered 402 is sent once more with `self`. If that answer is 409, 429 or 503, the original 402 is returned.

Local API responses:

- `GET /health` and `GET /v1/health`: 200.
- `GET /v1/models`: local models (`owned_by: "this-pc"`), then the upstream `self` list (`owned_by: "mine"`), then, only for `mine-first` on a loopback peer, the network list (`owned_by: "darkbloom"`). Each id appears once, first occurrence wins. A failed upstream list is treated as empty.
- `POST /v1/chat/completions`: served by the engine when the requested model is one of the engine's models; otherwise the local status is 404 and the decision applies. A non-streaming request is answered with one JSON `chat.completion` object assembled from the engine's events; a streaming request relays the events as SSE and ends with `data: [DONE]`.
- Error body shape: `{"error":{"message":..., "type":..., "code":...}}`; `type` is `server_error` for status 500 and above, else `invalid_request_error`.
- Route is `mine` or `mine-first`, an upstream is configured and no key is saved: the local status, code `account_key_needed`. With no upstream configured the answer is `model_not_found`.
- Upstream unreachable: 502, code `darkbloom_unreachable`.
- Upstream 401 or 403: 502, code `account_key_refused`.
- Other upstream errors: status and body relayed, with any occurrence of the account key replaced by `[account key]`.
- Local model missing and nothing forwarded: 404, code `model_not_found`.
- Request body over 32 MiB: 413.

## 5. Node and devnet seams (track E)

```go
package node

type Config struct {
    CoordinatorURL string       // ws://127.0.0.1:port/ws/provider ; "" disables the provider session
    EngineURL      string       // OpenAI-compatible engine, for example http://127.0.0.1:8081
    Listen         string       // local API address, for example 127.0.0.1:8001 ; "" disables it
    Route          router.Route // default router.Local
    UpstreamURL    string       // for the local router; "" disables forwarding
    AccountKey     string
    MemoryGB       int          // reported hardware memory; default 16
    Version        string
    Logf           func(format string, args ...any)
}
// Run starts the provider session and the local API that cfg enables and
// blocks until ctx is cancelled or one of them fails. The advertised models
// are the engine's models. The attester is attest.Devnet(). Keys are
// generated in memory at start.
func Run(ctx context.Context, cfg Config) error
```

`cmd/offshoot` maps flags (`-coordinator`, `-engine`, `-listen`, `-route`, `-upstream`, `-memory-gb`) and the environment variable `OFFSHOOT_ACCOUNT_KEY` to `node.Config` and calls `node.Run`. `offshoot -version` prints the version.

```go
//go:build devnet
package devnet

type Options struct {
    CoordinatorBin string // default: <repo>/.ref/bin/coordinator
    ModelID        string // catalog id to seed
    LogPath        string // coordinator log file; "" means a temp file
}
type Net struct {
    BaseURL     string // http://127.0.0.1:<port>
    ProviderURL string // ws://127.0.0.1:<port>/ws/provider
    AdminKey    string // bearer for the consumer API, funded
    ModelID     string
}
// Start boots the pinned public coordinator on free ports with an
// in-memory store, serves a model manifest from a local static server,
// registers ModelID in the catalog and funds the admin account.
func Start(ctx context.Context, opts Options) (*Net, error)
func (n *Net) Stop()
```

Known limit: the coordinator binary has no listen-address setting (it binds `:<port>` on every interface), so while the harness runs, other machines on the same network can reach it. The harness talks to it over `127.0.0.1` only and stops it when the tests end.

Measured boot recipe (JOURNAL 2026-12-20): environment `EIGENINFERENCE_ALLOW_MEMORY_STORE=true`, `EIGENINFERENCE_DEPLOYMENT_ENVIRONMENT=development`, `EIGENINFERENCE_ADMIN_KEY=<key>`, `EIGENINFERENCE_MIN_TRUST=none`, `EIGENINFERENCE_PORT=<port>`, `MODEL_REGISTRY_CDN_BASE_URL=http://127.0.0.1:<cdn port>`. Ready when `GET /health` is 200.

Catalog seed: the static server holds `v2/<slug>/<version>/manifest.json` and the listed files. `<slug>` is the model id with every character outside `[0-9A-Za-z._-]` replaced by `-`, trimmed of leading and trailing `-`, then `--` and the first 12 hex characters of SHA-256 of the model id. The manifest is `{schema_version: 1, model_id, version, r2_prefix: "v2/<slug>/<version>", files: [{path, size_bytes, sha256, role}], file_count, total_size_bytes, aggregate_sha256}` with files sorted by path and `aggregate_sha256` the SHA-256 of the files' raw digests concatenated in that order. Then `POST /v1/admin/models/register` with bearer admin key and `{model_id, version, display_name, quantization, max_context_length, max_output_length, min_ram_gb: 1, input_price: 1000, output_price: 1000, promote: true}` returns 200.

Balance: `POST /v1/admin/invite-codes` `{code, amount_usd: 10, max_uses: 1}` returns 201, then `POST /v1/invite/redeem` `{code}` returns 200. Both with the admin bearer.

Consumer request: `POST /v1/chat/completions` with the admin bearer. With no provider it answers 429 "no provider ... available".
