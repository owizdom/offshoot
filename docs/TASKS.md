# TASKS: spec 0001, portable provider node

Every track owns a disjoint file list. An agent writes only inside its own list; anything else is a stop-and-report. Implementers never run git; the orchestrator commits.

| Track | Branch | Worktree | Owns | AT |
|---|---|---|---|---|
| A wire-seal | `owizdom/spec-0001` | main checkout | `wire/`, `seal/` | AT1, AT2 |
| B engine | `owizdom/spec-0001` | main checkout | `engine/` | AT3 |
| C link | `owizdom/spec-0001` | main checkout | `attest/`, `link/` | AT4, AT5, AT6 |
| D local | `owizdom/spec-0001` | main checkout | `router/`, `localapi/` | AT7, AT8 |
| E node | `owizdom/spec-0001` | main checkout | `node/`, `cmd/`, `devnet/` | AT9, AT10, AT11 |

Test files (`*_test.go`) in each directory belong to the test-writer. Implementers do not edit them.

## Status

- [x] Spec accepted (ADR 0001)
- [x] Seam contract landed (`docs/CONTRACT.md`)
- [x] Failing tests landed for tracks A to E
- [x] Wave 1: A and B pass their tests
- [x] Wave 2: C and D pass their tests
- [x] Wave 3: E, devnet e2e against the real coordinator
- [x] Review: reviewer and verifier on ec84c8c, fixes at f3ecb95
- [x] Fresh re-review of the fix diff: no in-scope finding
- [x] Parked on 2026-12-20 by the owner. Not done and not claimed: a run on a Windows machine with an NVIDIA card
