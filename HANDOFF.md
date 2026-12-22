# Actum: Handoff

Actum is a small programming language that AI agents write and run. Its jobs are MCP servers, automation actions, schedules, webhooks and Code Mode scripts. The interpreter is a single Go binary. This file is written so that any coding agent (Gemini, Claude or another) can pick up the work.

## Status (2026-12-22)

**v2 plan APPROVED by the user 2026-12-22 with the three default answers; build started on local branch `v2-build`:**
- Plan: `docs/superpowers/plans/2026-12-22-actum-v2.md`. 23 tasks in 6 milestones; the first working language is Task 10.
- Answers: an action with no `timeout` gets the larger of 60 s and its written step timeouts; `mock WRITE "path"` needs no value; the untracked v1 examples were moved to `.superpowers/v1-examples/`. Two more questions are asked when the gRPC milestone starts.
- **Milestones 1 and 2 done and reviewed (Tasks 1-15):** the whole CLI runs v2: check, test, run, types, serve (stdio and HTTP), Code Mode, schedules, webhooks, deploy. `internal/v1` is deleted except the lexer and old examples that the VS Code grammar test reads (Task 21 removes them).
- **Hooks (Task 16) and A2A (Tasks 19-20) done and reviewed.** Not tried inside live Claude Code or against another vendor's agent.
- Next: grammar and guide (21-22), gRPC (17-18, needs the user's two answers), evals and final review (23).
- Progress ledger: `.superpowers/sdd/2026-12-22-actum-v2/progress.md` (gitignored). Sonnet writes the code, Opus reviews.

**v2 design APPROVED by the user 2026-12-21:**
- Design doc: `docs/superpowers/specs/2026-12-21-actum-v2-design.md`. A strict DSL for agent harness work: Terraform-style `{ }` blocks, action bodies as dot chains (the dot is a reading aid only; no variables, loops, lambdas or user functions), native HTTP verbs, gRPC calls, A2A (calling plus serving an agent card), `RUN`, required descriptions on every tool and input, inferred permissions, and harness hooks for Claude Code.
- Appendix: 20 example programs in final v2 syntax, never parsed: `docs/superpowers/specs/2026-12-21-actum-v2-examples.md`. The 14 converted from v1 come to 549 lines against 827 (−34%).
- Decisions by the user are marked [user] in the doc. Two grilling reviews are folded in (section 10).
- **All 6 syntax decisions are answered** (section 11), each with the recommended default. Nothing is pending.
- Hook JSON was checked against the live Claude Code docs on 2026-12-21. A guide draft covers the whole language in 1,202 words (`docs/superpowers/specs/2026-12-21-actum-v2-guide-draft.md`). A Haiku probe wrote 2 eval programs from that guide alone, both correct apart from one invented setting default.
- The three spec files are committed on the local branch `v2-design` (not pushed). Start prompts, not committed: `docs/superpowers/plans/claude-v2-start-prompt.md` and `gemini-v2-start-prompt.md`. Use one of them, not both on the same branch.
- Test baseline (2026-12-22): everything passes except `TestExamplesCheckAndTest`, which expects 7 examples and finds 8 because of the untracked v1 file `examples/todo.act`. `examples/github/` is untracked v1 code too.

## Status of v1 (2026-12-20)

**v1 is complete:**
- All 16 planned tasks are built and reviewed.
- A whole-branch review was done, and its fixes are in.
- It is merged into `main` and pushed.
- CI is green on Linux (with `-race`) and Windows.
- VS Code syntax highlighting extension (`editors/vscode/`) added, tested, documented in `README.md`, and installed locally in VS Code (`toxice.actum`).

Facts:
- Repo: https://github.com/Toxice/actum (private), on branch `main`. Local path: `C:\Users\Mor\Documents\vscode projects\actum`.
- The last push was `3d225f8`, and its CI run (50663033852) is green. Check the latest run with `gh run list --limit 1`.
- Licence: MIT (holder "Toxice").
- Go 1.27 is required (`go.mod`).

## Start here (any agent)

1. Read these, in order:
   - `README.md`: what Actum is, install, commands.
   - `internal/guide/guide.md`: the whole language in 1,498 words; the source of truth for syntax.
   - `skills/actum/SKILL.md`: the workflow for writing Actum programs, and the mistakes agents make most.
2. Build and test:
   ```sh
   go build -o actum.exe ./cmd/actum      # Windows; use -o actum elsewhere
   go vet ./...
   go test ./...
   ```
   Everything should pass. `gofmt -l .` should print nothing.
3. Try it:
   ```sh
   ./actum.exe check examples/notes.act
   ./actum.exe test examples/notes.act
   ```

## Where things are

| Path | What |
|---|---|
| `cmd/actum/` | CLI: check, run, serve, test, types, guide, deploy, version |
| `internal/lexer`, `parser`, `ast` | Front end |
| `internal/types`, `check` | Types and the checker (secrets, permissions, retries) |
| `internal/interp`, `value` | Interpreter, values, retries, secret scrubbing |
| `internal/host`, `perms` | Outside world (http, run, fs, store, llm, mcp) and `allow` checks |
| `internal/testrun` | `test` blocks and mocks |
| `internal/mcpserve`, `serve` | MCP server (stdio and HTTP), Code Mode, webhooks, schedules |
| `internal/deploy` | Dockerfile and Railway setup |
| `internal/guide` | `guide.md` (agent guide) and `full.md` (a copy of spec §5) |
| `examples/` | 7 checked and tested programs |
| `editors/vscode/` | VS Code syntax highlighting & language configuration extension for `.act` files, with Go grammar tests |
| `evals/` | Agent-writability test: tasks, the 5 programs, results |
| `acceptance_test.go` | End-to-end tests that drive the built binary |
| `docs/superpowers/specs/2026-12-19-actum-language-design.md` | The approved spec, the binding authority |
| `docs/superpowers/plans/2026-12-19-actum-v1.md` | The 16-task build plan (done) |
| `docs/v1-rulings.md` | Every decision made during the build, and every postponed small finding |

## Rules from the user (binding)

- **Any change to the language syntax goes to the user first.** Changing the guide's wording or behaviour inside the existing syntax is fine.
- **Ask before any `git push`**, and before anything that publishes, deploys, or changes the user's tool config. For example, `claude mcp add`, or installing the skill into `~/.claude/skills`.
- **Never run `railway` or `actum deploy` for real.** The Railway CLI is installed and may be logged in. Tests use the fakes `lookPath` and `runCmd` in `internal/deploy`.
- Talk to the user in English. Keep reports short: what changed, where to look, and the one thing you need from them.
- Stage files by explicit path, never `git add -A`. Do not commit `docs/Gemini_Generated_Image.jpeg` or `docs/logo-prompt.md`; they are the user's untracked files.
- Keep `guide.md` at or under 1,500 words; `TestGuideWordLimit` enforces it. If you change spec §5, re-copy it into `internal/guide/full.md` word for word.
- Every new behaviour gets a test. Run `go vet ./...`, `go test ./...` and `gofmt -l .` before each commit.
- Update this file at each stop point, and end it with a next-session prompt.
- The build was run with Claude models: Opus designed and reviewed, while Sonnet and Haiku wrote code. If you are a different agent, ask the user how they want work and review split. Do not assume.

## Language rules that are easy to break

These are all enforced by the code and covered by tests:
- Secrets go only to `auth:`, a `headers:` value, `env:` of `run`, `basic()`, or a `fn` param typed `secret`. Never into a query, a log, an error, a result, a collection, `any`, an LLM prompt, or a lambda capture.
- `retry N` means N+1 attempts. Without `safe`, only GET, HEAD and LLM calls retry. With `safe`, HTTP writes share one `Idempotency-Key`. A backoff that would cross the action deadline returns the last error instead.
- Constants are deep-frozen. Copy them with `.merge({})` or `.slice(0)` (both shallow), or `json.parse(json.stringify(x))` (deep).
- Actions take data, not functions.
- A Code Mode script sees only actions and built-ins: no fns, no constants, no secrets, no `env()`. It runs with no permissions, a 30 s timeout, at most 1 MB of source and a 1 MB result.
- `serve --http :8080` binds 127.0.0.1. A non-local host needs `ACTUM_TOKEN`.
- Webhooks ignore body fields that are not params. Bodies over 10 MB get 413.
- `deploy` needs `actum-linux` (from `bash scripts/build.sh`) next to the `.act` file. Without it, deploy stops with `missing_binary`.
- JSON output is capped at 10 MB (`too_large`).
- Paths in Actum code use `/`. `<` and `>` do not continue a line. `try` is a statement.

## What is left (pick with the user)

0. **v2 (current focus):** build the approved plan, from the first task the ledger does not list as complete.
1. **v1.1 cleanup:** triage the postponed small findings in `docs/v1-rulings.md` (section "Deferred minor findings") and isolate `ANTHROPIC_API_KEY` in `internal/interp/llm_mcp_test.go` (3 tests fail locally when `ANTHROPIC_API_KEY` is set in the process environment).
2. **In-Claude-Code check** (the user runs it): `claude mcp add actum-notes -- <abs>/dist/actum.exe serve <abs>/examples/notes.act`. A stdio stand-in already passed.
3. **Skill:** `skills/actum/SKILL.md` is not installed anywhere. It was tested by 2 agents but not compared against agents without it.
4. **Cleanup (on the user's OK):** `.superpowers/sdd/2026-12-19-actum-v1/` is the gitignored build scratch folder (ledger, reviews). Everything needed from it is now in `docs/v1-rulings.md`.
5. **Ideas the spec defers to later:**
   - a formatter and a language server;
   - more LLM providers (only Anthropic now);
   - MCP resources and prompts (only tools now);
   - resuming a job after a crash.

## Next session: start here

Prompt:

"Build Actum v2. Read HANDOFF.md, then `docs/superpowers/plans/2026-12-22-actum-v2.md` and the design doc it names. Use superpowers:executing-plans and superpowers:test-driven-development. Start at the first unchecked task, work on branch `v2-build`, tick the steps as you go, and stop at the next stop point with HANDOFF.md updated."
