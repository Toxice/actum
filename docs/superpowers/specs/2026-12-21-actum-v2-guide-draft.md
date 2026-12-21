# Actum v2 guide (draft for the word-budget check)

Draft written 2026-12-21 to test design §8 item 6 (1,500 words, split by part). Not the shipped guide; `internal/guide/guide.md` is still v1.

## Blocks and actions

An Actum file is a list of blocks. One `server` block makes it an MCP server.

```actum
server "notes" {
  description = "Notes tools for agents"
  codemode    = true
}

secret NOTION_KEY

action "add_note" {
  description = "Save a note to Notion. Returns the new note's id."
  input {
    title: str "Note title"
    body:  str "Note text"
  }
  output { id: str "Notion page id" }
  do { POST("https://api.notion.com/v1/pages", input).auth(NOTION_KEY).retry(3, safe) }
}
```

- Every action needs `description`, an `input` block (each field: `name: type [= default] "description"`) and `output` (`output { ... }` or `output = Type`). Agents pick tools by these texts. Leave out `input` when there is none.
- Types: `str int float bool null any`, `list<T>`, `map<T>`, records `{a: str, b: int?}`, enums `"low" | "high"`, named `type Task = {...}`.
- The output keeps only the fields it declares, at every depth. `output = any` keeps everything.
- Other blocks: `secret NAME` (from env or `.env`), `setting NAME` (non-secret config; with no default, the server refuses to start until it is set; do not invent a default), `api "gh" { base = "https://api.github.com", auth = TOKEN }`, `mcp "fs" { stdio = "npx -y server" }`, `schedule "s" { every = 30m, action = x }`, `webhook "/path" { token = HOOK_TOKEN, action = x }` (callers send `Authorization: Bearer <token>`; the JSON body becomes the action's input), `script "s" { do { ... } }`, `hook`, `test`, `use "./other.act"`.
- Names: actions `snake_case`, types `PascalCase`, secrets `UPPER_CASE`. Calls use named arguments only: `add_note(title: "a", body: "b")`.

## Chains

The body of `do { }` is one chain, read left to right. The value flowing along it is `_`; it starts as `input`. The last value is the result. There is no `let`, `return`, loop or function.

```actum
GET("https://hn.example/top.json").retry(3)
  .first()
  .then(GET("https://hn.example/item/{_}.json"))
```

- `.step()` always means "next step". Field paths appear only on names: `_.title`, `input.city`, `task.id`. After a call, use `.get("title")`.
- `.as(name)` names the current value for later steps: `.as(task)` then `task.id`. Names cannot be reused or clash with step, option or action names.
- Actions never receive `_` by themselves: write `read_file(path: _)`, not `.read_file()`.
- `then(X)` replaces `_` with X. `tap(X)` runs X and keeps `_`.
- Branch: `.when(cond, X)` runs X when cond holds, else passes `_` on. Several branches: `.when(c1, X1, c2, X2, else: Y)`. All conditions test the same `_`. Never put `when` right after `when`.
- Lists: `map(X)` (parallel; results in order, side effects in any order; `.limit(1)` runs items one by one), `filter(cond)`, `find(cond)`. Inside them `_` is the item; name the outer value first with `.as(...)` if you need it.
- Strings: `"{input.title}: {task.id}"`. Inside `{ }` put a name, optionally with steps that take no arguments: `"{tasks.len()}"`.
- Operators: `== != < <= > >= + - * / %`, `and`, `or`, `not`.
- Null: `first()` of `[]` is null; `.or(x)` replaces null; `.get("a.b")` is null-safe, but `task.id` on a null `task` is an error.

## Steps and options

UPPERCASE steps touch the world; only they are mocked and need permission. lowercase steps are pure.

| Effect step | Gives |
|---|---|
| `GET HEAD OPTIONS DELETE (url)`, `POST PUT PATCH (url, body)`, or `(api, "/path")` | JSON or text |
| `GRPC("grpcs://host:443/pkg.Svc/Method", body)` | record |
| `ASK(agent_url, text)` | the A2A agent's text |
| `TOOL("server/tool", args)` | structured result, else text (call `.json()` to parse) |
| `RUN("program", [args])` | stdout text |
| `LLM(prompt)` | text, or JSON matching the next `.check(T)` or the output |
| `READ(path)`, `WRITE(path, text)` | text |
| `KV(key, default)`, `SAVE(key)` | stored value |
| `NOW()` (ISO time string), `UUID()`, `LOG(msg)`, `FAIL(code, msg, fix: "...")` | |

Options change the step before them: `retry(n)`, `retry(n, safe)`, `timeout(20s)`, `auth(SECRET)` (sends `Authorization: Bearer`), `header(k, v)`, `query({...})`, `raw()`, `catch("code", X)` / `catch(X)` (`_` is the error), `auth(basic(U, P))`, `cwd(dir)`, `stdin(x)`, `env({...})`, `system(s)`, `model(m)`, `max_tokens(n)`, `proto(path)`, `limit(n)`.

Pure steps: `first last last(n) take(n) len sum min max unique reverse sort_by(X) any(c) all(c) append(x) join(sep) range(n)`, `get("path") pick("a") omit("a") merge({...}) keys values`, `or(x) json text check(T)`, `trim lower upper split(sep) contains(s) starts_with(s) ends_with(s) matches(re) replace(a, b)`.

- Plain `retry` only repeats GET, HEAD, OPTIONS and LLM. Add `safe` to repeat writes, GRPC, TOOL and RUN; writes then share one idempotency key. `ASK` never retries. Put `retry` right after its step, never after `map`.
- `KV(k)...SAVE(k)` in one action is atomic. Fetch first, then read-modify-save.

## Tests

```actum
test "add_note reports a Notion failure" {
  mock secret NOTION_KEY = "t"
  mock POST "api.notion.com/*" fails "http_error"
  expect add_note(title: "a", body: "b") fails "http_error"
}
```

- `mock` any effect: `GET "host/path*" = value`, `GRPC "host/pkg.Svc/Method"`, `ASK "host"`, `TOOL "server/tool"`, `RUN "prog"`, `LLM`, `READ "path"`, `NOW`, `UUID = ["a", "b"]`, `KV "key" = value` (seeds the store; `SAVE` writes to it; each test starts empty), `secret X`, `setting X`. Add `fails "code"` instead of `= value` for errors.
- `LOG`, `SAVE`, `KV` and `FAIL` need no mock; `WRITE "path"` can be mocked. A string `TOOL` mock is text, a record is structured.
- `call X` runs a step; `expect cond`; `expect X fails "code"`. Unmocked effects fail with `not_mocked`.

## Permissions and errors

- Permissions come from the code: the host in a literal URL (write it up to the first `/`), an `api` base, a literal `RUN` program, the literal folder of a `READ`/`WRITE` path, a literal `TOOL` server. A target built at run time needs `allow { net = ["*.x.com"], run = ["git"] }` on the action. Redirects are checked too.
- Errors are `{code, message, fix, where}`. Raise your own with `FAIL`. Catch with `.catch("code", X)` after an effect, `then` or `map`; inside X, `_` is the error.
- Secrets go only in `auth()`, `header()`, `env()`; never in strings.

## Hooks

```actum
hook "block_danger" {
  description = "Stop destructive shell commands."
  on    = before_tool            // before_tool | after_tool | stop
  match = "Bash"
  do { input.args.command.when(_.matches("rm -rf /"), DENY("Blocked: {_}")) }
}
```

`input` holds `tool`, `args`, `result` (after_tool), `session`, `cwd`; a missing field is null. Decisions: `DENY(reason)`, `CONFIRM(reason)` and `REWRITE({...})` (before_tool only), `NOTE(text)` (not in stop); no decision = no opinion. A test calls a hook by name and gets `{decision, reason?, args?, note?}` or `null`. Hooks fail closed; add `fail = open` for loggers. Install with `actum hooks print file.act --target claude-code`.

## A2A and gRPC

- `ASK(url, text)` sends a message to any A2A agent and waits for the result.
- `server { a2a { action = triage, version = "1.0.0" } }` publishes one action as an A2A agent under `serve --http` (at `/a2a`). A text message goes to its single `str` input; data fields map by name. `ASK(...).check(T)` returns the data part.
- `GRPC` reads the schema from `.proto(path)` or from the cache filled by `actum types --grpc grpcs://host:443`.

## Code Mode

`codemode = true` adds a `run_script` tool. A script is one chain over this server's actions: `list_files(dir: "src").filter(_.ends_with(".go")).take(5)`. It has no effects of its own.

## Commands

`actum check | test | run file.act [script] | serve file.act [--http :8080] | types | hook | hooks print | guide`.
