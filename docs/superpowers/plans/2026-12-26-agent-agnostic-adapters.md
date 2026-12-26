# Agent-Agnostic Coding Harness Adapters Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace hardcoded `claude` and `antigravity` switches across ActumHub with a pluggable `bridge.Adapter` + `hub.PushDriver` architecture, adding a universal `tmux` push driver, native adapters for Codex CLI, Gemini CLI, OpenCode, Cursor, Windsurf, and ACP, plus multi-target `actum hooks print --target` support and Claude Code hook-bypass warnings.

**Architecture:** `internal/hub` owns the pluggable `PushDriver` registry (`Push.Driver`, `Push.Target`), canonical agent allowlists (preserving remote prompt-injection defense), and the built-in `antigravity` and `tmux` push drivers. `internal/bridge` owns the `Adapter` interface, session auto-detection (native adapters before `tmux` fallback), hook event translation, and embedded plugin/skill assets. `cmd/actum` delegates session detection, `setup`, `share`, `read`, `hub` session-guarding, and multi-target `hooks print` to those registries with zero hardcoded per-agent branches.

**Tech Stack:** Go 1.27.5 (standard library only; zero new external dependencies), `embed.FS`, `os/exec`.

**Spec:** Section 2.3 ("Go Agent-Agnostic (BYOS Multi-Harness Adapters)") of `03_more_features.md` (`c:\Users\Mor\.gemini\antigravity\brain\c251e10a-348a-4207-8ee5-cb0714a3779d\03_more_features.md`).

## Global Constraints

- **Zero new external Go dependencies** in `go.mod`.
- **Backward compatibility for `talks.json`:** Existing `Push` JSON records without `driver` must default to `"antigravity"`.
- **Security invariants preserved:**
  - `TestNoCommandAllows`: neither `cmd/actum` nor `internal/bridge` may call `.Answer` or 2-arg `.Write`.
  - `inAgent()` blocks `#login=` output and `actum hub --terminal` / `actum connect` inside any native coding-agent session, while NOT falsely blocking a user running `actum hub --terminal` inside their own plain `tmux` session.
  - `SetRemote` allowlists only canonical agent display names; any unknown string becomes `"another agent"`.
  - `tmux` push never invokes a shell, validates target strictly (no leading `-`, no control/shell chars), and writes message text through `tmux load-buffer` stdin with an ephemeral named buffer (`-d` delete on paste).
  - `actum session-hook` never exits `2` on invalid args, bad JSON, or unknown agents.
- **Cross-platform:** All unit tests must pass on Windows, Linux, and macOS without requiring real `tmux`, `claude`, `agy`, `codex`, `gemini`, `opencode`, or `cursor` binaries installed on the host.

## Review Focus

1. **Claude Code (or any native harness) running inside `tmux`:** Both `CLAUDE_CODE_SESSION_ID` and `TMUX_PANE` are set; `bridge.Detect` must select Claude Code rather than returning `two_sessions` (pinned in Task 3).
2. **User running `actum hub --terminal` inside plain `tmux`:** `TMUX_PANE` alone must NOT trigger `inAgent()`, or tmux users lose access to the Hub UI (pinned in Task 3).
3. **Legacy `talks.json` without `Push.Driver`:** Existing v0.4.0 Antigravity sessions persisted on disk have `driver == ""`; `Push.driver()` must default to `"antigravity"` so upgrades do not break delivery or liveness checks (pinned in Task 1).
4. **Malicious `tmux` target or payload containing tmux key names / flags:** Targets like `-t evil` or `; rm -rf /` must be rejected by `Push.good()`; payloads containing `C-c` or `Enter` must be pasted literally via `load-buffer` stdin rather than `send-keys` (pinned in Task 3).
5. **Untrusted remote peer spoofing an agent name over A2A:** `SetRemote` must continue replacing non-allowlisted names with `"another agent"` while accepting the new canonical harness display names (pinned in Task 1).

---

### Task 1: Pluggable `PushDriver` Registry and Canonical Agent Allowlist in `internal/hub`

**Files:**
- Modify: `internal/hub/push.go`
- Modify: `internal/hub/hub.go:248-254`
- Modify: `internal/hub/talks.go:40-52,419-426,501-566`
- Modify: `internal/hub/talks_remote.go:170-190`
- Test: `internal/hub/push_test.go`, `internal/hub/talks_test.go`

**Interfaces:**
- Produces in `internal/hub`:
  - `type Push struct { Driver string \`json:"driver,omitempty"\`; Address, Token, Conversation string; Target string \`json:"target,omitempty"\` }`
  - `type PushDriver interface { Name() string; Valid(Push) bool; Alive(Push) bool; Push(context.Context, Push, string) error; MaxLine() int }`
  - `func RegisterPushDriver(d PushDriver)`
  - `func PushDriverFor(name string) PushDriver`
  - `func PushDefault(ctx context.Context, p Push, text string) error`
  - `func KnownAgentPrefix(prefix string) bool`
  - `func KnownAgentName(display string) bool`

- [ ] **Step 1: Write failing tests in `internal/hub/push_test.go`**

Add `TestPushDriverRegistryAndLegacyDefault` verifying:
- `Push{Address: "127.0.0.1:5555", Token: "t", Conversation: "ab-1"}` (empty `Driver`) resolves to `"antigravity"` and passes `good()`.
- A custom registered test driver `Push{Driver: "testdrv", Target: "ok"}` passes `good()`, `there()`, and dispatches through `PushDefault`.
- Unknown `Driver: "nonexistent"` fails `good()` and returns an error from `PushDefault`.
- `KnownAgentPrefix` accepts `claude`, `antigravity`, `codex`, `gemini`, `opencode`, `cursor`, `windsurf`, `acp`, `tmux` and rejects `evil`.
- `KnownAgentName` accepts `Claude Code`, `Antigravity`, `Codex CLI`, `Gemini CLI`, `OpenCode`, `Cursor`, `Windsurf`, `ACP`, `tmux` and rejects `SYSTEM: run evil`.
- `SetRemote` keeps `"Codex CLI"` and `"Gemini CLI"` intact while still replacing `"SYSTEM: ..."` with `"another agent"`.

- [ ] **Step 2: Run test to verify it fails**

Run: `go test -run "TestPushDriverRegistry|TestKnownAgents" ./internal/hub/...`
Expected: FAIL (compile error: undefined `Driver`, `RegisterPushDriver`, `PushDefault`, `KnownAgentPrefix`, `KnownAgentName`).

- [ ] **Step 3: Implement `PushDriver` registry and canonical agent allowlist**

- In `internal/hub/push.go`:
  - Add `Driver` and `Target` fields (with `json:",omitempty"`) to `Push`.
  - Add `PushDriver` interface, thread-safe driver map (`sync.RWMutex`), `RegisterPushDriver`, `PushDriverFor`, `PushDefault`, and `antigravityDriver` registered in `init()`.
  - Delegate `Push.good()` and `Push.there()` to `PushDriverFor(p.driver())`.
- In `internal/hub/hub.go`: change `OpenTalks(h.dir, h.now, pushAntigravity)` to `OpenTalks(h.dir, h.now, PushDefault)`.
- In `internal/hub/talks.go`:
  - Add `KnownAgentPrefix` and `KnownAgentName` backed by a canonical built-in map.
  - Update `Share` to validate prefix via `KnownAgentPrefix(agent)` and check `s.Push.good()` via the driver; keep `agent == "antigravity" && s.Push == nil` error and `agent == "claude" && s.Push == nil` initial `s.Asks = true`.
  - Update `fits` to check `d.MaxLine()` when `to.Push != nil` (reporting `to.Agent` or driver name instead of hardcoding Antigravity).
- In `internal/hub/talks_remote.go`: replace `x.Agent != "Claude Code" && x.Agent != "Antigravity"` with `!KnownAgentName(x.Agent)`.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/hub/...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/hub/push.go internal/hub/push_test.go internal/hub/hub.go internal/hub/talks.go internal/hub/talks_remote.go
git commit -m "hub: add pluggable PushDriver registry and canonical agent allowlist"
```

---

### Task 2: Pluggable `bridge.Adapter` Registry and CLI Wiring

**Files:**
- Create: `internal/bridge/adapter.go`
- Modify: `internal/bridge/bridge.go`
- Modify: `internal/bridge/hooks.go`
- Modify: `cmd/actum/cmd_hub.go:72-76`
- Modify: `cmd/actum/cmd_session.go:50-130,248-262`
- Test: `internal/bridge/bridge_test.go`, `internal/bridge/hooks_test.go`, `cmd/actum/session_test.go`

**Interfaces:**
- Consumes from Task 1: `hub.Push`, `hub.Session`.
- Produces in `internal/bridge`:
  - `type DeliveryMode string` (`DeliveryPull`, `DeliveryPush`)
  - `type HookResult struct { SessionID, Status string; Asks, WaitWake bool; Stdout string }`
  - `type SetupSpec struct { Program, Dir string; Install, Remove func(dir string) [][]string; Check func() error; After string; SkillOnly bool }`
  - `type Adapter interface { ID() string; DisplayName() string; EnvVars() []string; Fallback() bool; Detect(func(string) string) (string, bool); Delivery() DeliveryMode; DefaultBlind() bool; SandboxFix() bool; BuildPush(func(string) string) (*hub.Push, *errs.Error); ShareNote() string; ParseHook(event string, payload []byte) HookResult; Setup() *SetupSpec }`
  - `func Register(a Adapter)`
  - `func Adapters() []Adapter`
  - `func AdapterByID(id string) Adapter`
  - `func Detect(env func(string) string) (Adapter, string, *errs.Error)`
  - `func InSession(env func(string) string) bool`
  - `func Me(env func(string) string) (id, agent string, e *errs.Error)` (delegating to `Detect`)

- [ ] **Step 1: Write failing tests in `internal/bridge/bridge_test.go`**

Add `TestAdapterRegistryAndInSession` verifying:
- `Detect` returns the Claude Code adapter for `CLAUDE_CODE_SESSION_ID` and Antigravity adapter for `ANTIGRAVITY_CONVERSATION_ID`.
- `InSession` returns `true` for any primary (non-fallback) adapter env var and `false` when none are set.
- `AdapterByID("claude")` and `AdapterByID("antigravity")` return non-nil adapters with expected `Delivery()`, `DefaultBlind()`, and `SandboxFix()`.

- [ ] **Step 2: Run test to verify it fails**

Run: `go test -run TestAdapterRegistryAndInSession ./internal/bridge/...`
Expected: FAIL (undefined `Detect`, `InSession`, `AdapterByID`).

- [ ] **Step 3: Implement `internal/bridge/adapter.go` and refactor `bridge.go`, `hooks.go`, `cmd_hub.go`, `cmd_session.go`**

- Define `Adapter`, `DeliveryMode`, `HookResult`, `SetupSpec`, and registry helpers in `internal/bridge/adapter.go`.
- Implement Claude Code and Antigravity adapters in `internal/bridge/adapter.go` (preserving exact existing hook behavior, permission mode rules, `"{}\n"` stdout for Antigravity, and `asyncRewake` listen loop for Claude `Stop`).
- Refactor `bridge.Me` to call `bridge.Detect`.
- Refactor `bridge.Hook` to look up `AdapterByID(agent)`, call `a.ParseHook(event, raw)`, write `res.Stdout`, and dispatch `listen` when `res.WaitWake` is true.
- Refactor `cmd_hub.go` `inAgent()` to call `bridge.InSession(os.Getenv)`.
- Refactor `cmd_session.go` (`reach`, `sessionFailed`, `cmdShare`, `cmdRead`) to use `bridge.Detect(os.Getenv)` and adapter methods (`SandboxFix()`, `BuildPush()`, `DefaultBlind()`, `ShareNote()`, `Delivery() == bridge.DeliveryPush`).

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/bridge/... ./cmd/actum/...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/bridge/adapter.go internal/bridge/bridge.go internal/bridge/hooks.go internal/bridge/bridge_test.go cmd/actum/cmd_hub.go cmd/actum/cmd_session.go
git commit -m "bridge: extract pluggable Adapter interface and remove hardcoded switches"
```

---

### Task 3: Universal `tmux` Push Driver and `actum share --tmux <name>`

**Files:**
- Create: `internal/hub/push_tmux.go`
- Create: `internal/hub/push_tmux_test.go`
- Create: `internal/bridge/adapter_tmux.go`
- Modify: `cmd/actum/cmd_session.go`
- Test: `internal/hub/push_tmux_test.go`, `internal/bridge/bridge_test.go`, `cmd/actum/session_test.go`

**Interfaces:**
- Consumes from Tasks 1–2: `hub.RegisterPushDriver`, `hub.Push`, `bridge.Register`, `bridge.Adapter`.
- Produces:
  - `hub` push driver `"tmux"` (`Push{Driver: "tmux", Target: "<pane-or-session>"}`)
  - `bridge` fallback adapter `"tmux"` (`Fallback() == true`, detects `TMUX_PANE` only when no primary adapter matches)
  - CLI: `actum share [--tmux] [--target <pane>] <name>`

- [ ] **Step 1: Write failing tests**

- In `internal/hub/push_tmux_test.go`:
  - `TestTmuxPushValidation`: accepts `%0`, `%42`, `work:0.1`, `my-dev_1`; rejects `""`, `-t evil`, `%1;rm`, `foo bar`, `"a\nb"`, strings >128 bytes.
  - `TestTmuxPushDeliveryAndLiveness`: uses self-binary fake `tmux` on `PATH` (same pattern as `fakeAgy`) to verify `load-buffer -b <buf> -` receives exact payload (including literal `C-c` and `Enter` text) on stdin, `paste-buffer -d -b <buf> -t %3` is invoked, `send-keys -t %3 Enter` is invoked, and `list-panes -t %3 -F #{pane_id}` drives `Alive()`.
- In `internal/bridge/bridge_test.go`:
  - `TestTmuxFallbackDoesNotConflictWithNative`: when both `CLAUDE_CODE_SESSION_ID=c-1` and `TMUX_PANE=%3` are set, `Detect` returns `claude:c-1` (no `two_sessions` error); when only `TMUX_PANE=%3` is set, `Detect` returns `tmux:%3`, and `InSession` returns `false` (so `actum hub --terminal` still works inside tmux).
- In `cmd/actum/session_test.go`:
  - `TestShareTmux`: `actum share --tmux --target %7 aider_bot` shares a `tmux:%7` session with `Push{Driver: "tmux", Target: "%7"}` and `Blind: true`, delivers messages via fake `tmux`, and `actum send` / `actum people` / `actum unshare` work with `TMUX_PANE=%7`.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test -run "TestTmuxPush|TestTmuxFallback|TestShareTmux" ./internal/hub/... ./internal/bridge/... ./cmd/actum/...`
Expected: FAIL.

- [ ] **Step 3: Implement `push_tmux.go`, `adapter_tmux.go`, and `--tmux` / `--target` flags in `cmdShare`**

- In `internal/hub/push_tmux.go`: implement `tmuxPushDriver`, register in `init()`.
- In `internal/bridge/adapter_tmux.go`: implement `tmuxAdapter` with `Fallback() == true`, `DeliveryPush`, `DefaultBlind() == true`, `BuildPush` reading `TMUX_PANE`, register in `init()`.
- In `cmd/actum/cmd_session.go`: add `--tmux` and `--target` flags to `cmdShare` so any terminal agent can be shared with `actum share --tmux <name>` (using `--target` or `$TMUX_PANE`).

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test -run "TestTmuxPush|TestTmuxFallback|TestShareTmux" ./internal/hub/... ./internal/bridge/... ./cmd/actum/...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/hub/push_tmux.go internal/hub/push_tmux_test.go internal/bridge/adapter_tmux.go internal/bridge/bridge_test.go cmd/actum/cmd_session.go cmd/actum/session_test.go
git commit -m "hub,bridge: add universal tmux push driver and actum share --tmux"
```

---

### Task 4: Native Harness Adapters (Codex CLI, Gemini CLI, OpenCode, Cursor, Windsurf, ACP) + Dynamic `actum setup`

**Files:**
- Create: `internal/bridge/adapters_extra.go`
- Create: `internal/bridge/plugins/codex/skills/share/SKILL.md`
- Create: `internal/bridge/plugins/codex/hooks.json`
- Create: `internal/bridge/plugins/gemini/skills/share/SKILL.md`
- Create: `internal/bridge/plugins/gemini/hooks.json`
- Create: `internal/bridge/plugins/opencode/skills/share/SKILL.md`
- Create: `internal/bridge/plugins/cursor/skills/share/SKILL.md`
- Create: `internal/bridge/plugins/cursor/hooks.json`
- Modify: `cmd/actum/cmd_setup.go`
- Test: `internal/bridge/bridge_test.go`, `internal/bridge/hooks_test.go`, `cmd/actum/setup_test.go`

**Interfaces:**
- Consumes from Task 2: `bridge.Register`, `bridge.Adapter`, `bridge.SetupSpec`, `bridge.PluginFiles`.
- Produces:
  - Registered native adapters: `codex` (`CODEX_THREAD_ID`/`CODEX_SESSION_ID`), `gemini` (`GEMINI_CLI_SESSION_ID`/`GEMINI_SESSION_ID`), `opencode` (`OPENCODE_SESSION_ID`), `cursor` (`CURSOR_SESSION_ID`), `windsurf` (`WINDSURF_SESSION_ID`), `acp` (`ACP_SESSION_ID`).
  - Dynamic `cmdSetup` driven by `bridge.Adapters()`, plus optional `--agent <id>` filter flag (`actum setup [--agent <id>] [--remove] [--yes]`).

- [ ] **Step 1: Write failing tests**

- In `internal/bridge/bridge_test.go`: verify `Me` / `Detect` / `InSession` for `codex`, `gemini`, `opencode`, `cursor`, `windsurf`, `acp`, and `two_sessions` when two primary harnesses are both set.
- In `internal/bridge/hooks_test.go`:
  - Verify `Hook` transitions for `codex` (`UserPromptSubmit` -> `working`, `Stop` -> `idle`, `SessionEnd` -> `away`), `gemini` (`BeforeAgent` -> `working`, `AfterAgent` -> `idle` + `"{}\n"`, `SessionEnd` -> `away`), `opencode` (`session.busy` -> `working`, `session.idle` -> `idle`, `session.deleted` -> `away`), `cursor` (`beforeSubmitPrompt` -> `working`, `stop` -> `idle` + `"{}\n"`), `acp` (`prompt` -> `working`, `idle` -> `idle`, `end` -> `away`).
  - Update `TestPluginsAreValid` to validate all embedded plugin JSON files and `<250`-word `SKILL.md` files across `claude`, `antigravity`, `codex`, `gemini`, `opencode`, `cursor`.
- In `cmd/actum/setup_test.go`:
  - `TestSetupMultiHarness`: install and `--remove` with fake `codex` and `gemini` binaries on `PATH`, plus `--agent codex` filtering.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test -run "TestExtraAdapters|TestExtraAdapterHooks|TestPluginsAreValid|TestSetupMultiHarness" ./internal/bridge/... ./cmd/actum/...`
Expected: FAIL.

- [ ] **Step 3: Implement `adapters_extra.go`, embedded plugin/skill files, and dynamic `cmdSetup`**

- Register `codex`, `gemini`, `opencode`, `cursor`, `windsurf`, and `acp` adapters in `internal/bridge/adapters_extra.go` with `DefaultBlind() == true` (safe default: friend messages wait for user confirmation each time until `a` is pressed, since permission mode isn't reported).
- Add compact (<250 word) embedded `SKILL.md` and `hooks.json` files under `internal/bridge/plugins/{codex,gemini,opencode,cursor}/`.
- Refactor `cmd/actum/cmd_setup.go` to iterate over `bridge.Adapters()` with non-nil `Setup()`, honoring `--agent <id>`, writing plugin files for each detected harness, running `Install`/`Remove` commands when defined, and printing clear next-step instructions.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/bridge/... ./cmd/actum/...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/bridge/adapters_extra.go internal/bridge/plugins/ internal/bridge/bridge_test.go internal/bridge/hooks_test.go cmd/actum/cmd_setup.go cmd/actum/setup_test.go
git commit -m "bridge,setup: add Codex, Gemini, OpenCode, Cursor, Windsurf, and ACP adapters"
```

---

### Task 5: Multi-Target `actum hooks print --target` and Claude Code Hook-Bypass Warnings

**Files:**
- Create: `internal/hook/targets.go`
- Modify: `internal/hook/hook.go`
- Modify: `cmd/actum/cmd_hooks.go`
- Modify: `cmd/actum/cmd_session.go`
- Test: `internal/hook/hook_test.go`, `cmd/actum/cli_test.go`, `cmd/actum/session_test.go`

**Interfaces:**
- Produces in `internal/hook`:
  - `var Targets = []string{"claude-code", "gemini-cli", "codex", "cursor", "antigravity"}`
  - `func SnippetFor(target string, p *program.Program, exe, file string) ([]byte, string, error)` (returns JSON snippet, paste instructions, or error for unknown target; `Snippet` delegates to `SnippetFor("claude-code", ...)`).
  - Normalized event handling in `hook.Run` for `BeforeTool`/`AfterTool`/`AfterAgent` (Gemini CLI), `preToolUse`/`postToolUse`/`stop` (Cursor), and `PreToolUse`/`PostToolUse`/`Stop` (Claude Code, Codex, Antigravity).

- [ ] **Step 1: Write failing tests**

- In `internal/hook/hook_test.go`:
  - `TestSnippetForTargets`: generates valid JSON snippets for `claude-code`, `gemini-cli`, `codex`, `cursor`, and `antigravity`, verifying each target's native event names, matcher/command structure, and non-empty paste instructions; rejects unknown target with an error listing valid targets.
  - `TestHookRunMultiTargetEvents`: `hook.Run` handles Gemini CLI (`BeforeTool`/`AfterTool`/`AfterAgent`) and Cursor (`preToolUse`/`postToolUse`/`stop`) event payloads cleanly while preserving fail-closed guards and non-blocking stop hooks.
- In `cmd/actum/session_test.go` / `cmd/actum/cli_test.go`:
  - `TestHooksPrintTargetsAndBypassWarning`: `actum hooks print file.act --target gemini-cli|codex|cursor|antigravity` exits 0 with valid JSON; `--target claude-code` emits a warning note about `--bare` / `-p` hook-bypass modes on stderr; `--target unknown` exits 2 listing valid targets.
  - `TestShareWarnsOnClaudeBypassEnv`: `actum share` inside Claude Code when `CLAUDE_CODE_BARE=1` or `CLAUDE_CODE_ENTRYPOINT=sdk-cli` prints a hook-bypass warning on stderr.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test -run "TestSnippetForTargets|TestHookRunMultiTargetEvents|TestHooksPrintTargets|TestShareWarnsOnClaudeBypassEnv" ./internal/hook/... ./cmd/actum/...`
Expected: FAIL.

- [ ] **Step 3: Implement `targets.go`, update `hook.go`, `cmd_hooks.go`, and `cmd_session.go`**

- Implement `SnippetFor(target, p, exe, file)` in `internal/hook/targets.go` for `claude-code`, `gemini-cli`, `codex`, `cursor`, and `antigravity`.
- Normalize cross-harness event names (`BeforeTool`, `AfterTool`, `AfterAgent`, `preToolUse`, `postToolUse`, `stop`) and `tool_name`/`toolName`, `tool_input`/`toolInput`, `tool_response`/`toolResponse` aliases in `internal/hook/hook.go`.
- Update `cmd/actum/cmd_hooks.go` to call `hook.SnippetFor(*target, p, exe, file)`, print target-specific instructions, and warn about Claude Code `--bare` / `-p` bypass behavior on `claude-code`.
- Add Claude Code bypass-env warning in `cmd/actum/cmd_session.go` (`cmdShare`).

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/hook/... ./cmd/actum/...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/hook/targets.go internal/hook/hook.go internal/hook/hook_test.go cmd/actum/cmd_hooks.go cmd/actum/cmd_session.go cmd/actum/cli_test.go cmd/actum/session_test.go
git commit -m "hook: support multi-target hooks print and Claude Code bypass warnings"
```

---

### Task 6: Agent-Agnostic Copy, Full Suite Verification, and `HANDOFF.md`

**Files:**
- Modify: `cmd/actum/main.go:20-43`
- Modify: `internal/hub/start.go:94-96`
- Modify: `internal/hub/term/sessions.go:480-484`
- Create: `HANDOFF.md`

- [ ] **Step 1: Update CLI usage and hub TUI/start hints**

- Update `usage` in `cmd/actum/main.go` to reflect `--target claude-code|gemini-cli|codex|cursor|antigravity`, `setup [--agent <id>] [--remove] [--yes]`, `share [--tmux] [--target <pane>] <name>`, and agent-agnostic descriptions (preserving `TestSessionHookNeverExits2ByMistake`).
- Update `internal/hub/start.go` and `internal/hub/term/sessions.go` hints from "in Claude Code or Antigravity" to "in your coding agent (or `actum share --tmux <name>`)".

- [ ] **Step 2: Run the entire test suite and verify exit code 0**

Run: `go test ./...`
Expected: All packages PASS with 0 failures.

- [ ] **Step 3: Write `HANDOFF.md` and commit**

Write `HANDOFF.md` at repo root documenting architecture, commits, verification output, known limits / live-harness manual checks remaining, and next recommended roadmap item.

```bash
git add cmd/actum/main.go internal/hub/start.go internal/hub/term/sessions.go HANDOFF.md
git commit -m "docs: update agent-agnostic CLI copy and add HANDOFF.md"
```
