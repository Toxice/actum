# Actum: Handoff

Actum is a small language that AI agents write and run, for MCP servers, automation actions, pipelines and Code Mode. The interpreter is written in Go.

## Status (2026-12-19, stopped at 64% of the 5-hour usage limit, at the user's request)

- Spec (approved): `docs/superpowers/specs/2026-12-19-actum-language-design.md`
- Plan (16 tasks): `docs/superpowers/plans/2026-12-19-actum-v1.md`
- Branch: `feat/actum-v1` (based on `main` 71d8471). Nothing has been pushed or merged.
- Execution method: superpowers:subagent-driven-development. Sonnet builds each task, Opus does the full task reviews, and Sonnet does the short re-reviews of fix rounds.

### Tasks done (each one reviewed, fixed and approved)
| Task | What | Commits |
|---|---|---|
| 1 | Scaffold, error record, lexer | 78e92e5, a56bb3b |
| 2 | Parser: expressions and statements | f5d1c16, 148935f |
| 3 | Parser: declarations, action headers, tests and mocks | 16b6b45, c12a475 |

### Current state
- **Task 4 (types and program loader) has not started.** Its brief is already written: `.superpowers/sdd/2026-12-19-actum-v1/task-4-brief.md`.
- **Untracked `internal/guide/guide.md` and `evals/tasks.md`.** A side-chat Opus agent wrote both, and they are finished: the guide is exactly 1,500 words and there are 5 eval tasks. Neither is committed.
  - Do not let a builder commit them, and do not dispatch new agents to write them.
  - Review and commit them in Task 15 (guide) and Task 16 (eval tasks).
  - The four spec gaps that agent found are now settled in the spec (commit ea61894). One of them is work for Task 9: the checker must allow a secret in a map written directly as the `headers:` argument.

### Rulings and deferred minor findings
- All of them are in the ledger: `.superpowers/sdd/2026-12-19-actum-v1/progress.md`. Read it before dispatching anything.
- Key rulings:
  - `<` and `>` do not continue a line.
  - A UTF-8 byte-order mark at the start of a file is ignored.
  - The `as:` named argument takes a type (`ast.TypeArg`).
  - In a server file, every top-level `let` is a module constant. In a script, it is a statement.
  - Short re-reviews use Sonnet. Full reviews use Opus.
- One deferred minor finding to remember: run `gofmt` over the tree before the final review (some files are CRLF).
- The shared rules every builder and reviewer gets are in `.superpowers/sdd/2026-12-19-actum-v1/implementer-rules.md` and `reviewer-rules.md`. Builders must stage their files by explicit path.

## Rules from the user
- Design and review are done by Opus. Code is written by Sonnet or Haiku subagents.
- Any syntax change after approval goes back to the user first.
- Ask before any GitHub push.
- Stop at 65% usage and update this file.

## Next session: start here
Prompt: "Continue Actum. Read actum/HANDOFF.md and the ledger at actum/.superpowers/sdd/2026-12-19-actum-v1/progress.md. Resume superpowers:subagent-driven-development on docs/superpowers/plans/2026-12-19-actum-v1.md from Task 4 (brief already written). First check whether internal/guide/guide.md and evals/tasks.md are complete. Stop at 65% usage and update HANDOFF.md."
