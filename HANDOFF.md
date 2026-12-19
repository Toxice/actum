# Actum: Handoff

Actum is a small language that AI agents write and run, for MCP servers, automation actions, pipelines and Code Mode. The interpreter is written in Go.

## Status (2026-12-19, second stop at 79% of the 5-hour usage limit; the user's limit was 85%)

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
| 6 | Host, permissions, I/O modules (http, run, fs, store, secrets): **built, NOT yet reviewed** | 4eebda2 |

### Current state
- **Task 6 is built (commit 4eebda2, base 9f3dd63) but not reviewed yet.** The next step is the Opus task review: `reviewer-rules.md`, brief `task-6-brief.md`, report `task-6-report.md`, diff 9f3dd63..4eebda2. Then the fix loop, then Task 7. The builder's concerns, for the reviewer to judge:
  - **Redirects:** interp follows up to 5 hops, checks `allow net` on each one, and drops the Authorization header when the host changes.
  - **Path checks:** symlinks are not resolved, and `run`'s `cwd:` is not permission-checked.
  - **Store:** a `store.update` lambda that calls `store.*` waits on its own lock for 5 s, then fails.
  - **Secrets in results:** a secret echoed back in a successful HTTP body is not scrubbed, so the serve layer has to do it (Task 12).
  - **Missing evidence:** failing-test (RED) output was captured only for perms.
  - **Extra changes:** decodeJSON moved to value.DecodeJSON, value.Object gained a Kind field, and every builtin error is now scrubbed.
- Task 4 rulings to carry forward:
  - paths in Actum code are written with `/`
  - a file pulled in by `use` may hold only declarations; its top-level `let`s become constants, and anything else is a `use_script` error
  - a secret is stored behind a pointer, so no Go formatting path can print it
  - durations turn into text like `"30s"` in JSON
  - `T?` is assignable to `T`, and a record is assignable to a map when every field fits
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
- Stop at the usage limit the user gives for the session, and update this file before reaching it.

## Next session: start here
Prompt: "Continue Actum. Read actum/HANDOFF.md and the ledger at actum/.superpowers/sdd/2026-12-19-actum-v1/progress.md. Resume superpowers:subagent-driven-development on docs/superpowers/plans/2026-12-19-actum-v1.md with the Task 6 review (see Current state). internal/guide/guide.md and evals/tasks.md are finished but uncommitted: leave them for Tasks 15 and 16. Ask me for today's usage limit, check usage between tasks, and update HANDOFF.md before reaching it."
