# Actum: Language Design (v1)

Date: 2026-12-19
Status: draft, waiting for approval
Name: **Actum** (Latin "a thing done"). Files end in `.act`. The command is `actum`.

Marking used below: **[user]** = decided by the user in the brainstorm. **[call]** = Claude's call, open to correction.

---

## 1. Intent

Actum is a small language that AI agents write and AI agents run. It is for building the things agents need around them: MCP servers, automation actions, pipelines and Code Mode scripts. It is not a general-purpose language. **[user]**

Why: today an agent that builds a tool writes Python or TypeScript plus an MCP SDK, an HTTP client, retry logic, secret loading, JSON schema code, a scheduler and tests. Most of that is the same every time and is where agents make mistakes. Actum builds those parts into the language, so a 20-line file replaces a few hundred lines and the common mistakes cannot be written.

The core unit is the **action**: a named function with typed inputs, a typed output and a description. One action, written once, is at the same time an MCP tool, a scheduled job, a webhook, a CLI command and a callable step in a Code Mode script. **[user]**

### Research that shaped it

- Models write code that calls tools better than they call tools directly (Cloudflare "Code Mode", Anthropic "code execution with MCP"). Code Mode is in scope.
- A new language has no training data. The agent learns it from a short reference in its prompt. So the syntax stays close to TypeScript/Python, and the whole agent reference must fit in about 1,500 words (`actum guide`). **[call]**
- The top agent failure with side effects is retries that run a write twice; agents rarely reuse idempotency keys correctly. Retries and idempotency keys are a language feature, not the agent's job.
- Structured errors that name the fix roughly double repair rates. Every error in Actum, at check time and at run time, carries a `fix` hint.

## 2. Goals, non-goals, anti-goals

### Goals (v1)

1. An agent that has read only `actum guide` writes a working MCP server for a described task, and it passes `actum check` on the first or second try.
2. One file → MCP server (stdio and HTTP), CLI commands, schedules and webhooks, with no extra code.
3. Built in: HTTP calls, calls to other MCP servers, LLM calls, running any CLI program, secrets, a small key-value store, file access, retries with idempotency, typed validation, structured errors, tests with mocks.
4. Calls any other language through its command line (`run`). **[user]**
5. Every action declares what it may touch (`allow ...`). The runtime refuses anything else.
6. Fast: start-up in milliseconds, many calls in parallel. **[user]**
7. Runs on Windows, macOS and Linux, from one binary with nothing else to install.
8. Runs locally; one command packages and deploys it to a server (Railway). **[user]**

### Non-goals (v1)

- General apps, UIs, games, heavy computation.
- Inline blocks of other languages (`py { ... }`). Rejected by the user as overkill. **[user]**
- Sharing memory with other languages (Lua-style embedding). **[user]**
- A package manager, a formatter, a language server/editor plugin. Later.
- Resuming a job halfway through after a crash (durable steps). v1 logs runs and never runs an overlapping schedule twice; step-level resume is later. **[call]**
- MCP resources and prompts. v1 serves MCP **tools** only. **[call]**
- LLM providers other than Anthropic. **[call]**
- Classes, inheritance, generics written by the user, macros, operator overloading.

### Anti-goals (failure even if it works)

- An agent cannot write correct Actum from the guide alone.
- A secret reaches a log, an error message, a tool result or the model.
- A retry runs a side effect twice.
- Install needs a runtime (Node, Python, JVM) or more than one file.
- Output on stdout breaks the MCP stdio protocol.

## 3. Constraints

- Implementation language: **Go**. **[user]**
- Execution model: a tree-walking interpreter reads `.act` files directly; no build step. A compile mode may come later. **[call]**
- Dependencies, kept minimal: the official MCP Go SDK (`github.com/modelcontextprotocol/go-sdk`), `github.com/robfig/cron/v3` for schedules. Everything else from the Go standard library. **[call]**
- Model split: design and review by Opus; code written by Sonnet or Haiku subagents. **[user]**

## 4. Approaches considered

### 4.1 How to build the language

| Option | Trade-off | Decision |
|---|---|---|
| Go | One small binary, millisecond start-up, easy parallel calls, official MCP SDK, simple language that Sonnet/Haiku write reliably | **Chosen [user]** |
| Rust | A bit faster, but much harder for subagents to write; extra speed is wasted on network-bound work | Rejected |
| TypeScript/Node | Quickest to build, best MCP SDK, but needs Node installed and starts slower | Rejected |
| Python | Too slow to start and run | Rejected |

### 4.2 How to call other languages

| Option | Trade-off | Decision |
|---|---|---|
| Run any program by its command line, JSON in/out | Cheap, works with every language, crash-isolated | **Chosen [user]** |
| Inline blocks of Python/JS in the file | Convenient, but nobody would use it; needs the same subprocess anyway | Rejected [user] |
| Shared memory (Lua-style) | Fast but large, fragile, one crash kills the server | Rejected [user] |

### 4.3 Where it runs

| Option | Decision |
|---|---|
| Local only | Rejected: automations stop when the PC is off |
| **Local, plus one-command deploy** | **Chosen [user]** |
| Server only | Rejected: loses local MCP use |

### 4.4 Interpreter vs compiler

Interpreter chosen **[call]**: an agent writes a script and runs it at once. Speed of the language itself rarely matters because actions wait on the network.

---

## 5. The language

### 5.1 A complete example

```actum
server notes "Notes tools for agents"

secret NOTION_KEY

type Row = {name: str, email: str, age: int?}

action add_note(title: str "Note title", body: str) -> {id: str}
  "Save a note to Notion. Returns the new note's id."
  allow net "api.notion.com"
  retry 3 safe
  timeout 20s
{
  let page = http.post("https://api.notion.com/v1/pages",
                       {title, body}, auth: NOTION_KEY)
  return {id: page.id}
}

action clean_csv(path: str) -> list<Row>
  "Clean a CSV file with the Python script and return its rows."
  allow run "python"
{
  return run("python", ["clean.py", path]).json()
}

every "09:00 Asia/Jerusalem" do add_note("Daily", "New day")

test "add_note returns the id" {
  mock http.post "api.notion.com/*" -> {id: "p1"}
  expect add_note("a", "b").id == "p1"
}
```

### 5.2 Lexical rules

- UTF-8 source. Comments: `// to end of line`. No block comments.
- Blocks use `{ }`. Newlines end statements; no semicolons. A line continues when it ends inside an open `(` or `[`, or ends with a binary operator other than `<` and `>` (they also close generic types like `list<Row>`), `,` or `|>`. A leading UTF-8 byte-order mark is ignored. Inside a record or map literal `{...}` newlines are ignored; inside a block `{...}` they end statements. **[call]**
- A lambda that returns a record literal wraps it in parentheses: `(x) => ({name: x})`, as in JavaScript. (braces, not indentation: agents edit by search-and-replace, which breaks indentation)
- Identifiers: `[a-zA-Z_][a-zA-Z0-9_]*`. Names of actions and params must be `snake_case` (MCP tool names). Types are `PascalCase`. Secrets are `UPPER_CASE`.
- Strings: `"..."` with `{expr}` interpolation and escapes `\n \t \" \\ \{`. Triple-quoted `"""..."""` for multi-line text, same interpolation.
- Numbers: `42`, `-3`, `1_000`, `3.14`. Durations: `500ms 30s 5m 2h 1d`.
- Keywords: `server type secret mcp use action fn let if else for in while return fail try catch test expect mock every webhook do allow retry safe timeout as and or not true false null`.

### 5.3 Types

All values are JSON-shaped, so every value can cross MCP, HTTP, CLI and the store without conversion. **[call]**

| Type | Meaning |
|---|---|
| `str`, `int` (64-bit), `float`, `bool`, `null` | scalars |
| `list<T>` | list |
| `map<T>` | object with string keys and values of type `T` |
| `{a: str, b: int?}` | record; `?` after the type marks an optional field |
| `T?` | `T` or `null` |
| `"draft" \| "done"` | union of string literals (enum) |
| `any` | unknown JSON; checked when it meets a typed place |
| `duration`, `secret` | special: see 5.9 and 5.10 |

- `type Name = <type>` declares a named type.
- Params, action returns and `fn` returns must be typed. Local `let` types are inferred.
- **Boundary validation:** every time an `any` value reaches a typed place (an action return, a typed param, `as T`), the runtime validates it and fails with `validation_error` naming the JSON path, for example `$.rows[3].age: expected int, got "12"`. **[call]**
- `expr as T` validates and narrows: `let rows = http.get(url) as list<Row>`.
- Integers in JSON become `int` when the target is `int`; `int` widens to `float` automatically, never the reverse.
- Equality `==` is deep and structural.
- **Extra fields are kept.** `as T`, params and returns check only the fields `T` declares; extra fields pass through untouched (real APIs always return more). **[call]**
- **The checker is gradual. [call]**
  - It reports a type error only where both sides are known.
  - A value of type `any`, and anything derived from it, is not checked statically; it is checked at the next typed boundary at run time.
  - Lambda params take the element type of the list they are called on when that type is known, otherwise `any`.
  - Using a `T?` value without a null check is not a check error. At run time, field access on `null` raises `null_access`, with a fix hint suggesting `?.` or `??`.
  - Reason: agents must pass `check` on the first try (8.6), and a strict checker would roughly double the biggest package.

### 5.4 Top-level declarations

| Declaration | Meaning |
|---|---|
| `server name "description"` | At most one per file. Makes the file an MCP server. Optional flag: `codemode` (see 5.15). |
| `use "./other.act"` | Imports the types, `fn`s and actions of another file. No cycles. |
| `type Name = ...` | Named type. |
| `secret NAME` | Declares a secret read from the environment or `.env`. |
| `mcp name = stdio "command args"` / `mcp name = http "url"` | Connects to another MCP server (see 5.12). |
| `let NAME = <constant expr>` | Module constant; immutable. |
| `fn name(params) -> T { }` | Private helper. Not exposed anywhere. |
| `action ...` | Public action (5.5). |
| `every ... do ...` | Schedule (5.13). |
| `webhook ... do ...` | Webhook (5.14). |
| `test "name" { }` | Test (5.17). |

A file with no `server` line may also hold top-level statements; `actum run file.act` runs them in order (a **script**). A file with a `server` line may not have top-level statements. **[call]**

**Script permissions [call]:**
- A script may place `allow` clauses at the top level (before its first statement), with the same syntax as on actions. Its top-level statements then run under those permissions.
- A script with no `allow` lines can only call actions (which carry their own permissions) and the pure built-ins.
- Code Mode's `run_script` uses the same code path, but `allow` lines are refused there, so a model-written script can never grant itself access.

### 5.5 Actions

```
action name(param: Type "optional param description", ...) -> ReturnType
  "Required description, shown to agents."
  <clauses, one per line, any order>
{
  body
}
```

- The description line is **required**; `actum check` fails without it (`missing_description`). Agents choose tools by these lines.
- Params may have defaults: `limit: int = 10`. A param with a default is optional in the MCP schema.
- Clauses:
  - `allow net "host"`: may call this host over HTTP. `*.example.com` matches subdomains. Several hosts: `allow net "a.com", "b.com"`.
  - `allow run "cmd"`: may run this program (matched on the program name, without path or extension).
  - `allow read "./dir"` / `allow write "./dir"`: file access under this folder (relative to the `.act` file). `write` implies `read`.
  - `allow mcp "name"`: may call the MCP server declared as `name`.
  - `allow llm`: may call the LLM.
  - `allow store`: may use the key-value store.
  - `retry N` / `retry N safe`: see 5.11.
  - `timeout D`: limit for the whole action (default `60s`).
- With no `allow` clause an action can only compute and call other actions and `fn`s.
- **Permissions of called actions:** when action A calls action B, B runs with B's own permissions. A `fn` runs with the permissions of the action that called it. **[call]**
- Actions may be called like functions from other actions, `fn`s, tests, schedules, webhooks and scripts, with positional or named arguments: `add_note("t", body: "b")`.

### 5.6 Statements and expressions

```
let x = 1            // declare; reassign with x = 2
if cond { } else if cond { } else { }
for item in list { }
for i, item in list { }
for key, value in map { }
while cond { }       // stops with error loop_limit after 1,000,000 turns
return expr
fail("code", "message", fix: "how to fix")   // raise an error
try { } catch e { }  // e is an Error record (5.16)
```

- Operators: `+ - * / %`, `== != < <= > >=`, `and or not`, `??` (default when null), `?.` (null-safe field), `[i]` index, `.field`.
- `+` joins strings and lists. Strings and numbers never mix silently: `"a" + 1` is a type error; use interpolation.
- Lambdas: `(x) => x.age > 18`, or with a block `(x) => { return x * 2 }`.
- Pipe: `a |> f(b)` means `f(a, b)`. `|>` binds loosest of all operators, so `x |> f() as T` is an error; write `(x |> f()) as T`. This is how pipelines read: `rows |> clean() |> summarize()`. **[call]**
- Record shorthand: `{title, body}` means `{title: title, body: body}`.

### 5.7 Built-in methods (the whole list)

- **str:** `len() lower() upper() trim() split(sep) contains(s) starts_with(s) ends_with(s) replace(a, b) slice(i, j) to_int() to_float()`
- **list:** `len() map(f) filter(f) find(f) any(f) all(f) sort_by(f) reverse() first() last() slice(i, j) join(sep) contains(v) sum() unique() chunk(n)`
- **map / record:** `keys() values() has(k) get(k, default) merge(other) without(k)`
- **any value:** `to_json()`, `type_name()`

### 5.8 Built-in modules

| Module | Functions | Needs |
|---|---|---|
| `http` | `get put post patch delete (url, body?, headers:, query:, auth:)`, `request(method, url, ...)` | `allow net` |
| `run` | `run(cmd, args, stdin:, env:, cwd:, timeout:)` | `allow run` |
| `llm` | `llm.ask(prompt, as: T?, model:, system:, max_tokens:)` | `allow llm` |
| `fs` | `fs.read(path) fs.write(path, text) fs.list(dir) fs.exists(path)` | `allow read/write` |
| `store` | `store.get(key, default) store.set(key, value) store.update(key, f, default) store.delete(key) store.keys(prefix)` | `allow store` |
| `json` | `json.parse(text) json.stringify(value, pretty: false)` | none |
| `time` | `time.now() time.format(t, layout) time.parse(text) time.add(t, duration)` (times are ISO-8601 strings) | none |
| `env` | `env("NAME", default)` for non-secret settings | none |
| `log` | `log(message, fields?)` → structured JSON line on **stderr** | none |
| `par` | `par(list, f, limit: 8)` runs `f` on each item in parallel and keeps the order | none |
| `uuid` | `uuid()` | none |

**http details:**
- The body is sent as JSON when it is a record, map or list, and as text when it is a `str`.
- The response body is parsed as JSON when the content type is JSON, otherwise it is returned as `str`.
- A non-2xx status raises `http_error` with `status`, and the response body is trimmed to 2 KB.
- `auth:` takes a `secret` and sends `Authorization: Bearer <value>`. `auth: basic(USER, PASS)` sends basic auth.
- `http.request(method, url, ...)` returns the full response `{status, headers, body}` and does not raise on a non-2xx status.

**run details:**
- Returns `{code, out, err}`, plus a `.json()` method that parses `out`.
- A non-zero exit raises `run_failed`, with the last 2 KB of stderr attached.
- The default timeout is 60 s; when it runs out the process is killed and `timeout` is raised.
- No shell is involved: args are passed as a list, so there is no shell injection.
- On Windows, `python` is resolved through PATH and PATHEXT.

**llm details:**
- Uses the Anthropic Messages API. The key comes from `ANTHROPIC_API_KEY`, and that secret is declared implicitly by `allow llm`. The model defaults to `claude-haiku-5-5`; set `ACTUM_MODEL` or pass `model:` to change it.
- With `as: T`, the reply is requested as JSON that matches the schema of `T` and is validated against it. One automatic retry is allowed, with the validation error fed back to the model. If the answer still does not match `as:` after the one retry, `llm_error` is raised with the validation path in its message.
- Without `as:`, it returns `str`.

**store details:**
- A JSON file at `<data dir>/store.json`. The data dir is `.actum/` next to the entry `.act` file, or `ACTUM_DATA_DIR` when that is set.
- **Several processes may share it [call]:** for example a stdio server for Claude Code, an HTTP server for schedules, and `actum run`, all at the same time.
  - Every operation takes a cross-process lock file (`store.lock`, created exclusively, with retry for up to 5 s; a lock older than 30 s counts as stale).
  - Under the lock it re-reads the file, applies the change, and writes it atomically (temp file, then rename).
- `store.update(key, (old) => new, default)` does read-modify-write under one lock, so webhooks and schedules can't race.
- Values are any JSON value.
- *shortcut: a single JSON file with a lock file, which is fine for thousands of keys and a few writes per second; upgrade to bbolt or SQLite when stores grow past a few MB.*

### 5.9 Durations

A duration literal (`30s`) has type `duration`. It can be passed to `timeout:` and `time.add`, and compared. Interpolated, it prints as `30s`.

### 5.10 Secrets

- `secret NAME` reads `NAME` from the process environment first, then from `.env` next to the entry file. If it is missing, the first use raises `missing_secret`, with a fix that names the variable. `actum check` warns about it up front.
- A value of type `secret` can only be passed to `auth:`, to `headers:` values, to `env:` of `run`, to `basic()`, or to a **`fn`** param typed `secret`. Actions may **not** have `secret` params, because the param would appear in the MCP schema and ask the model to supply it. **[call]**
- **Never allowed**, and stopped by the checker as `secret_leak`: interpolating a secret into a string, joining it with `+`, returning it, logging it, storing it, putting it in any record, list or map (the one exception: a map literal written directly as the `headers:` argument, e.g. `headers: {"X-Api-Key": KEY}`), or passing it to `llm`.
- **How far the checker follows a secret [call]:** `secret` is a real type, so the checker follows it through `let` aliases, reassignment and `fn` params typed `secret`. A secret can never become `any`: it can't be assigned to `any`, can't go into a collection, and can't be captured by a lambda. Those three rules make simple type checking enough to catch every leak, with no separate data-flow pass. The leak suite in 8.4 tests exactly these rules.
- The runtime also scrubs every known secret value from logs, errors and tool results, as a second layer.

### 5.11 Retries and idempotency

Retries apply **per outgoing call** inside the action (each `http`, `mcp`, `llm` and `run` call), never to the whole action. That way, steps that already succeeded are never repeated. **[call]**

- `retry N` retries only calls that are safe to repeat: `http.get`, HTTP `HEAD`, and `llm`.
- `retry N safe` also retries `post/put/patch/delete`, `mcp` and `run` calls. Every HTTP write gets an `Idempotency-Key` header, a UUID that stays the same across all retries of that one call. `safe` is the author's statement that the other calls can be repeated.
- Only transient failures are retried: network errors, `timeout`, HTTP 408/425/429/5xx, MCP transport errors, and LLM overload/429. A 4xx, `validation_error`, `run_failed` with exit code 1–125, and user `fail` are never retried.
- Backoff: 0.5 s × 2ⁿ with ±20% jitter, honoring `Retry-After`, with a 30 s cap. All retries stay inside the action's `timeout`.
- `actum check` warns (`unsafe_retry_hint`) when an action has `retry N` without `safe` but makes write calls, because those writes will not be retried.

### 5.12 Calling other MCP servers

```actum
mcp github = stdio "npx -y @modelcontextprotocol/server-github"
mcp search = http "https://example.com/mcp" auth SEARCH_KEY

action open_issue(title: str) -> any
  "Open an issue in the main repo."
  allow mcp "github"
{
  return github.create_issue({owner: "me", repo: "app", title})
}
```

- Tools are called as `name.tool_name(args_record)`. The result is the tool's structured content if it has any, otherwise its text, parsed as JSON when possible.
- A tool result with `isError` raises `mcp_error`.
- Connections open lazily on first use and are reused.
- `actum types --mcp github` prints the remote tools with their input types, so an agent can read the API before writing code.

### 5.13 Schedules

```actum
every 5m do sync_inbox()
every "09:00 Asia/Jerusalem" do add_note("Daily", "New day")
every "cron 0 9 * * 1" do weekly_report()     // cron is in UTC unless "cron TZ=Asia/Jerusalem ..."
```

- Schedules run **only** under `actum serve --http`, never under stdio MCP. A stdio server is started once per client, which would run each job several times. **[call]**
- If the previous run of the same schedule is still going, the new run is skipped and logged. Missed runs while the process was down are not caught up.
- Each run is appended to `.actum/runs.jsonl`: `{schedule, action, start, end, ok, error?}`.

### 5.14 Webhooks

```actum
secret HOOK_TOKEN
webhook "/notion" do add_note token HOOK_TOKEN
```

- Served under `actum serve --http` at `POST /hooks/notion`.
- `token` is **required** (a check error if it is missing). The caller sends `Authorization: Bearer <token>` or `?token=`, and a mismatch returns 401. **[call]**
- The JSON body maps to the action's params by name and is validated.
- The response is 200 with the action's result as JSON, or the error JSON with status 400 (validation), 403 (permission) or 500.

### 5.15 MCP serving and Code Mode

`actum serve file.act` serves every action as an MCP tool:

- The tool name is the action name, and the description is the description line.
- `inputSchema` is a JSON Schema built from the params: param descriptions go into `description`, a default makes a param optional, and enums become `enum`.
- `outputSchema` comes from the return type. The result is sent as `structuredContent`, plus a text copy of the same JSON. MCP requires `structuredContent` to be an object, so a non-record return (list, str, number and so on) is wrapped as `{"result": value}`, and its schema is wrapped to match. **[call]**
- An error becomes a result with `isError: true` and the error record (5.16) as JSON text.
- `readOnlyHint` is true when the action has no `allow net/run/write/mcp/store`.
- Transport: stdio by default. With `--http :8080` it uses streamable HTTP at `/mcp`, plus `/hooks/*`, `/healthz` and the scheduler. When the address is not localhost, HTTP mode requires `ACTUM_TOKEN` and checks it as a bearer token. **[call]**
- **stdout carries only the MCP protocol in stdio mode.** Everything else (`log`, warnings) goes to stderr.

**Code Mode.** `server notes "..." codemode` adds one extra tool, `run_script`:

- Its input is Actum script source. Its description holds the output of `actum types` (every action as a typed signature with its description) and the short guide.
- The script may call this server's actions and the pure built-ins (`json`, `time`, `par`, list and string methods, `log`).
- The script has no `allow` of its own, so it can only reach the outside world through the actions. This is the whole sandbox: the language has no other way to do I/O.
- Limits: 30 s by default, 1,000,000 loop turns, and a 1 MB result.

Without `codemode`, Code Mode still works from the command line: `actum run script.act`, where the script does `use "./notes.act"` and calls its actions.

### 5.16 Errors

Every error, at check time or run time, is one record:

```json
{"code": "http_error", "message": "POST api.notion.com returned 401",
 "fix": "Check that NOTION_KEY is set and valid.", "where": "notes.act:12:15",
 "retryable": false, "status": 401}
```

- Built-in codes: `parse_error type_error unknown_name missing_description permission_denied secret_leak missing_secret validation_error http_error run_failed mcp_error llm_error timeout loop_limit not_found not_mocked null_access index_error too_large internal_error expect_failed`. Check-time codes: `bad_name duplicate_name server_statements unknown_secret webhook_token webhook_unknown_action use_script`. Server, deploy and MCP codes: `mcp_transport bad_schedule bad_address listen_failed serve_failed unauthorized method_not_allowed bad_entry missing_binary secret_upload railway_failed read_failed write_failed`. Warnings: `unsafe_retry_hint missing_secret`.
- `fail(code, message, fix:)` raises a user error, and its `code` must be `snake_case`.
- Every built-in error has a `fix` hint. An `unknown_name` lists the closest names ("did you mean `title`?"). A `permission_denied` gives the exact clause to add (`add: allow net "api.notion.com"`). A `type_error` shows the expected and actual types.
- `try { } catch e { }` catches everything except `timeout` of the whole action and `loop_limit`.

### 5.17 Tests

```actum
test "clean_csv parses rows" {
  mock run "python" -> {code: 0, out: "[\{\"name\":\"a\",\"email\":\"x\"}]", err: ""}
  let rows = clean_csv("in.csv")
  expect rows.len() == 1
  expect rows[0].name == "a"
}
```

- `mock http.<method> "host/path-glob" -> value`, `mock run "cmd" -> {code, out, err}`, `mock mcp github.create_issue -> value`, `mock llm -> value`, `mock secret NAME = "test"`.
- Every mock may be followed by `fail("code", "msg")` instead of `-> value` (no arrow: `mock http.post "x.com/*" fail("timeout", "slow")`), to test error paths.
- Inside tests, **any** real outgoing call that is not mocked fails with `not_mocked`, so tests never touch the network. The store is in-memory per test. **[call]**
- Fixed values for tests: `mock time "2026-01-01T09:00:00Z"` (a frozen `time.now()`), `mock uuid "id-1", "id-2"` (returned in order, then cycling), `mock env NAME = "value"`. **[call]**
- `fs` in tests is real, but limited to the action's `allow read/write` folders as usual, so tests can use fixture files. `mock fs.read "path" -> "text"` overrides a single file. **[call]**
- `expect cond` fails with the source of the expression and the values on both sides of a comparison.
- `actum test file.act` runs all tests in the file and in the files it `use`s.

---

## 6. The `actum` command

| Command | Does |
|---|---|
| `actum check file.act [--json]` | Parse plus static checks (names, types, permissions, secret leaks, missing descriptions). `--json` prints a list of error records. Exit 1 on errors. |
| `actum run file.act` | Runs a script (top-level statements). |
| `actum run file.act action_name --args '{"title":"x"}'` | Runs one action and prints its result as JSON to stdout. Plain `key=value` args are accepted too. |
| `actum serve file.act [--http :8080]` | MCP server (stdio or HTTP), plus schedules and webhooks in HTTP mode. |
| `actum test file.act` | Runs the tests. |
| `actum types file.act [--mcp name]` | Prints a compact typed API of the actions, or of a remote MCP server's tools, for an agent to read. |
| `actum guide [--full]` | Prints the agent reference: the short version is 1,500 words at most, and `--full` prints this spec's section 5. |
| `actum deploy file.act` | Writes a `Dockerfile` if there is none, with `ACTUM_DATA_DIR=/data`, then runs `railway up` if the Railway CLI is installed. Otherwise it prints the next steps. **[call]** It never uploads secrets by itself. It prints the names of every `secret` the program uses, for the user to set as Railway variables, plus the one-line command that adds a volume at `/data`, so the store and the run log survive redeploys. |
| `actum version` | Prints the version. |

- Exit codes: 0 means ok, 1 means a user or check error, and 2 means a usage error.
- With `--json`, every command prints machine-readable output only.

**Static checks done by `actum check`:**
- parse errors
- unknown names and closest matches
- type errors where both sides are known
- calls to `http`/`run`/`fs`/`mcp`/`llm`/`store` without the matching `allow` clause, when the host or program is a literal
- secret leaks
- missing descriptions
- top-level statements in a server file
- webhooks without a token
- duplicate names
- non-`snake_case` action names

When the host or program is only known at run time, the runtime enforces the permission.

## 7. Implementation shape (Go) [call]

- Packages: `lexer`, `parser` (hand-written recursive descent, with Pratt parsing for expressions), `ast`, `check` (names, types, permissions, secrets), `interp` (tree-walking evaluator, values as Go types matching JSON), `builtins` (one file per module), `mcpserve` and `mcpclient` (official go-sdk), `sched` (robfig/cron), `cli`.
- The runtime enforces permissions inside the built-ins. There is no other I/O path, so the language itself is the sandbox, except for `run`, which is unrestricted by nature and only gated by `allow run`.
- Each MCP request or webhook call runs in its own goroutine. Module constants are immutable, so there is no shared mutable state apart from `store`, which is guarded by a mutex.
- The `actum guide` text is embedded in the binary with `go:embed`.
- Error records are one Go type used by the checker, the runtime, the CLI and MCP.

## 8. Acceptance

v1 is done when all of the following pass:

1. `examples/` holds these programs, and each one passes `actum check` and `actum test` with every outside call mocked:
   - a notes MCP server (http + secret + `retry safe`)
   - a CSV cleaner that calls a Python script with `run`
   - a daily schedule that writes to `store`
   - a webhook with a token
   - an LLM extraction that uses `as T`
   - a Code Mode script that calls two actions with `par`
   - a server that calls another MCP server
2. `actum serve examples/notes.act` works as a stdio MCP server in Claude Code: the tools are listed with correct schemas and a call returns structured content.
3. `actum serve --http :8080` serves MCP over HTTP, a webhook and a 1-minute schedule, all checked by an automated test.
4. A secret-leak test suite shows that none of the patterns in 5.10 pass `actum check`, and that runtime scrubbing removes a secret from an error message.
5. A retry test, using a fake server that fails twice with 503 and then succeeds, shows the same `Idempotency-Key` on all three requests and exactly one success.
6. **Agent-writability check:** Haiku gets only `actum guide` plus 5 task descriptions and writes 5 programs. At least 4 must pass `actum check` on the first try and all 5 within two tries, using the error output.
   - The task descriptions are written by Opus and kept in `evals/tasks.md`.
   - It is a manual run done with Haiku subagents inside Claude Code, so no API key or CI job is needed. It is run once at the end of v1, and again after any syntax change.
   - If it fails, the builder may reword the guide freely. **Any syntax change goes back to the user for approval first.** **[call]**
7. The same commands work on Windows and Linux: CI builds for windows/amd64, linux/amd64 and darwin/arm64.
8. `actum version` starts and exits in under 20 ms on a normal laptop.

## 9. Left to the builder

- The internal AST and value representation, and the package layout below the names in section 7.
- Exact error message wording, as long as every error has `code`, `message`, `fix` and `where`.
- The CLI flag parsing library (the standard `flag` package is preferred).
- The Dockerfile contents and the base image.
- How `actum guide` is worded, within the 1,500-word limit and the acceptance check in 8.6.
- The Go module path (local for now; nothing is pushed to GitHub without the user's approval).
