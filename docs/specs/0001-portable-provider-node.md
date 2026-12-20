# Spec 0001: portable provider node

- **Status:** ACCEPTED 2026-12-20 under the owner's standing instruction to build without check-ins (ADR 0001)
- **Owner:** architect (Fable 5.2)
- **Contract:** `docs/CONTRACT.md` holds the wire facts and the Go seams. It is authoritative for every track.

## 1. Objective

A Go program, `offshoot`, that builds for `windows/amd64`, `linux/amd64` and `darwin/arm64` with no C toolchain and does two jobs:

1. Holds a provider session with a Darkbloom coordinator: registers, answers challenges, heartbeats, opens a sealed chat request, runs it on an engine, and streams sealed chunks back until completion.
2. Serves a local OpenAI-compatible API that answers from the local engine first and passes a request on to the owner's other machines or the network under the same rules as upstream's local router.

Done means: the unmodified last public coordinator (`dccc9ee0`), started locally by the devnet harness and reached over loopback, routes a consumer chat completion to offshoot and the consumer receives the engine's tokens, streaming and non-streaming.

## 2. Non-goals

- Serving production traffic. offshoot holds no attester that production accepts.
- Porting or copying upstream code. The upstream tree under `.ref/` is read for wire facts only.
- A model engine. The engine is any OpenAI-compatible HTTP server (stock `mlx_lm.server` in tests).
- Windows execution evidence. This spec claims a clean cross-compile only.
- Vision, media, tools metadata, prefix cache, autopilot, load and prefetch commands, cluster, App Attest, earnings.
- Router extras: alias retry, memory wait, response caches, the "only owned machine" exception to the 402 retry.

## 3. Stack

```
wire/      protocol message types and JSON codec
seal/      NaCl box open and seal for requests and response chunks
engine/    Engine interface, OpenAI-compatible adapter
attest/    Attester interface, devnet attester (loopback only)
link/      provider session: register, challenge, heartbeat, jobs, reconnect
router/    local router decisions and upstream forwarding
localapi/  local OpenAI-compatible HTTP server
node/      configuration and wiring
cmd/offshoot/  entry point
devnet/    harness that boots the pinned public coordinator, and the e2e tests
```

Branch `owizdom/spec-0001`. Nothing depends on this yet.

## 4. Seam contract

See `docs/CONTRACT.md` sections 2 (wire facts) and 3 (Go seams).

## 5. Acceptance tests

**T** = automated in `go test ./...`. **D** = automated under `-tags devnet` against the real coordinator binary. **L** = live run recorded in the JOURNAL.

| # | Test | Type | Passes when |
|---|---|---|---|
| AT1 | wire codec | T | Every message in CONTRACT 2 encodes to the listed JSON keys with a top-level `type`, unknown inbound keys are ignored, and `PeekType` returns the discriminator. |
| AT2 | seal | T | A request sealed with Go `nacl/box` as CONTRACT 2.5 describes opens to the plaintext; a chunk sealed by `SealChunk` opens with the peer secret and carries the node's own public key; a tampered ciphertext, short ciphertext or bad key is an error. |
| AT3 | engine adapter | T | Against a stub OpenAI server, `Chat` forces `stream` and `include_usage`, emits each `data:` event once in order, never emits `[DONE]`, returns the usage counts, and maps upstream 404, 429, 503 and other errors to the failure codes in CONTRACT 3. |
| AT4 | attester | T | The devnet attester accepts loopback coordinator URLs and refuses every other host, including `api.darkbloom.dev`. |
| AT5 | link session | T | Against a fake coordinator: register is the first frame with the contract fields; a challenge is answered with the echoed nonce and the registered key; heartbeats arrive at the configured interval with an idle slot per model; one sealed request yields sealed chunks then exactly one `inference_complete` with usage; an engine failure yields one `inference_error` with a contract failure code; `cancel` stops the engine call; a dropped socket reconnects and registers again. |
| AT6 | link refusal | T | `link.Run` returns an error before dialling when the attester refuses the coordinator URL. |
| AT7 | router decisions | T | The decision table in CONTRACT 4 holds for every route, peer class, key state and local status. |
| AT8 | local API | T | Local model answers locally; a pass-on request reaches the stub upstream with exactly the contract headers and the original body; a `prefer` 402 is retried once as `self`; error shapes and codes match CONTRACT 4; `/v1/models` merges in contract order without duplicates. |
| AT9 | devnet e2e, test engine | D | Real coordinator plus offshoot plus a deterministic stub engine: a non-streaming and a streaming consumer request both return the stub's text and usage, and the stream ends with one `[DONE]`. |
| AT10 | cross-compile | T | `CGO_ENABLED=0 go build ./...` succeeds for `windows/amd64`, `linux/amd64` and `darwin/arm64`. |
| AT11 | devnet e2e, real engine | L | Same as AT9 with `mlx_lm.server` and `mlx-community/Qwen3-0.6B-4bit`: the consumer receives non-empty model text. |

## 6. Tracks

| Track | Owns | Depends on | AT |
|---|---|---|---|
| A wire-seal | `wire/`, `seal/` | none | AT1, AT2 |
| B engine | `engine/` | none | AT3 |
| C link | `attest/`, `link/` | A, B | AT4, AT5, AT6 |
| D local | `router/`, `localapi/` | B | AT7, AT8 |
| E node | `node/`, `cmd/`, `devnet/` | A to D | AT9, AT10, AT11 |

Wave 1 runs A and B. Wave 2 runs C and D. Wave 3 runs E.

## 7. Pre-mortem: "this shipped and failed; why?"

| # | Failure | Mitigation in this spec |
|---|---|---|
| 1 | Unit tests pass against a fake coordinator that encodes our own misreading of the protocol. | AT9 runs the unmodified upstream binary. It is the judge, not the fake. |
| 2 | The devnet claims (system integrity on, in-process engine, backend `mlx-swift`) leak to a real coordinator and misrepresent a machine. | The devnet attester refuses every non-loopback URL before dialling (AT4, AT6). No flag lifts it. |
| 3 | Someone reads the repo as "Windows can join Darkbloom today". | README states what the proof covers and lists each gate production would still refuse (`docs/GATES.md`). |
| 4 | The protocol moved after October. | Stated as a limit. `docs/GATES.md` records the snapshot commit and the known later changes. |
| 5 | Upstream code ends up copied into the repo. | Every agent brief forbids it; `.ref/` is ignored by git; the reviewer checks for it. |
| 6 | Scope grows into an engine or a full router clone. | Non-goals above. Out-of-scope review findings are logged, never fixed. |

## 8. Rollout, rollback, removal

- **Rollout:** local repository only. Publishing is the owner's decision.
- **Rollback:** delete the repository; nothing is installed or deployed.
- **Removal:** the devnet attester and the loopback rule go when a real attester exists that a coordinator operator accepts.
