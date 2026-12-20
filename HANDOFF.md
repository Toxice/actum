# Actum: Handoff

Actum is a small language that AI agents write and run, for MCP servers, automation actions, pipelines and Code Mode. The interpreter is written in Go.

## Status (2026-12-20: v1 complete, merged into main, pushed to private GitHub Toxice/actum. Local main is 3 commits ahead of origin: README + logo, and the CI timing fix. Those are not pushed yet.)

- Spec (approved): `docs/superpowers/specs/2026-12-19-actum-language-design.md`
- Plan (16 tasks): `docs/superpowers/plans/2026-12-19-actum-v1.md`
- Branch: `main`, with remote `origin` = https://github.com/Toxice/actum (private). feat/actum-v1 was merged and then deleted.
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
| 15 | Guide, full.md (spec §5), 7 examples, acceptance tests | dea04e5, 66c96a1 |
| 16 | build.sh, start-up timing, Haiku eval (5/5 first try), results | f3d4b9c, 7ec2467 |

### Current state
- **Final review done (Opus, `.superpowers/sdd/2026-12-19-actum-v1/final-review.md`): With fixes.** It found 2 Critical issues (a cyclic record crashes `serve`; `env()` is readable in Code Mode) and 6 Important ones (constants can be changed; extra webhook fields give a 500; no parser depth or script size cap; `--json` is missing on test/types/deploy; deploy writes a Dockerfile for an unpublished module; no CI). The rulings are in `final-fixes.md` and the ledger.
- Fix wave done: commits 12cb146, 9418193, 8930146 and 7f2ad44. A Sonnet re-review found all 12 findings addressed. The changes:
  - `env()` is refused in Code Mode.
  - Constants are frozen; copy them with `.merge({})` or `.slice(0)`.
  - Webhooks drop body keys that are not params.
  - Parser nesting is capped at 500, and a script larger than 1 MB is refused.
  - `--json` now works on test, types and deploy.
  - deploy needs `actum-linux` next to the .act file (`missing_binary`).
  - A backoff that would cross the deadline returns the last error.
  - There is one snake_case regex (`errs.Snake`).
  - Spec §5.16 lists all the error codes.
  - There is a CI file, `.github/workflows/ci.yml`. It is unverified until a push.
- Follow-ups after the fix wave. The user approved these, and each was reviewed:
  - 4420375: `hasFunc` and `deepEqual` now walk shared values in linear time; `a == a` on a cycle is now true.
  - b71bdcb: `value.Marshal` stops at 10 MB with `too_large`, and `deepEqual` remembers pairs already proven equal.
  - 9ee4a3e: 6 guide words (read-only constants, `env()` refused in Code Mode, deploy needs `actum-linux`). The guide is now 1,498 words.
  - 9b5b8cf: string interpolation of a value over 10 MB gives "<value larger than 10 MB>" instead of hanging.
- **CI, first run (push of 6fc8165):**
  - Windows passed.
  - Linux `-race` found NO data races. 3 timing tests failed only because -race made the 10 MB work take 5-7 s against a 3 s bound.
  - Fixed in 75f346a by changing the bounds to 30 s. Not pushed yet; the next push re-runs CI.
- CI is GREEN on Linux (-race) and Windows after 75f346a (run 50662553382), so spec §8.7 is met.
- MIT LICENSE (holder: Toxice). README code blocks use Swift highlighting, and `.gitattributes` maps `*.act` to Swift for coloring only (not counted in language stats).
- Skill `skills/actum/SKILL.md` (663 words) was written by Sonnet with writing-skills and tested by 2 Haiku agents on new tasks, both passing check and test. It is not installed in ~/.claude/skills; that is the user's call.
- README.md written with docs/logo.png, a 480 px copy of the user's logo (commit 9efe2b7). There is no licence file yet, and the README says so.
- **Merged into local main (2026-12-20).** The full suite passed on the branch and on the merged main. There is no remote yet. When the user adds a GitHub remote and approves a push, CI runs for the first time: the first Linux run of all packages and the first `-race` run.
- Every ruling and deferred minor is listed in `docs/v1-rulings.md`.
- Eval (spec §8.6): 5 Haiku agents, given only the guide, wrote 5 programs. All 5 passed `check` on the first try, and all must-include items were met (evals/results.md).
- Start-up (spec §8.8): Linux median is 3.7 ms. Windows is 41.6 ms, bounded by Windows process creation (whoami.exe takes 49.5 ms).
- Left for the user: the in-Claude-Code check, `claude mcp add actum-notes -- <abs>/dist/actum.exe serve <abs>/examples/notes.act`. A stdio stand-in passed.
- The spec changed as text only in Task 15: the §5.17 sample now uses the `\{` escape, and §5.8 says a mismatched `as:` after the retry raises llm_error. full.md was re-copied.
- `.gitattributes` now forces LF for `*.go` and `*.sh`. `dist/` is gitignored.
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
- Deferred minors are in the ledger. The final review must triage them, including several marked for Tasks 12, 13 and 15.

### Rulings and deferred minor findings
- All of them are in the ledger: `.superpowers/sdd/2026-12-19-actum-v1/progress.md`. Read it before dispatching anything.
- Key rulings:
  - `<` and `>` do not continue a line.
  - A UTF-8 byte-order mark at the start of a file is ignored.
  - The `as:` named argument takes a type (`ast.TypeArg`).
  - In a server file, every top-level `let` is a module constant. In a script, it is a statement.
  - Short re-reviews use Sonnet. Full reviews use Opus.
- The shared rules every builder and reviewer gets are in `.superpowers/sdd/2026-12-19-actum-v1/implementer-rules.md` and `reviewer-rules.md`. Builders must stage their files by explicit path.

## Rules from the user
- Design and review are done by Opus. Code is written by Sonnet or Haiku subagents.
- Any syntax change after approval goes back to the user first.
- Ask before any GitHub push.
- Stop at the usage limit the user gives for the session, and update this file before reaching it.

## Next session: start here
Prompt: "Continue Actum. Read actum/HANDOFF.md. If origin/main is behind local main, ask me before pushing, then check that CI is green (`gh run list`). Options after that:
- run the in-Claude-Code check;
- add a licence (my choice);
- triage the deferred minors in docs/v1-rulings.md for v1.1.
The build workspace .superpowers/sdd/2026-12-19-actum-v1 can be deleted once I say so."
