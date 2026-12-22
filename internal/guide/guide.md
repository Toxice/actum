# Actum guide

Actum builds MCP tools for agents in `.act` files. Run `actum check f.act` after every edit and apply each error's `fix`. `actum guide --full` is the whole reference.

## A file

A file is a list of `{ }` blocks: `server`, `secret`, `setting`, `type`, `api`, `mcp`, `action`, `script`, `hook`, `schedule`, `webhook`, `test`, `use`. There are no variables, loops, `return`, lambdas or functions of your own.

```actum
server "todo" { description = "A small to-do list" }
secret API_KEY                 // from the environment, then .env
setting REGION = "eu"          // non-secret; no default = required at start
type Task = {id: str, title: str, done: bool, due: str?}
api "gh" { base = "https://api.github.com", auth = API_KEY, timeout = 15s }

action "add_task" {
  description = "Add a task and return it."
  input {
    title:    str                     "What needs doing"
    priority: "low" | "high" = "low"  "Task priority"
  }
  output = Task
  do {
    input.title.trim()
      .when(_ == "", FAIL("empty_title", "A task needs a title", fix: "pass a title"))
      .then({id: UUID(), title: _, done: false}).as(task)
      .tap(KV("tasks", []).append(task).SAVE("tasks"))
  }
}

test "an empty title is refused" {
  expect add_task(title: "   ") fails "empty_title"
}
```

- An action needs `description`, an `output`, and a description on every input. Optional: `timeout = 20s`, `allow { net = ["*.x.com"] }`.
- `script "name"` is a reusable chain that is not a tool (the helper you would otherwise write as a function).
- Names: actions and scripts `snake_case`, types `PascalCase`, secrets and settings `UPPER_CASE`.
- `use "./other.act"` imports types, actions, scripts, secrets, settings, api and mcp.
- Calls always name their arguments: `add_task(title: "x")`.

## Chains

The body of an action is one chain: `head.step().step()`. The value flowing along it is `_`, and the last value is the output. `_` starts as `input`.

- `input.x` is the tool input. To reach an earlier value later, name it: `.as(task)`, then `task.id`.
- A dot with `(...)` is the next step. A dot without is a field path, only on `_`, `input`, a name or a setting. After a step write `.get("a.b")`.
- Arguments to a step are always explicit: `.then(read_file(path: _))`.
- Inside a step's argument, `_` is the current value. Inside `map`, `filter`, `find`, `any`, `all`, `sort_by` it is the item.
- Values never change: each step makes a new one.

Branching: `when(cond, X, cond2, Y, else: Z)`. Without `else`, `_` passes on. Conditions are `bool`; there is no truthiness. Merge two `when`s into one.

Lists: `map(X)` runs in parallel when X does something outside (`.limit(n)`, default 8). `filter(cond)`, `find(cond)`.

## Effect steps (UPPERCASE: the only steps that reach outside)

```
GET HEAD OPTIONS DELETE (url)      POST PUT PATCH (url, body)     url may be: api_name, "/path"
GRPC("grpcs://host:port/pkg.Service/Method", body)    ASK(agent_url, message)
TOOL("server/tool", args)          RUN(program, [args])           LLM(prompt)
READ(path)    WRITE(path, text)    KV(key, default)    SAVE(key)
NOW()   UUID()   LOG(msg)   FAIL(code, message, fix: "...")
DENY(reason)  CONFIRM(reason)  REWRITE({...})  NOTE(text)          (hooks only)
```

Options change the step before them:

```
retry(n)  retry(n, safe)  timeout(d)  auth(SECRET)  auth(basic(U, P))  header(name, value)
query({...})  raw()  catch("code", X)  catch(X)  limit(n)  system(s)  model(m)  max_tokens(n)
cwd(dir)  stdin(x)  env({...})  proto("./x.proto")
```

- HTTP: a record or list body goes as JSON, text as text; JSON answers are parsed; non-2xx raises `http_error`. `raw()` gives `{status, headers, body}`.
- Plain `retry` only for `GET`, `HEAD`, `OPTIONS`, `LLM`. `retry(n, safe)` also repeats writes, sending one `Idempotency-Key`; use it only when repeating is harmless.
- `catch` runs after retries. Inside it `_` is `{code, message, fix, where, retryable}`.
- `KV(k)` then `SAVE(k)` is atomic. Fetch first, then `KV(...)...SAVE(...)`.

## Pure steps (lowercase)

```
then(X)  tap(X)  as(name)  when(...)  check(T)
map filter find any all sort_by reverse first last last(n) take(n) len sum min max unique append(x) join(sep) range(n)
get("items.0.name")  pick("a", "b")  omit("a")  merge({...})  keys()  values()
or(default)  json()  text()  trim lower upper split(sep?) contains(s) starts_with(s) ends_with(s) matches(regex) replace(a, b)
```

- `null`: `[].first()` is `null`; a missing field is `null`; `task.id` when `task` is null raises `null_access` (use `.get("id")`); replace null with `.or(x)`, not `or`.
- `+ - * / %`, `== != < <= > >=`, `and or not`. `+` joins text or lists, never text and a number: write `"n={n}"`.
- Strings: `"hi {input.name}"`, `"""multi-line"""`. Inside `{}` only a name with no-argument steps: `{items.len()}`. Write `\{` for a literal brace.

## Types

`str int float bool null any`, `list<T>`, `map<T>`, `{a: str, b: int?}`, `"a" | "b"`, `T?`. `.check(T)` validates. The output type also drops fields it does not declare.

## Secrets and permissions

A secret may appear only in `auth()`, `basic()`, `header()`'s value, `env({...})` and the `auth` of an `api` or `mcp` block. Anywhere else is `secret_leak`.

Permissions come from the code: a literal host, program, path or server. Only a target built at run time needs `allow { net = [...], run = [...], read = [...], write = [...], mcp = [...] }`.

## Tests

```actum
test "preview" {
  mock secret API_KEY = "t"
  mock GET "api.github.com/repos/*" = {full_name: "me/app"}
  mock UUID = ["a", "b"]
  mock NOW = "2026-01-01T09:00:00Z"
  call add_task(title: "x")
  expect add_task(title: "y").get("title") == "y"
}
```

Lines are `mock`, `call X` and `expect cond` or `expect X fails "code"`. Mocks: `GET "host/path*"` (and the other verbs), `GRPC`, `ASK`, `TOOL "server/tool"`, `RUN "prog"`, `LLM`, `READ`, `WRITE`, `KV "key"`, `NOW`, `UUID`, `secret X`, `setting X`; write `= value` or `fails "code"`. Anything outside that is not mocked fails `not_mocked`.

## Errors

Every error is `{code, message, fix, where, retryable}`.

## CLI

```
actum check f.act [--json]
actum run f.act name [key=value ...] [--args '{json}']
actum test f.act [--json]
actum serve f.act [--http ADDR]
actum guide [--full]
```
