# Actum: Handoff

Actum is a small language that AI agents write and run, for MCP servers, automation actions, pipelines and Code Mode. The interpreter is written in Go.

## Status (2026-12-20, fourth stop at 66% of the 5-hour usage limit; the user's limit is 85%. Task 12 is one of the largest tasks and would cross 85% mid-loop.)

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
| 8 | LLM and MCP client | aee3ea7, e73e080 |
| 9 | Checker | df7cdd3, 34efdbc |
| 10 | Test runner and mocks | d20f360, f409602 |
| 11 | CLI: check, run, test, types, guide, version | 5ff9294, bf676c9 |

### Current state
- **Next: Task 12 (the MCP server over stdio and HTTP, plus Code Mode).** Generate its brief with the skill's `scripts/task-brief` and dispatch a Sonnet builder from the HEAD after this handoff commit.
- Carry into the Task 12 and 13 dispatches. These are load-bearing:
  - Every Runtime must `defer rt.Close()`, so stdio MCP child processes do not outlive it.
  - Use one `host.Real` per Runtime. The MCP session cache lives on Real and is keyed by server name.
  - Host wrappers must forward the ctx: MCP server details travel in it (`host.WithMCPServer` / `MCPServerFrom`).
  - Scrub everything printed or returned with `rt.ScrubText`, the runtime scrubber. It handles longest-first order, JSON-escaped and %q forms, and the base64 basic-auth extras. A secret echoed in a successful HTTP body is not scrubbed inside the runtime, so tool results must be scrubbed by the serve layer.
  - The `rt.extra` scrub list grows with each `basic()` call. Dedupe it, or scope it per run, for long-running serve.
  - `expect` source text is re-read from disk (`sourceAfter`). In-memory Code Mode programs get "(source not available)".
  - Add the `types --mcp` end-to-end test once `serve` can act as a stdio fixture.
- Interfaces added in Tasks 8-11 that later tasks use:
  - `interp`: `SetRetrySleep`, `Eval`, `ScrubText`, `LLMKeyName`, `Runtime.Close`.
  - `perms.ProgName`.
  - `host`: `ListTools(ctx, name, MCPServer{Kind, Target, Token})` and `(*Real).Close`.
  - `check.Check` never panics; a panic comes back as `internal_error`.
  - `testrun.Run`.
  - `internal/guide/guide.go` embeds `*.md` and falls back when guide.md is absent. A placeholder `full.md` is committed.
- Language rules from Tasks 6-10:
  - A secret is not allowed in an HTTP query.
  - `allow run` with a path matches only that exact path.
  - `retry N` means N+1 attempts. Without `safe`, only GET, HEAD and LLM calls are retried.
  - The checker rejects a lambda that captures a global secret (the guide must show a `for` loop or `fn f(k: secret)`).
  - `mock llm` works without mocking the key, because the test runner gives `ANTHROPIC_API_KEY` a placeholder.
- Task 4 rulings to carry forward:
  - paths in Actum code are written with `/`
  - a file pulled in by `use` may hold only declarations; its top-level `let`s become constants, and anything else is a `use_script` error
  - a secret is stored behind a pointer, so no Go formatting path can print it
  - durations turn into text like `"30s"` in JSON
  - `T?` is assignable to `T`, and a record is assignable to a map when every field fits
- **Untracked `internal/guide/guide.md` and `evals/tasks.md`.** A side-chat Opus agent wrote both, and they are finished: the guide is exactly 1,500 words and there are 5 eval tasks. Neither is committed.
  - Review and commit them in Task 15 (guide) and Task 16 (eval tasks). Do not let a builder commit them earlier.
  - `ANTIGRAVITY-PROMPT.md` (untracked) is a prompt the user wrote for continuing in Antigravity or Gemini. Leave it alone.
- Deferred minors are in the ledger. The final review must triage them, including several marked for Tasks 12, 13 and 15.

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
Prompt: "Continue Actum. Read actum/HANDOFF.md and the ledger at actum/.superpowers/sdd/2026-12-19-actum-v1/progress.md. Resume superpowers:subagent-driven-development on docs/superpowers/plans/2026-12-19-actum-v1.md at Task 12 (see Current state). internal/guide/guide.md and evals/tasks.md are finished but uncommitted: leave them for Tasks 15 and 16. Ask me for today's usage limit, check usage between tasks, and update HANDOFF.md before reaching it."
