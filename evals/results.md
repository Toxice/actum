# Ostio v2.1 Tier 2 A/B eval (`let` + `{expr}` interpolation, 2026-12-27)

Branch `exp/ostio-v2.1-tier2-let-interp` (cut from `feat/ostio-v2.1-syntax`). Identical setup: 2 × 5 = 10 fresh Haiku agents given only `ostio guide` (1,490 words) and one task prompt from `evals/tasks.md`. Programs: `evals/out/v2.1-tier2-run1/` and `evals/out/v2.1-tier2-run2/`.

### Run 1 (`evals/out/v2.1-tier2-run1/`)

| Task | First try `ostio check` | First try `ostio test` | Must-include list |
|---|---|---|---|
| 1 Helpdesk tickets | ok (2 `missing_secret` warnings) | 2 passed | all 8 met |
| 2 Document converter | **1 error** (note 1) | fail (same error) | unrelated parse error on `output = int "..."` |
| 3 Price watcher | ok | 4 passed | all 7 met (used `when { }`, `.last(48)`, `mock NOW`, `mock setting`) |
| 4 Receipt extractor | ok | 2 passed | all 6 met (used `when { }`, `.merchant`, `.total`) |
| 5 Repo assistant | ok | 5 passed | all 6 met |

### Run 2 (`evals/out/v2.1-tier2-run2/`)

| Task | First try `ostio check` | First try `ostio test` | Must-include list |
|---|---|---|---|
| 1 Helpdesk tickets | ok (2 `missing_secret` warnings) | 2 passed | all 8 met |
| 2 Document converter | ok | 5 passed | all 7 met (used `let full = "docs/{input.path}"` + `r"..."`) |
| 3 Price watcher | ok | 5 passed | all 7 met (used `.price`, `.last(48)`, `mock NOW`, `mock setting`) |
| 4 Receipt extractor | ok | 2 passed | all 6 met (used `.total`, `.currency`) |
| 5 Repo assistant | ok | 4 passed | all 6 met |

**Side-by-side A/B summary (2 × 5 = 10 runs each):**
- **Tier 1 alone** (`1,477` words): **9/10 `check`**, **9/10 `test`** (Run 1: 4/5, Run 2: 5/5).
- **Tier 1 + Tier 2** (`1,490` words): **9/10 `check`**, **9/10 `test`** (Run 1: 4/5, Run 2: 5/5), with **9/9 passing programs meeting 100% of must-include items** and zero `let`/`{expr}` syntax errors.
- **Adoption observation:** Having both `let` and `.as()` did **not** hurt Haiku consistency (matched 9/10 `check` and 9/10 `test`). Haiku used `let` in 1/10 programs (`v2.1-tier2-run2/2.act`) cleanly without errors, and `{expr}` in 0/10 (since tasks mostly needed plain `{var}` interpolations).

Notes:
1. Run 1 Task 2 wrote `output = int "Number of words in the file"` (description strings only belong inside `output { ... }`, not after `output = Type`) and `mock RUN "pandoc" = fails "run_failed"` (extra `=`). Neither error involved Tier 2 constructs.

---

# Ostio v2.1 writability eval, runs 1–2 (2026-12-27)

Branch `feat/ostio-v2.1-syntax`. Same setup and tasks as v2 below: 2 × 5 = 10 fresh Haiku agents (`claude -p --model haiku --tools "" --no-session-persistence`, run from an empty directory), each given only the output of `ostio guide` (1,477 words) and one task prompt from `evals/tasks.md` (not the "Must include" list). Programs: `evals/out/v2.1-run1/` and `evals/out/v2.1-run2/`.

### Run 1 (`evals/out/v2.1-run1/`)

| Task | First try `ostio check` | First try `ostio test` | Must-include list |
|---|---|---|---|
| 1 Helpdesk tickets | ok (2 `missing_secret` warnings) | 2 passed | met (note 1) |
| 2 Document converter | ok | 6 passed | all 7 met (used `.as(text)`, `when { }`, `r"..."`) |
| 3 Price watcher | ok | 5 passed | minor miss: invented `WATCH_SKU` default instead of `mock setting` |
| 4 Receipt extractor | ok | 2 passed | all 6 met (used `when { ... else => r }`, `.merchant`, `.total`) |
| 5 Repo assistant | **1 error** (note 2) | fail (same error) | all 6 met once `input.paths` fixed |

### Run 2 (`evals/out/v2.1-run2/`)

| Task | First try `ostio check` | First try `ostio test` | Must-include list |
|---|---|---|---|
| 1 Helpdesk tickets | ok (2 `missing_secret` warnings) | 2 passed | all 8 met (used `.status`) |
| 2 Document converter | ok | 5 passed | all 7 met (used 3-arm `when { ... }`) |
| 3 Price watcher | ok | 5 passed | all 7 met (used `.price`, `.last(48)`, `mock NOW`, `mock setting`) |
| 4 Receipt extractor | ok | 2 passed | all 6 met (used `.total`) |
| 5 Repo assistant | ok | 4 passed | all 6 met |

**Combined across 2 × 5 = 10 fresh Haiku runs:**
- **First-try `ostio check`: 9 / 10** (Run 1: 4/5, Run 2: 5/5) — meets ≥ 9/10 gate.
- **First-try `ostio test`: 9 / 10** (Run 1: 4/5, Run 2: 5/5) — beats v2's 8/10 and meets ≥ 9/10 gate.
- **v2.1 adoption:** Haiku spontaneously used uniform `.field` access (8/10 programs), block `when { cond => expr }` (3/10 programs), raw string regexes `r"..."` (Task 2 Run 1), `.as(text)` (Task 2 Run 1 — the exact construct that caused v2 Run 1's only check failure), and `.last(48)` (both Task 3 runs) with zero syntax errors.

Notes:
1. Run 1 Task 1 routed `webhook "/form"` through a wrapper action `form_ticket` that calls `create_ticket(...)` instead of pointing directly at `create_ticket`.
2. Run 1 Task 5 wrote `paths.map(...)` instead of `input.paths.map(...)` on line 43 (`unknown_name`, fix: `name a value with .as(paths)`).

---

# Ostio v2 writability eval, run 2 (2026-12-22)

Same setup and tasks as run 1 below, with 5 new Haiku agents and a changed guide (61ef7bb, 1,488 words: step names are taken, what `retry(n)` means, how a folder is written in `allow`, gRPC built). Programs: evals/out/v2-run2/.

| Task | First try `ostio check` | First try `ostio test` | Must-include list |
|---|---|---|---|
| 1 Helpdesk tickets | ok (2 missing_secret warnings) | 2 passed | all met |
| 2 Document converter | ok | **3 passed, 1 failed** (note 1) | all met |
| 3 Price watcher | ok | **3 passed, 2 failed** (note 2) | `mock NOW` missing |
| 4 Receipt extractor | ok | 2 passed | all met |
| 5 Repo assistant | ok | 3 passed | all met |

**`check` on the first try: 5 of 5, the same as v1** (run 1: 4 of 5). **All tests green on the first try: 3 of 5** (run 1 and v1: 5 of 5). No second try was made. Both runs count: over the two, 9 of 10 programs passed `check` and 8 of 10 passed their own tests on the first try.

Notes:
1. `word_count` calls `READ(input.path)` with no `allow { read = [...] }`. The path is only known at run time, so the call is always refused, but `check` said ok. A checker gap: it now has to report this.
2. Two tests did not mock `NOW`. The error names the exact line to add. The guide did not say that `NOW` and `UUID` need a mock like any other step.

---

# Ostio v2 writability eval (2026-12-22)

Branch v2-build at 53c1d1d. Setup as for v1: 5 fresh Haiku agents, each given only the output of `ostio guide` (1,496 words) and one task text from evals/tasks.md, not the "Must include" list. They ran no commands. The lists were rewritten for v2 before the run. Programs: evals/out/v2/. Graded by Opus.

| Task | First try `ostio check` | Second try | `ostio test` | Must-include list | Result |
|---|---|---|---|---|---|
| 1 Helpdesk tickets | ok (2 missing_secret warnings) | - | 2 passed | all met | pass |
| 2 Document converter | **2 errors** | ok | 4 passed | met, except an unneeded `allow` (note 1) | pass on the second try |
| 3 Price watcher | ok | - | 3 passed | all met | pass |
| 4 Receipt extractor | ok | - | 2 passed | all met | pass |
| 5 Repo assistant | ok | - | 3 passed | all met | pass |

**First try: 4 of 5. Second try: 5 of 5.** Both meet the bar (4 of 5, then 5 of 5). v1 had 5 of 5 on the first try, so v2 is one program worse, and design section 8 item 5 sends that to the user. Five programs is a small sample: one failure either way is within chance.

Notes:
1. Task 2 named a value `.as(text)`, but `text` is a step. The guide did not say that step names are taken. It also added `allow { read = ["docs/*"] }`, which was not needed and is not how a folder is written.
2. Things the agents said they were unsure about that the guide did not answer: whether `retry(3)` means 3 more tries, whether it retries only temporary failures, and how a folder is written in `allow`.

---

# Ostio v1 release checks (2026-12-20)

Branch feat/ostio-v1. Windows 11 dev machine; Go 1.27.

## 1. Build (`scripts/build.sh`)

`CGO_ENABLED=0`, `./cmd/ostio`, into `dist/` (ignored by git):

| File | Target | Size |
|---|---|---|
| dist/ostio.exe | windows/amd64 | 16.1 MB |
| dist/ostio-linux | linux/amd64 | 15.9 MB |
| dist/ostio-darwin-arm64 | darwin/arm64 | 15.2 MB |

`ostio-linux` is the name `ostio deploy` looks for next to the .act file (internal/deploy); copy dist/ostio-linux next to your .act file to use the local-binary Dockerfile. The darwin binary was cross-compiled only, never run.

## 2. Start-up time (`ostio version`, spec §8.8 target < 20 ms)

**Windows** (`dist/ostio.exe`): 20 runs, each timed with a .NET `Process.Start` / `ReadToEnd` / `WaitForExit` stopwatch (PowerShell 5.1), stdout redirected.

- Median **41.6 ms** (min 40.1, max 48.4). Above 20 ms on this machine.
- Baseline, same machine and method: `whoami.exe` (a small system exe) median 49.5 ms. A small system exe is already above 20 ms, so the cost is bounded by Windows process creation, not Ostio start-up. Antivirus scanning of the new 16 MB binary may add to it (a guess, not measured). No code was tuned.
- A first attempt with `Start-Process -Wait` measured about 1,018 ms per run; that is PowerShell cmdlet overhead, not the binary, and was discarded.

**Linux** (`dist/ostio-linux`, WSL2 Ubuntu-24.04): 20 runs of `version`, each timed with `date +%s%N` before and after, binary copied to WSL `/tmp` (copy deleted afterwards).

- Median **3.7 ms** (min 3.0, max 6.5). Baseline `/bin/true`, same method: median 1.5 ms (min 1.3, max 2.3).
- Spec §8.8 (< 20 ms) is **met on Linux**; on Windows it is bounded by process creation.

## 3. Haiku writability eval (spec §8.6)

Run by the controller. Tasks are in evals/tasks.md; the programs are in evals/out/1.act … 5.act.

Setup: 5 fresh Haiku subagents, each given only the output of `ostio guide` (1,492 words) and one task's quoted text from evals/tasks.md (not the "Must include" list). They ran no commands. Programs: evals/out/1.act … 5.act.

| Task | First try `ostio check` | `ostio test` | Must-include list | Result |
|---|---|---|---|---|
| 1 Helpdesk tickets | ok (2 missing_secret warnings only) | 2 passed | all 8 met | pass |
| 2 Document converter | ok | 4 passed | all 7 met (note 1) | pass |
| 3 Price watcher | ok | 6 passed | all 7 met (note 2) | pass |
| 4 Receipt extractor | ok | 2 passed | all 6 met | pass |
| 5 Repo assistant | ok | 3 passed | all 7 met (note 3) | pass |

First try: 5/5 pass `check` (bar ≥ 4/5). Second try: not needed (bar 5/5). Graded by Opus (controller) against each task's must-include list.

Notes:
1. Task 2: `allow read "./docs"` is on `word_count` only; `md_to_html` hands the path to pandoc and does not read the file itself, so no read permission is needed there. It also adds a `docs_path` guard against `..` (extra, fine).
2. Task 3: the "WATCH_SKU unset" test puts its `expect` inside `catch`, so it would pass vacuously if no error were raised — a test-writing weakness, not a language one.
3. Task 5: `summarize_files` has no `allow mcp` because it reaches the server only through the `read_file` action, which has it; the return type is a named `FileLines` record, equivalent to `list<{path: str, lines: int}>`.

Guide changes: none needed.

## 4. MCP check over stdio (spec §8.2, stand-in for `claude mcp add`)

`claude mcp add` was not run (it changes the user's Claude Code config). Instead: `NOTION_KEY=<dummy> dist/ostio.exe serve examples/notes.act` was driven over stdio with newline-delimited JSON-RPC.

- `initialize` → protocol 2025-06-18, serverInfo `notes` 0.1.0, capabilities `tools`.
- `tools/list` → 2 tools: `add_note` (inputSchema title, body required; outputSchema `{id: str}`; readOnlyHint false) and `preview_note` (outputSchema `{line: str}`; readOnlyHint true). The `title` description "Note title" came through.
- `tools/call add_note {title:"a", body:"b"}` → `isError: true`, content is a JSON error record with `code: "http_error"`, message `POST api.notion.com returned 401 ...`, a `fix`, `where: notes.act:11:14`, `retryable: false`, `status: 401`. The call reached the real api.notion.com, which rejected the dummy key. The dummy key value appears nowhere in stdout or stderr (grep count 0); stderr was empty.
- `tools/call preview_note {title:"Hi", body:"there"}` (no network needed) → success, `structuredContent: {"line":"Hi: there"}` plus the same JSON as a text content block, no `isError`. This covers spec §8.2 "returns structured content".
- The server exited cleanly (exit 0) when stdin closed.

In-Claude-Code check (`claude mcp add ostio-notes -- <abs>/dist/ostio.exe serve <abs>/examples/notes.act`) left for the user.

## 5. Linux

WSL2 Ubuntu-24.04 is present and works, but has no Go toolchain. Done instead:

- `dist/ostio-linux version` runs; `ostio test examples/notes.act` → 3 passed; `ostio check` works.
- Every package's tests were cross-compiled with `GOOS=linux go test -c` and run in WSL from the package directory: internal/check, deploy, errs, host, lexer, mcpserve, parser, perms, program, serve, testrun, types, value all PASS.
- Not passing in WSL, for a missing `go` binary only: internal/interp (2 tests, `TestRun`, `TestRunSecretEnv`, use `run "go"` as their sample command), the module root and cmd/ostio tests (shell out to `go build`). Linux: these were not run; on Windows they pass.
