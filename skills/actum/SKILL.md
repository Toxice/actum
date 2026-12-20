---
name: actum
description: Use when asked to build an MCP server, MCP tool, automation, webhook, scheduled job or Code Mode script, or to write, fix or run any Actum program or `.act` file.
---

# Building things in Actum

Actum is a small agent-first language (Go interpreter). One `.act` file = an MCP server, automation, webhook or script. The compiler's errors carry a `fix`: trust them over memory.

## Workflow

1. **Get the binary.** Use `actum` from PATH; else from the repo run `go build -o actum ./cmd/actum`.
2. **Read `actum guide` before writing any code.** It is the source of truth for syntax (~1,500 words; `--full` prints the whole spec). Do not write from memory.
3. **Write the `.act` file with tests that mock every outside call** (`mock http.get ...`, `mock run`, `mock mcp`, `mock llm`, `mock secret`, `mock env`). Unmocked calls fail `not_mocked`.
4. **Loop `actum check f.act --json`**: apply each error's `fix`, re-check until `[]`.
5. **`actum test f.act`** until green.
6. **Run it:** `actum serve f.act` (stdio MCP), `actum serve f.act --http :8080` (HTTP, schedules, webhooks), or `actum run f.act [action --args '{"a":1}']`.

Register with Claude Code: `claude mcp add NAME -- /abs/path/actum serve /abs/path/f.act`. This changes the user's config: give the command and let the user run or approve it.

## Rules agents most often get wrong

| Rule | Why / how |
|---|---|
| Secrets go only to `auth:`, a `headers:` value, `env:` of `run`, `basic()`, or a `fn` param typed `secret` | Interpolating, logging, returning, storing, `query:`, lambdas = `secret_leak`. A secret is never an action param |
| Writes need `retry N safe`; plain `retry N` retries only GET/HEAD/`llm` | Plain retry on a write warns `unsafe_retry_hint` |
| One `allow` line per capability, per action | `allow net "host"`, `allow run "git"`, `allow read/write "./dir"`, `allow mcp "name"`, `allow llm`, `allow store`. Missing = `permission_denied`. A `fn` uses its caller's permissions |
| Paths use `/`, even on Windows | Applies to `use`, `allow read/write`, `fs.*` |
| Constants (`let` at top level) are read-only | Assigning raises `type_error`. Copy first: `x.merge({})` (record), `x.slice(0)` (list); deep copy `json.parse(json.stringify(x))` |
| `try` is a statement, not an expression | `let v = try {..}` is a `parse_error`. Declare `let v = default`, then assign inside `try` |
| Actions take data, not functions | Passing a lambda or fn to an action is `type_error` |
| Conditions must be `bool`; `+` never joins str and number | `if s.len() > 0`; write `"n={n}"` |
| `null.x` raises `null_access` | Use `?.` and `??` |
| `expect` goes after the try/catch, never inside `catch` | An `expect` inside `catch` passes vacuously when nothing is raised. Record the outcome in a `let`, then `expect` it |
| Code Mode (`server x "..." codemode` adds `run_script`) scripts cannot use `env()` and cannot see fns, constants or secrets | They see only that server's actions and built-ins; no permissions, 30 s, 1 MB result |
| Stdio `serve`: stdout is protocol only | Use `log(...)`, never print. Schedules run only under `--http` |
| Non-local `--http 0.0.0.0:8080` requires `ACTUM_TOKEN`; webhooks require `token SECRET` | `:8080` binds 127.0.0.1 |

## Test pattern (the shape that cannot pass vacuously)

```actum
test "missing sku is reported" {
  mock env WATCH_SKU = ""
  let code = "none"
  try {
    check_price()
  } catch e {
    code = e.code
  }
  expect code == "not_found"
}
```

Mock the exact URL pattern the action calls (`mock http.get "shop.example.net/*" -> {...}`); add a `fail(...)` mock to test the error path.

## Deploy

`actum deploy f.act` needs `actum-linux` (the linux build) beside the file and prints `railway ...` commands for the user. Never run `railway` or `actum deploy` unless the user asked for it; it refuses `railway up` while `.env` exists unless `.railwayignore` or `.gitignore` lists it.

## Examples

`examples/*.act` in the repo are checked, tested programs (MCP server, schedule, webhook, Code Mode): copy their shape.
