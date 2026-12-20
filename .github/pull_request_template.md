## Problem

What was broken, missing, or risky before this change. One or two sentences, plain and specific — not "improve X" but the concrete failure or gap.

## What changed

What this PR actually does, as a bullet list tied to files. Name the owned files touched, not a narrative of the work session.

## What stays unchanged

The invariants and behaviour this PR does not touch. Say it explicitly, even when obvious — this is what a reviewer should NOT need to re-verify.

## Stack position

- Base branch: `<branch this PR targets>`
- Depends on: `<PR # or "none">`
- Blocks: `<PR # or "none">`

## Before / after

Diagram both the behaviour and the code shape. A PR without this diagram is not ready for review.

```mermaid
flowchart LR
  subgraph Before
    A1[Old behaviour or structure]
  end
  subgraph After
    B1[New behaviour or structure]
  end
  A1 -.->|this PR| B1
```

## Validation

Exact counts and commands run, with real output — not "tests pass."

- `<command>` → `<N tests, N pass, N fail, N skipped>`
- Lint/typecheck/shellcheck output if applicable.
- SHA the validation ran against: `<short sha>`.

## Not claimed

What this PR does NOT prove or fix, so the next reader doesn't inherit false confidence. Name skipped tests, untested paths, or deferred work explicitly.

## Rollout / rollback / removal

- **Rollout:** how this ships (flag, shadow mode, direct merge).
- **Rollback:** the exact env var, flag, or revert path if this needs to come out fast.
- **Removal:** when any compatibility shim or temporary code here can be deleted, and what condition triggers it.
