# AGENTS.md

Tool-agnostic instructions for any coding agent working in this repo (Claude Code, Codex, Cursor, or otherwise). Keep this file under 200 lines and limited to what can't be read straight from the code.

## Commands

- Build: `go build ./...`
- Test: `go test ./...`
- Devnet e2e (real coordinator): `bash devnet/fetch-coordinator.sh && go test -tags devnet ./devnet/...`
- Lint/typecheck: `go vet ./...`
- Cross-compile: `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./...`

## Invariants

List behaviour that must never change silently — the things a reviewer should check without being told:
- The devnet attester refuses every coordinator URL whose host is not loopback. Its claims are self-asserted and must never reach a real coordinator (`docs/CONTRACT.md` 2.6, tests in `attest/` and `link/`).
- No upstream code is copied. `.ref/` is ignored by git and is a read-only fixture.
- No cgo and no OS-specific import outside build-tagged files; the module compiles for `windows/amd64`.

## Build rules

1. **Spec before code.** Anything bigger than a one-sentence diff gets a spec with acceptance tests first (`docs/specs/`), approved by a human before implementation starts.
2. **Failing tests before implementation.** Tests are written to fail for the right reason before the fix/feature lands; implementation makes them pass without editing the tests. If a test looks wrong, stop and report the exact assertion — don't work around it.
3. **No "done" without evidence.** A task isn't finished until you've shown a real test/CI run with counts (not "should work"), and `docs/JOURNAL.md` has an entry with an `evidence:` line.
4. **Owned files only.** Each track/agent writes only inside its declared file list (`docs/TASKS.md`). Touching another track's files is a stop-and-report, not a workaround.
5. **Agents never commit or push.** Only the orchestrator (main session, human-driven) commits, and only a human decides what it may push. `reviewer`, `verifier`, `doc-keeper`, `scout` and `architect` may run read-only git (`diff`, `log`, `show`, `status`) to see what changed; `implementer` and `test-writer` run no git at all. Agents leave changes in the working tree and return a JOURNAL block.
6. **Parallelise only independent work.** Tracks run in parallel only when their owned files are disjoint; anything with a real dependency runs sequentially or stacks its branch on the dependency.
7. **State lives in files.** `docs/JOURNAL.md` (resume-first log), `docs/TASKS.md` (tracks + status), `docs/specs/` — not in chat history that can be lost between sessions.
8. **Tripwires over silent green.** Pipe or run any test run's output through `gt-tripwire`: treat zero executed tests, or any skipped test, as a failure, not a pass. When `gt-tripwire` is not installed, read the runner's own summary counts instead and still treat zero executed tests or any skipped test as a failure.

## PR rules

Every PR uses `.github/pull_request_template.md`: Problem / What changed / What stays unchanged / Stack position / Before-after Mermaid diagram / Validation (real counts + SHA) / Not claimed / Rollout-rollback-removal.

- The writer never reviews its own work. A fresh reviewer checks the diff against the spec and the contracts file, labeling findings `CONFIRMED` or `PLAUSIBLE`.
- Review runs until no in-scope finding remains. In scope means it breaks a quoted sentence of the task, crashes or loses data on covered input, or regresses existing behaviour. Out-of-scope findings become PR follow-ups, never fixes.
- Small, stacked PRs beat one large one. Build every PR branch before opening it — a clean cherry-pick is not proof it compiles.
- A human merges. A human grants the orchestrator standing permission to push branches in the `branchPrefix` lane (default `agent/*`) and open draft PRs on owned repos without asking each time; pushing to `main`/`master`, force-pushing, merging, or deploying always needs an explicit human step.

## Guardrails, honestly

groundtruth ships hooks that can enforce some of these rules automatically: blocking risky git/deploy commands, running a fast check after edits, flagging a session that changed code with no new `docs/JOURNAL.md` evidence line, and surfacing the JOURNAL snapshot and open TASKS at session start. That enforcement runs only in Claude Code; `.groundtruth.json` (`guard.mode`, `protectedBranches`, `branchPrefix`, `fastCheck`, `stopGate`) configures the hooks' behaviour. In every other tool nothing runs these checks mechanically — follow the rules above because they are the contract, not because something will stop you if you don't.

## Roles

`scout` (read-only inventory) → `architect` (spec/seam/tasks, read-only git) → `test-writer` (failing tests) → `implementer` (owned files, no git) → `reviewer` (adversarial, fresh context) → `verifier` (proves/refutes each claim) → `doc-keeper` (docs move with code).
