# 0001. Portable provider node, proven on a local coordinator

- Date: 2026-12-20
- Status: accepted
- Reversibility: two-way door (cheap to undo)

## Context

The ask on 2026-12-20 was "the core infra or engine that will make it possible for anyone to fork and build the rest, or whenever the Eigen Labs team want to build it". The earlier plan in this conversation covered only a local API and a router on Windows, with provider registration listed as a non-goal.

Three facts forced a choice of what "core" means:

- The Swift provider has no portability seam. Upstream's own report found 4 of 12 `provider-swift` targets build on Linux (d-inference PR #1444, section "Linux Build Gaps").
- Production admission is App Attest only (`docs/architecture/security/provider-trust.md:5,31` at upstream `4510163c`), and the policy lives in a private repository.
- The last public coordinator source is still fetchable at `dccc9ee0333393e70e79f189f02284f0f2767d3e` (2026-10-06).

## Options

1. Local API and router only: small and useful today, but it leaves the hard question open. Nobody learns whether a non-Swift node can hold a provider session at all.
2. Portable provider node in Go that speaks the provider wire protocol, with the engine and attestation behind interfaces, proven end to end against a local copy of the last public coordinator: answers the hard question and gives the team a starting point. It cannot serve production traffic and it targets an October protocol snapshot.
3. Port the Swift provider: largest surface, Apple frameworks throughout, no way to verify on this machine.

## Decision

Build option 2 first, then add the local API and router from option 1 on top of the same engine seam. The node connects as a provider only to a coordinator started locally by the test harness, never to `api.darkbloom.dev`.

## Why

- The unknown that decides feasibility is the provider session, so it is built first (rule: get to the answer first, then harden).
- The Darkbloom licence (LICENSE sections 1 to 3 and 6) limits their code to the Darkbloom platform and permits research use. So offshoot copies no upstream code, runs the coordinator only as a local research fixture fetched at test time, and does not use the Darkbloom name as its own.
- Go cross-compiles to `windows/amd64` with no C toolchain, and MLX ships native Windows CUDA wheels since 0.32.0 (PyPI, checked 2026-12-20), so the engine stays a separate OpenAI-compatible process.

## Revisit if

- The local coordinator cannot be made to route to an un-attested provider without patching its source.
- Eigen Labs publishes a non-Apple provider runtime, or objects to interoperability work.
- The protocol at upstream master has moved so far from the October snapshot that the session code has no value as a reference.
