@AGENTS.md

# Claude Code notes

Claude Code-specific notes only: everything else lives in `AGENTS.md`, imported above.

## Subagents

groundtruth's installer installs the role agents into Claude Code as subagents, each with its own frontmatter model: `scout` and `doc-keeper` run on Haiku, `test-writer` and `implementer` on Sonnet, `verifier` and `code-reviewer` on Opus, and `architect`/`reviewer` on Fable for the highest-stakes spec and review work.

## Subagent model fallback (the rerun rule)

`architect` and `reviewer` run on Fable. A usage or rate-limit error fails a Fable subagent before it reads its prompt, and Claude Code's own `fallbackModel` does not trigger on billing/rate-limit errors — so the fallback is an orchestrator rule, not something the subagent does itself: if `architect` or `reviewer` fails this way, the orchestrator reruns it with `model: opus` and records the model that actually ran in the JOURNAL block's `model:` field.

## Hooks in effect (if installed)

- **PreToolUse (Bash):** blocks/asks on risky `git`/`gh`/deploy commands, per this repo's `.groundtruth.json` `guard.mode` and `protectedBranches`.
- **PostToolUse:** runs `fastCheck` from `.groundtruth.json` after edits; failures are surfaced back to the agent immediately.
- **Stop:** `shadow` mode by default, only logging a session that changed code with no new `docs/JOURNAL.md` evidence line; `enforce` mode blocks once.
- **SessionStart:** injects the JOURNAL snapshot and open TASKS so a fresh session resumes without re-deriving context.

This is what makes the enforcement described in `AGENTS.md` real. It only fires here, inside Claude Code — the same repo opened in another tool gets none of it.

Kill switch: `GROUNDTRUTH_HOOKS=off` or `~/.config/groundtruth/disabled` disables every hook.
