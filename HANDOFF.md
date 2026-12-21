# Actum: Handoff

Actum is a small programming language that AI agents write and run. Its jobs are MCP servers, automation actions, schedules, webhooks and Code Mode scripts. The interpreter is a single Go binary. This file is written so that any coding agent (Gemini, Claude or another) can pick up the work.

## Status (2026-12-21)

**v2 design APPROVED by the user 2026-12-21 (nothing implemented):**
- Design doc: `docs/superpowers/specs/2026-12-21-actum-v2-design.md`. A strict DSL for agent harness work: Terraform-style `{ }` blocks, action bodies as dot chains (the dot is a reading aid only; no variables, loops, lambdas or user functions), native HTTP verbs, gRPC calls, A2A (calling plus serving an agent card), `RUN`, required descriptions on every tool and input, inferred permissions, and harness hooks for Claude Code.
- Appendix of draft rewrites (14 programs, not parsed, known rule breaks listed at the top): `docs/superpowers/specs/2026-12-21-actum-v2-examples.md`.
- Brainstorm decisions by the user are marked [user]. A syntax subagent drafted it; a grilling subagent reviewed it (4 blockers, all fixed; summary in section 10).
- **6 syntax decisions are pending** (section 11, each written with the recommended default and marked [pending]): multi-branch `when`; `name: type` everywhere; interpolation of a reference plus no-argument steps; hooks without `ALLOW()`, with `REWRITE`, failing closed; strings for field paths and error codes; one A2A action per server.
- Also done after the review: hook JSON checked against the live Claude Code docs (REWRITE = updatedInput with "ask"; fail-closed via `onFailure: "block"`); 4 final-syntax example programs (gRPC, ASK, A2A serving, hooks) at the end of the appendix; a guide draft that fits the whole language in 1,086 words (`docs/superpowers/specs/2026-12-21-actum-v2-guide-draft.md`); a Haiku probe that wrote 2 eval programs from that guide alone, both correct apart from one invented setting default.
- The 14 appendix drafts are converted to final syntax (with the [pending] defaults): 549 lines vs v1's 827 (−34%). Converting found 3 more gaps, now fixed in the doc (row 16 of section 10).
- The user started going through the 6 decisions on 2026-12-21: questions 1-3 (multi-branch `when`, colons everywhere, interpolation with no-argument steps) APPROVED with the recommended defaults; the doc marks them [user]. Questions 4 (hooks: no ALLOW, REWRITE, fail closed) and 5 (strings for paths and codes) APPROVED. Question 6 (one A2A action per server) APPROVED; an LLM router is on the later list. A second grilling pass found 17 more issues, all fixed (section 10 row 17). The user approved the doc on 2026-12-21; it is committed on branch v2-design (not pushed).
- None of the three spec files is committed. `examples/todo.act` (a v1 example written 2026-12-21; passes check and 3 tests) is also uncommitted.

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

0. **v2 (current focus):** the user answers the 6 pending decisions in section 11 of the v2 design doc and approves it. Then update the doc, commit both spec files by path, and write the implementation plan with the `superpowers:writing-plans` skill. Before building: check the Claude Code hook JSON against the live hooks docs (design 5.13). Do not implement anything before the plan is approved.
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

Prompt: "Continue Actum v2. Read actum/HANDOFF.md first, then docs/superpowers/specs/2026-12-21-actum-v2-design.md (sections 1, 5, 10 and 11) and skim the appendix 2026-12-21-actum-v2-examples.md and the guide draft. Ask me whichever of the 6 pending decisions are still unanswered (see Status) in section 11 in plain words, one flat numbered list, each with its recommended default, and 'say defaults to accept all'. Update the doc with my answers, show me what changed, and after my approval commit the two spec files by explicit path and write the implementation plan with superpowers:writing-plans. Do not implement or push anything. Follow 'Rules from the user'."
