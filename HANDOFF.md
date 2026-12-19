# Actum: Handoff

Actum is a small language that AI agents write and run, for MCP servers, automation actions, pipelines and Code Mode. The interpreter is written in Go.

## Status (2026-12-19, third stop at 67% of the 5-hour usage limit; the user's limit was 85%. Task 8 is larger than one task's ~14 points, so it would have crossed 85% mid-loop.)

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
| 4 | Types, runtime values, program loader (`use`) | 9e16736, 1824d94 |
| 5 | Interpreter core (pure code, par, try/catch, scrubbing) | 4da4d5d, 9f3dd63 |
| 6 | Host, permissions, I/O modules (http, run, fs, store, secrets) | 4eebda2, 1862f86 |
| 7 | Retries and idempotency keys | 792580a, 8004419 |

### Current state
- **Next: Task 8 (LLM and MCP client).** Generate its brief with the skill's `scripts/task-brief` and dispatch a Sonnet builder from base 8004419 (after this handoff commit).
- Carry into the Task 8 dispatch:
  - MCP and LLM calls must go through `f.retry(mcpCall|llmCall, ...)` (internal/interp/retry.go). Transient = `mcp_transport`, and `llm_error` with Status 429/529 (set `Retryable`).
  - Retries log to `rt.Log` (stderr) with the error code only.
- Task 6 changes later tasks must respect:
  - A secret may not go in an HTTP query (`secret_leak`).
  - `basic()` credentials are added to the runtime's scrub list (`rt.addScrub`).
  - On a cross-host or https-to-http redirect, every header built from a secret is dropped.
  - `allow run` with a path matches only that exact path (after Abs). A bare name matches a bare command, with `.exe/.cmd/.bat/.com` stripped.
  - A `store.*` call inside a `store.update` lambda fails at once with `validation_error`.
- Task 7 rules later tasks must respect:
  - `retry N` means N+1 attempts. Without `safe`, only GET, HEAD and LLM calls are retried. Every other HTTP method is a write.
  - A raw `http.request` is also retried on 408/425/429/5xx. When attempts run out it returns the last record.
  - Retry-After and the backoff are both capped at 30 s, with jitter applied after the cap.
  - A `run` exit code above 125 is retried, but only under `safe`.
- Task 4 rulings to carry forward:
  - paths in Actum code are written with `/`
  - a file pulled in by `use` may hold only declarations; its top-level `let`s become constants, and anything else is a `use_script` error
  - a secret is stored behind a pointer, so no Go formatting path can print it
  - durations turn into text like `"30s"` in JSON
  - `T?` is assignable to `T`, and a record is assignable to a map when every field fits
- **Untracked `internal/guide/guide.md` and `evals/tasks.md`.** A side-chat Opus agent wrote both, and they are finished: the guide is exactly 1,500 words and there are 5 eval tasks. Neither is committed.
  - Do not let a builder commit them, and do not dispatch new agents to write them.
  - Review and commit them in Task 15 (guide) and Task 16 (eval tasks).
  - One of the four spec gaps that agent found is work for Task 9: the checker must allow a secret in a map written directly as the `headers:` argument.
- Deferred minors for Task 12 (serve) and Task 15 (guide) are in the ledger, for example: the scrub list grows with each `basic()` call; document that symlinks are not resolved and that `allow run` paths must match exactly.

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
- Stop at the usage limit the user gives for the session, and update this file before reaching it.

## Next session: start here
Prompt: "Continue Actum. Read actum/HANDOFF.md and the ledger at actum/.superpowers/sdd/2026-12-19-actum-v1/progress.md. Resume superpowers:subagent-driven-development on docs/superpowers/plans/2026-12-19-actum-v1.md at Task 8 (see Current state). internal/guide/guide.md and evals/tasks.md are finished but uncommitted: leave them for Tasks 15 and 16. Ask me for today's usage limit, check usage between tasks, and update HANDOFF.md before reaching it."
