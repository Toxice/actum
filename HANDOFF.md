# Actum: Handoff

Actum is a small language that AI agents write and run, for MCP servers, automation actions, pipelines and Code Mode. The interpreter is written in Go.

## Status (2026-12-20, sixth stop: usage 62% after Task 14; Task 15 would cross the 85% limit partway.)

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
| 12 | MCP server (stdio + HTTP handler) and Code Mode | 7d8c430, b1cb12d |
| 13 | HTTP serve: /mcp, webhooks, /healthz, schedules, auth | 03296d5, ead42f1 |
| 14 | Deploy (Dockerfile, ignore files, Railway) | 1c3d832, af4b303 |

### Current state
- **Next: Task 15 (guide, examples, acceptance tests).** Its brief is already generated at `.superpowers/sdd/2026-12-19-actum-v1/task-15-brief.md`. Dispatch a Sonnet builder from the HEAD after this handoff commit.
- **`internal/guide/guide.md` is now final for Task 15.** An Opus pass on 2026-12-20 folded in the implementation rulings. It is 1,492 words, and every sample passes `actum check` (the test sample and the 3 examples also pass `actum test`). It is still uncommitted. The Task 15 builder commits it together with `full.md` (spec §5), the examples and `acceptance_test.go`. The builder must NOT rewrite guide.md: if a test exposes a guide error, it reports it, and Opus fixes it.
  - The guide leaves out: `readOnlyHint` being non-transitive, symlinks not being resolved, and `run cwd:` not being permission-checked (all cut for the word limit).
- `evals/tasks.md` stays untracked until Task 16.
- Carry into the Task 15 dispatch:
  - `TestHTTPAcceptance` should bind `127.0.0.1:0`. An empty host binds loopback; a non-local host needs `ACTUM_TOKEN`.
  - Every example's used files must sit inside `examples/`, because deploy copies only the entry folder.
  - Never run `railway` or `actum deploy` in tests. The Railway CLI is installed and may be logged in. Deploy has `lookPath`/`runCmd` package vars for fakes.
- Task 13/14 rules:
  - `serve --http`: an empty host (`:8080`) binds 127.0.0.1. A non-local host requires `ACTUM_TOKEN`. When `ACTUM_TOKEN` is set, it is enforced on localhost too. The bearer scheme is case-insensitive. A webhook body over 10 MB gets 413 `too_large`. runs.jsonl stamps are UTC.
  - `deploy` writes a Dockerfile, `.dockerignore` and `.railwayignore` (each only if absent). It refuses `railway up` (`secret_upload`) while `.env` exists and neither `.railwayignore` nor `.gitignore` has a `.env` or `/.env` line. Variables are printed as `railway variable set NAME=<value>`.
- Task 12 rules that later tasks must respect:
  - **Actions take data, not functions.** An argument that is or contains a function is a `type_error`, on every call path. The guide (Task 15) must say this.
  - A Code Mode script:
    - sees only the program's actions and builtins, not its fns, constants or secrets;
    - may contain statements only (no declarations);
    - runs with no permissions, a 30 s timeout and a 1 MB result cap.
  - The signature-line builder moved to `internal/program/sig.go`.
- Interfaces added in Tasks 8-12 that later tasks use:
  - `interp`: `SetRetrySleep`, `Eval`, `ScrubText`, `LLMKeyName`, `Runtime.Close`.
  - `perms.ProgName`.
  - `host`: `ListTools(ctx, name, MCPServer{Kind, Target, Token})` and `(*Real).Close`.
  - `check.Check` never panics; a panic comes back as `internal_error`.
  - `testrun.Run`.
  - `mcpserve.Build`, `ServeStdio`, `HTTPHandler`; `program.Signature`.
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
- **Untracked `internal/guide/guide.md` and `evals/tasks.md`.** Both are finished; neither is committed. The guide was updated by Opus on 2026-12-20, and there are 5 eval tasks.
  - Commit them in Task 15 (guide) and Task 16 (eval tasks). Do not let a builder commit them earlier.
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
Prompt: "Continue Actum. Read actum/HANDOFF.md and the ledger at actum/.superpowers/sdd/2026-12-19-actum-v1/progress.md. Resume superpowers:subagent-driven-development on docs/superpowers/plans/2026-12-19-actum-v1.md at Task 15 (see Current state): dispatch the Sonnet builder with the existing task-15-brief.md and the carry-over items, then run an Opus review and the fix loop, then Task 16, then the final whole-branch review. internal/guide/guide.md is final (the builder commits it but does not rewrite it); evals/tasks.md waits for Task 16. Never run railway or actum deploy. Check usage between tasks; stop and update HANDOFF.md at 85% or when the next task would cross it."
