# Actum v1 release checks (2026-12-20)

Branch feat/actum-v1. Windows 11 dev machine; Go 1.27.

## 1. Build (`scripts/build.sh`)

`CGO_ENABLED=0`, `./cmd/actum`, into `dist/` (ignored by git):

| File | Target | Size |
|---|---|---|
| dist/actum.exe | windows/amd64 | 16.1 MB |
| dist/actum-linux | linux/amd64 | 15.9 MB |
| dist/actum-darwin-arm64 | darwin/arm64 | 15.2 MB |

`actum-linux` is the name `actum deploy` copies into the Dockerfile (internal/deploy). The darwin binary was cross-compiled only, never run.

## 2. Start-up time (`actum version`, spec §8.8 target < 20 ms)

Method: 20 runs of `dist/actum.exe version`, each timed with a .NET `Process.Start` / `ReadToEnd` / `WaitForExit` stopwatch (PowerShell 5.1), stdout redirected.

- Median **41.6 ms** (min 40.1, max 48.4). Target missed on this machine.
- Baseline on the same machine, same method: `whoami.exe` median 49.5 ms. A trivial native exe is already above 20 ms, so the cost is Windows process creation (plus antivirus scanning of a new 16 MB binary), not Actum start-up. No code was tuned. The < 20 ms target should be re-measured on Linux or macOS.
- A first attempt with `Start-Process -Wait` measured about 1,018 ms for every run; that is PowerShell cmdlet overhead, not the binary, and was discarded.

## 3. Haiku writability eval (spec §8.6)

Run by the controller; copied from `.superpowers/sdd/2026-12-19-actum-v1/eval/grading.md`. Tasks are in evals/tasks.md; the programs are in evals/out/1.act … 5.act.

Setup: 5 fresh Haiku subagents, each given only the output of `actum guide` (1,492 words) and one task's quoted text from evals/tasks.md (not the "Must include" list). They ran no commands. Programs: evals/out/1.act … 5.act.

| Task | First try `actum check` | `actum test` | Must-include list | Result |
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

`claude mcp add` was not run (it changes the user's Claude Code config). Instead: `NOTION_KEY=<dummy> dist/actum.exe serve examples/notes.act` was driven over stdio with newline-delimited JSON-RPC.

- `initialize` → protocol 2025-06-18, serverInfo `notes` 0.1.0, capabilities `tools`.
- `tools/list` → 2 tools: `add_note` (inputSchema title, body required; outputSchema `{id: str}`; readOnlyHint false) and `preview_note` (outputSchema `{line: str}`; readOnlyHint true). The `title` description "Note title" came through.
- `tools/call add_note {title:"a", body:"b"}` → `isError: true`, content is a JSON error record with `code: "http_error"`, message `POST api.notion.com returned 401 ...`, a `fix`, `where: notes.act:11:14`, `retryable: false`, `status: 401`. The call reached the real api.notion.com, which rejected the dummy key. The dummy key value appears nowhere in stdout or stderr (grep count 0); stderr was empty.
- The server exited cleanly (exit 0) when stdin closed.

In-Claude-Code check (`claude mcp add actum-notes -- <abs>/dist/actum.exe serve <abs>/examples/notes.act`) left for the user.

## 5. Linux

WSL2 Ubuntu-24.04 is present and works, but has no Go toolchain. Done instead:

- `dist/actum-linux version` runs; `actum test examples/notes.act` → 3 passed; `actum check` works.
- Every package's tests were cross-compiled with `GOOS=linux go test -c` and run in WSL from the package directory: internal/check, deploy, errs, host, lexer, mcpserve, parser, perms, program, serve, testrun, types, value all PASS.
- Not passing in WSL, for a missing `go` binary only: internal/interp (2 tests, `TestRun`, `TestRunSecretEnv`, use `run "go"` as their sample command), the module root and cmd/actum tests (shell out to `go build`). Linux: these were not run; on Windows they pass.
