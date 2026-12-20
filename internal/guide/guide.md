# Actum guide

Actum builds MCP servers, actions and scripts in `.act` files. Run `actum check f.act` after every edit and apply each error's `fix`.

## File shape

```actum
server tasks "Task tools"   // optional: MCP server; append `codemode` for run_script
use "./shared.act"           // imports types, fns, actions
secret TODO_KEY              // env, then .env
type Status = "open" | "done"
type Task = {id: str, title: str, status: Status, due: str?}
let BASE = "https://api.todo.dev/v1"   // constant, read-only
fn double(x: int) -> int { return x * 2 }   // private helper
```

- Server files hold declarations only. A file without `server` is a script: top-level statements run with `actum run`; `allow` lines may precede them.
- A `use`d file holds declarations only (its `let`s are constants) and must sit inside the entry file's folder.
- Names: actions, fns, params `snake_case`; types `PascalCase`; secrets `UPPER_CASE`.
- Write paths with `/`, even on Windows.

## Actions

```actum
action add_task(title: str "Task title", limit: int = 10) -> Task
  "Create a task. Returns the new task."
  allow net "api.todo.dev", "*.todo.dev"
  retry 3 safe
  timeout 20s
{
  return http.post("{BASE}/tasks", {title}, auth: TODO_KEY) as Task
}
```

- Description line required. A default makes a param optional. Clauses: one per line, any order:

```
allow net "host", ...          HTTP to host; "*.x.com" = subdomains
allow run "git"                bare name: PATH program, .exe/.cmd/.bat/.com ignored; a path: exact match
allow read "./dir"             files under dir
allow write "./dir"            implies read
allow mcp "name"               declared mcp
allow llm                      needs ANTHROPIC_API_KEY
allow store                    key-value store
retry N / retry N safe
timeout D                      whole action; default 60s
```

- No `allow` = compute and calls only. A called action uses its own permissions; a `fn` uses its caller's.
- Call actions as functions: `add_task("x", limit: 5)`. Actions take data only: passing a function (or anything holding one) is `type_error`.

## Types

`str int float bool null`, `list<T>`, `map<T>` (string keys), records `{a: str, b: int?}` (`?` = optional field), `T?` (T or null), enums `"a" | "b"`, `any` (unknown JSON), `duration` (`500ms 30s 5m 2h 1d`), `secret`.

- Params and returns must be typed; `let` is inferred.
- `expr as T` validates and narrows (`validation_error` names the JSON path). Extra fields are kept. `any` is checked at typed places.
- `null.x` raises `null_access`: use `?.` or `??`. `==` is deep.

## Statements and operators

```actum
let n = 1
n = n + 1
if n > 1 {
  log("big")
} else if n == 0 {
  log("zero")
}
for item in items { }
for i, item in items { }
for key, value in some_map { }
while busy { }
fail("not_found", "No task {id}", fix: "Pass an existing id")
try {
  risky()
} catch e {
  log(e.code)
}
```

- Conditions must be `bool` (no truthiness): `if s.len() > 0`, not `if s`.
- `+ - * / %`, `== != < <= > >=`, `and or not`, `a[i]`, `a.b`, `a ?? b` (b if a is null), `a?.b` (null-safe).
- `+` joins strings or lists; never str + number: write `"n={n}"`.
- Strings: `"hi {name}"`, escapes `\n \t \" \\ \{`, multi-line `"""..."""`.
- Lambdas: `(x) => x.age > 18`, `(x) => { return x * 2 }`. Record result needs parens: `(x) => ({name: x.name})`.
- Pipe: `a |> f(b)` means `f(a, b)` and binds loosest: `(x |> f()) as T`, not `x |> f() as T`.
- Shorthand `{title, due}` = `{title: title, due: due}`.

**Newlines** end statements. Keep `} else {` on one line. A line continues inside open `(` `[`, or after a binary operator, `,` or `|>`, but never after `<` or `>`, so parenthesize a multi-line comparison. Newlines inside record/map literals are free.

## Methods (with parens: `rows.len()`)

- str: `len lower upper trim split(sep) contains(s) starts_with(s) ends_with(s) replace(a, b) slice(i, j) to_int to_float`
- list: `len map(f) filter(f) find(f) any(f) all(f) sort_by(f) reverse first last slice(i, j) join(sep) contains(v) sum unique chunk(n)`
- map/record: `keys values has(k) get(k, default) merge(o) without(k)`
- any: `to_json type_name`

## Modules

```
http.get/put/post/patch/delete(url, body?, headers:, query:, auth:)   allow net
http.request(method, url, ...) -> {status, headers, body}             allow net; never raises on status
run(cmd, args, stdin:, env:, cwd:, timeout:) -> {code, out, err}      allow run; .json() parses out
llm.ask(prompt, as: T, model:, system:, max_tokens:)                  allow llm
fs.read(path) fs.write(path, text) fs.list(dir) fs.exists(path)       allow read / write
store.get(k, default) store.set(k, v) store.delete(k) store.keys(prefix)
store.update(k, (old) => new, default)                                allow store
json.parse(text) json.stringify(v, pretty: false)
time.now() time.format(t, layout) time.parse(s) time.add(t, d)        ISO strings
env("NAME", default)   log(msg, fields?)   par(list, f, limit: 8)   uuid()
```

- http: record/list body → JSON, str → text; JSON responses parsed. Non-2xx raises `http_error` (`e.status`). `auth: KEY` = Bearer; `auth: basic(USER, PASS)`.
- run: no shell. Non-zero exit raises `run_failed`.
- llm: returns `str`, or validated `T` with `as: T`.
- `store.update` is atomic read-modify-write. `par` is parallel, ordered.

## Secrets

A `secret` (never an action param) may only go to `auth:`, a `headers:` value, `env:` of `run`, `basic()`, or a `fn` param typed `secret`. Never in `query:`. Anything else is `secret_leak`: interpolating, `+`, returning, logging, storing, a record/list/map (except a `headers:` map literal), assigning to `any`, passing to `llm`, capturing in a lambda (use a `for` loop or `fn f(k: secret)`).

```actum
http.get(url, headers: {"X-Api-Key": KEY})   // ok
run("tool", ["sync"], env: {TOKEN: KEY})     // ok
log("key {KEY}")                             // secret_leak
```

## Retries

- Per outgoing call, never the whole action. `retry N` = N+1 attempts.
- `retry N` retries only `http.get`, HEAD and `llm`.
- `retry N safe` also retries other HTTP methods, `run` and `mcp` tool calls; HTTP writes get one `Idempotency-Key` for all retries.
- Only transient failures retry: network, `timeout`, 408/425/429/5xx (`http.request` too); never other 4xx, `validation_error`, `fail`.
- Writes under `retry N` without `safe` warn `unsafe_retry_hint`.

## MCP client

```actum
mcp files = stdio "npx -y some-files-server"
mcp docs = http "https://docs.example.com/mcp" auth DOCS_KEY
```

Call `name.tool({args})` with `allow mcp "name"`. Returns structured content or parsed text. `isError` raises `mcp_error`.

## Serving, schedules, webhooks

`actum serve f.act` is stdio MCP: every action is a tool, stdout is protocol only (use `log`), no schedules. `actum serve f.act --http ADDR` serves `/mcp`, `POST /hooks/<path>`, `GET /healthz` and runs schedules:

```actum
every 10m do refresh()
every "08:30 Europe/London" do digest("daily")
every "cron 0 9 * * 1" do weekly()        // UTC unless "cron TZ=Asia/Tokyo ..."
secret HOOK_TOKEN
webhook "/orders" do save_order token HOOK_TOKEN
```

- `:8080` binds 127.0.0.1. A non-local host (`0.0.0.0:8080`) requires `ACTUM_TOKEN`; when set, `/mcp` needs `Authorization: Bearer $ACTUM_TOKEN`, on localhost too.
- Webhook `token` is required, sent as Bearer or `?token=`. JSON body maps to params by name. Status: 200, 400 (validation, bad body), 401, 403, 413 (`too_large`), 500.
- Schedule runs append to `.actum/runs.jsonl`.
- `codemode` adds tool `run_script`: statements only; sees this server's actions and built-ins, not its fns, constants, secrets or `env()`; no permissions, 30 s, 1 MB result.

## Tests

```actum
test "add_task returns task" {
  mock secret TODO_KEY = "t"
  mock http.post "api.todo.dev/*" -> {id: "1", title: "x", status: "open"}
  expect add_task("x").id == "1"
}
```

```
mock http.get "host/path*" -> value        any method
mock run "prog" -> {code: 0, out: "[]", err: ""}
mock mcp files.read_file -> value
mock llm -> value                          no key mock needed
mock secret NAME = "x"
mock env NAME = "x"
mock time "2026-01-01T09:00:00Z"           frozen now()
mock uuid "id-1", "id-2"                   in order
mock fs.read "path" -> "text"
mock http.post "x.com/*" fail("timeout", "slow")   any mock: fail instead of ->
```

Unmocked calls fail `not_mocked`. Store is per-test.

## Errors

```json
{"code": "http_error", "message": "...", "fix": "...", "where": "f.act:12:15", "retryable": false}
```

Codes: `parse_error type_error unknown_name missing_description permission_denied secret_leak missing_secret validation_error http_error run_failed mcp_error llm_error timeout loop_limit not_found not_mocked null_access index_error too_large`. `catch` catches all except the current action's own `timeout` and `loop_limit`; a nested action's or a call's `timeout` is catchable.

## CLI

```
actum check f.act [--json]
actum run f.act                          run script
actum run f.act name --args '{"a":1}'    one action
actum serve f.act [--http ADDR]          MCP server
actum test f.act
actum types f.act [--mcp name]           typed API; --mcp: remote tools
actum guide [--full]
actum deploy f.act
```

`deploy` needs `actum-linux` beside `f.act`; writes `Dockerfile`, `.dockerignore`, `.railwayignore` if absent, and prints `railway variable set NAME=<value>` per secret and `railway volume add --mount-path /data`. It refuses `railway up` while `.env` exists unless `.railwayignore` or `.gitignore` lists it.

## Examples

```actum
server git_tools "Git helpers"

action branch_list(repo: str) -> list<str>
  "List branch names in a local repo."
  allow run "git"
{
  let r = run("git", ["-C", repo, "branch", "--format=%(refname:short)"])
  return r.out.trim().split("\n")
}
```

```actum
server counter "Hit counter"

action bump(name: str) -> int
  "Add one to a named counter."
  allow store
{
  return store.update("hits:{name}", (old) => old + 1, 0)
}
```

```actum
type Mood = {label: "happy" | "sad" | "neutral", score: float}

action mood(text: str) -> Mood
  "Classify the mood of a text."
  allow llm
  retry 2
{
  return llm.ask("Classify: {text}", as: Mood)
}
```
