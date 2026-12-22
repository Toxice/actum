# Actum: Handoff

Actum is a small programming language that AI agents write and run. Its jobs are MCP servers, automation actions, schedules, webhooks and Code Mode scripts. The interpreter is a single Go binary. This file is written so that any coding agent (Gemini, Claude or another) can pick up the work.

## Status (2026-12-22, end of day)

**Actum v2 is built (all 23 tasks) and reviewed twice. Branch `v2-build` is on GitHub since 2026-12-22, without a pull request (the user asked for none). `main` is still v1. The last CI run on the branch was RED (3 tests); all 3 are fixed locally and not pushed yet, see below.**

- Pushed: up to `8c321ff`. Local only, not pushed: the `actum.exe` icon (`ad4ad64`, from a side chat; the user asked for a commit only), the three CI fixes and this handoff.
- Version 0.2.0. The whole CLI runs v2: check, test, run, types, serve (stdio and HTTP), Code Mode, schedules, webhooks, hooks, gRPC, A2A 1.0 and 0.3, deploy. v1's code is gone from the branch.

### The 3 failures of CI run 51168976327: fixed locally, waiting for a push

Each was reproduced before its fix. No existing test was loosened. A fresh Opus reviewer found no bugs in the diff.

1. **`TestSendMessageOnce` (Linux, data race).** A fault in the test: it read the fake agent's log without its lock. The test now takes the lock.
2. **`TestLimits` (Linux with `-race`, 81 s, limit 30 s).** Not only the race detector: every nested action call copied the list of all its callers, so deep recursion used memory quadratically (about 1.4 GB for `range(2).map(t())`, now 0.1 to 0.5 GB). `call` in `internal/interp/chain.go` now records each action name once. The 30 s limit is unchanged; `TestDeepRecursionMemory` guards the fix.
3. **`TestGRPCStatusAndLimits` (Windows).** A real bug: grpc can notice a passed deadline just before Go's timer ends our context, and the program then got a retryable `grpc_error` instead of `timeout` (about 300 of 9,600 calls in a stress test, 0 of 28,800 after the fix). `grpcError` in `internal/host/grpc.go` now waits for the due timer. `TestGRPCDeadlineBeforeTimer` guards it.

Checked: the full suite on Windows; the full suite with `-race` on Linux (WSL, 4 cores), where `TestLimits` took 5.6 s; `scripts/build.sh` for all three targets, in a copy, so `dist/` here still holds v1. **Only a CI run can show that `TestLimits` fits in 30 s on GitHub's slower machine.**

`-race` in WSL: Ubuntu has gcc but no Go. Cross-build the Go tools from the Windows Go sources (`GOOS=linux go build cmd/go cmd/compile cmd/link cmd/asm cmd/cgo cmd/vet ...`) and run with `-p 1`, `GOMAXPROCS=4` and `GOMEMLIMIT=1500MiB`. Without these limits WSL ran out of memory and crashed.

### What was tested

- **Reviews:** a fresh Opus reviewer (7 findings, all fixed) and Antigravity with Gemini (32 findings: 31 fixed, 1 rejected). The user wants a second vendor in reviews: it found what the first one missed. The controller repeated the main attacks after the fixes; the rest is covered by their own tests only.
- **Evals:** Haiku, guide only. `check` on the first try: 4 of 5, then 5 of 5. Own tests green on the first try: 5 of 5, then 3 of 5. The causes are fixed, not measured again. The user keeps the chain syntax. See `evals/results.md`.
- **Live:** hooks in Claude Code (deny, note, stop, broken file); gRPC over TLS against a public demo; A2A both ways with the official a2a-sdk 1.4.1, both versions.
- **Linux (WSL):** store lock tests and all 13 examples.
- **Not checked:** CONFIRM and REWRITE hooks live (they need a person), macOS (only vetted), Gemini CLI over A2A (Google refuses this login; Antigravity has no A2A).

### Decisions of the user during the build

- An action with no `timeout` gets the larger of 60 s and its written step timeouts. `mock WRITE "path"` needs no value.
- gRPC: `protocompile` is allowed (licence checked), field names stay as in the `.proto` file.
- `header()` with different names and `catch("code", X)` with different codes may repeat on one step. A2A 0.3 is supported next to 1.0.
- Usage credits may be used when the plan limit is reached.
- The two untracked v1 examples were moved to `.superpowers/v1-examples/`.

### Good to know

- **v1 on `main` very likely has a Windows command injection** in `run` with `.bat`/`.cmd` programs such as npm (same code as v2 had; not tried there). Merging v2 closes it.
- Decisions made while building, and small things left open: `docs/v2-rulings.md`.
- Local, gitignored help in `.superpowers/`: `sdd/2026-12-22-actum-v2/progress.md` (the full ledger); `checks/a2a/run.sh` (A2A test: needs `python -m venv v` there and `pip install "a2a-sdk[http-server]" uvicorn`, then `bash run.sh <actum.exe>`); `checks/attacks/` (the reviewers' attacks as programs); `checks/reviews/` (Antigravity's reports).
- `dist/` still holds v1 binaries: run `bash scripts/build.sh` before a deploy.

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
   - `internal/guide/guide.md`: the whole v2 language in under 1,500 words; the source of truth for syntax.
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
| `cmd/actum/` | CLI: check, run, serve, test, types, hook, hooks print, guide, deploy, version |
| `internal/steps` | The one table of every step and option; parser, checker, evaluator and grammar tests read it |
| `internal/lexer`, `parser`, `ast` | Front end |
| `internal/program` | Loading, `use`, inferred permissions, time limits |
| `internal/types`, `check` | Types and the checker (secrets, permissions, retries) |
| `internal/interp`, `value` | Chain evaluator, values, retries, secret scrubbing |
| `internal/host`, `perms` | Outside world (http, run, fs, store, llm, mcp) and `allow` checks |
| `internal/testrun` | `test` blocks and mocks |
| `internal/mcpserve`, `serve` | MCP server (stdio and HTTP), Code Mode, webhooks, schedules |
| `internal/hook`, `a2a` | Claude Code hook JSON; A2A client and card (the A2A server is in `internal/serve/a2a.go`) |
| `internal/deploy` | Dockerfile and Railway setup |
| `internal/guide` | `guide.md` (agent guide) and `full.md` (a copy of v2 design §5) |
| `examples/` | 13 checked and tested programs; the 5 eval solutions are in `evals/expected/` |
| `editors/vscode/` | VS Code syntax highlighting & language configuration extension for `.act` files, with Go grammar tests |
| `evals/` | Agent-writability test: tasks, the 5 programs, results |
| `acceptance_test.go` | End-to-end tests that drive the built binary |
| `docs/superpowers/specs/2026-12-21-actum-v2-design.md` | The approved v2 design, the binding authority (v1's is next to it) |
| `docs/superpowers/plans/2026-12-22-actum-v2.md` | The 23-task v2 build plan |
| `docs/v2-rulings.md` | Every decision made during the v2 build |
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

All enforced by the code and covered by tests:
- Secrets go only to `auth()`, `basic()`, a `header()` value, `env({...})` and the `auth` of an `api` or `mcp` block. Nowhere else.
- `retry(n)` means n more tries, for GET, HEAD, OPTIONS and LLM only. Everything else needs `retry(n, safe)`; HTTP writes then share one `Idempotency-Key`. `ASK` never retries.
- An option may appear once per step, except `header()` with different names and `catch("code", X)` with different codes. `.as()` cannot take the name of a step, option, action or api.
- Conditions must be bool.
- `KV(k)` locks the key only when a `SAVE` of it can follow in the same action or its callees. A wait ends after 5 s.
- A Code Mode script sees only actions and lowercase steps: no effects, scripts, hooks, secrets or settings. 30 s, 1 MB of source, 1 MB result.
- Hooks can only tighten. A failing `before_tool` hook exits 2 (blocks) unless `fail = open`; a `stop` hook never exits 2.
- Permissions are inferred from literals; the final host is checked before every request and redirect.
- `serve --http :8080` binds 127.0.0.1. A non-local host needs `ACTUM_TOKEN`.
- One action call handles at most 1,000,000 items. JSON output is capped at 10 MB.
- If a test run stalls, check whether the PC slept before suspecting the code.

## What is left (pick with the user)

0. **v2 (current focus):** push the three CI fixes when the user agrees, check that CI is green, then the merge decision.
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

"Continue Actum v2 on branch `v2-build` in `C:\Users\Mor\Documents\vscode projects\actum`. Read HANDOFF.md first. The 3 CI failures are fixed in local commits. If they are not pushed yet, ask me, then push and read the CI run (`gh run list --branch v2-build --limit 1`). If a test is red, reproduce it before you change code and never weaken a test. When CI is green, ask me before you merge into `main`. No pull request unless I ask."
