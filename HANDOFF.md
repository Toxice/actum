# Actum: Handoff

Actum is a small language that AI agents write and run, built for MCP servers, automation actions, pipelines and Code Mode. The interpreter is written in Go.

## Status (2026-12-19)
- The brainstorm is done. The user's decisions:
  - the action is the core unit
  - other languages are called only through their command line (`run`)
  - it runs locally, plus a one-command deploy to Railway
  - the interpreter is written in Go
  - the name is Actum
- The spec is written and has been through the builder review, with the review's answers folded in: `docs/superpowers/specs/2026-12-19-actum-language-design.md`.
- The user approved the spec on 2026-12-19.
- The plan is written: `docs/superpowers/plans/2026-12-19-actum-v1.md` (16 tasks).
- **Waiting for:** the user's review of the plan and an OK on the number of subagents. Nothing is built yet, and no git repo exists (Task 1 creates it).

## Rules from the user
- Design and review are done by Opus. Code is written by Sonnet or Haiku subagents.
- Any syntax change after approval goes back to the user first.
- Ask before any GitHub push.

## Next session: start here
Prompt: "Continue Actum. Read actum/HANDOFF.md and the spec. If the spec is approved, run superpowers:writing-plans, then build with superpowers:subagent-driven-development using Sonnet/Haiku implementers."
