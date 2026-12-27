# Actum guide

Actum builds agent MCP tools in `.act` files. After each edit: `actum check f.act`, apply each `fix`, `actum test f.act`. Reference: `actum guide --full`.

## A file

Blocks: `server secret setting type api mcp llm action script hook schedule webhook test use`. No mutable variables, loops, `if`, `return`, lambdas or functions.

```actum
server "books" { description = "Find books and keep a reading list" }

secret CATALOG_KEY

api "catalog" { base = "https://catalog.example.com/v1", auth = CATALOG_KEY, timeout = 15s }

type Book = {id: str, title: str, year: int?}

action "search_books" {
  description = "Search the catalog, newest first."
  input {
    text:  str     "Words to search for"
    limit: int = 5 "How many results"
  }
  output = list<Book>
  do {
    GET("/search").query({q: input.text}).retry(2)
      .items.or([])
      .sort_by(_.year).reverse().take(input.limit)
  }
}

action "save_book" {
  description = "Add a book to the reading list."
  input { id: str "Book id from search_books" }
  output { count: int "Books on the list" }
  do {
    input.id
      .when(_ == "", FAIL("no_id", "The id is empty", fix: "use an id from search_books"))
      .then(GET("/books/{input.id}")).as(book)
      .then(KV("list", []).append(book).SAVE("list"))
      .then({count: _.len()})
  }
}

test "newest first" {
  mock secret CATALOG_KEY = "t"
  mock GET "catalog.example.com/v1/search" = {items: [{id: "a", title: "Old", year: 1990}, {id: "b", title: "New", year: 2020}]}
  expect search_books(text: "go").map(_.title) == ["New", "Old"]
}

test "saved books are counted" {
  mock secret CATALOG_KEY = "t"
  mock GET "catalog.example.com/v1/books/*" = {id: "a", title: "Old"}
  expect save_book(id: "a") == {count: 1}
  expect save_book(id: "") fails "no_id"
}
```

- Actions need `description`, `output` (`= Type` or `{ name: type "desc" }`), `do { }`, and input descriptions. Defaulted inputs are optional. Also: `timeout = 20s` (default 60s, or summed step timeouts), `allow { }`.
- `script "name" { do { } }` is a non-tool chain.
- Names: actions/scripts/`FAIL` `snake_case`, types `PascalCase`, secrets/settings `UPPER_CASE`.
- Calls name every argument: `save_book(id: "a")`.
- `use "./other.act"` imports another file's declarations (not its tests).

## Chains

A `do` body is one chain, `head.step().step()`, optionally preceded by immutable `let name = expr` lines. `_` is the flowing value (first `input`); the last expression is the output.

- A chain starts with a step, name, literal or `( )`. Operators (`+ - * / % == != < <= > >= and or not`) go in `( )`, `let`, or arguments: `(a + b).text()`.
- `.x(...)` is a step; `.x` or `.0` reads a field/index on any value (`.get("a.b")` is null-safe).
- `.as(book)` or `let book = ...` names a value: `book.title` (not UPPERCASE steps or declared names).
- Arguments are explicit: `.then(save_book(id: _))`. There `_` is the current value; in `map filter find any all sort_by`, the item.
- `when(cond, X, else: Y)` or `when { cond => X, else => Y }` branches; without `else`, `_` passes.
- `map(X)` runs items in parallel when X does something outside; `.map(X).limit(4)` caps parallelism (default 8).

## Steps

Only UPPERCASE steps act and need mocks or permission:

```text
GET HEAD OPTIONS DELETE (url)    POST PUT PATCH (url, body)
TOOL("server/tool", args)        RUN(program, [args])          LLM(prompt)
ASK(agent_url, message)          GRPC(url, body)
READ(path)  WRITE(path, text)    KV(key, default)  SAVE(key)
NOW()  UUID()  LOG(msg)          FAIL(code, message, fix: "...")
DENY(reason) CONFIRM(reason) REWRITE({...}) NOTE(text)         hooks only
```

Options change the step before:

```text
retry(n)  retry(n, safe)  timeout(d)  auth(SECRET)  auth(basic(U, P))  header(name, value)
query({...})  raw()  catch("code", X)  catch(X)  limit(n)  system(s)  model(m)  max_tokens(n)
cwd(dir)  stdin(text)  env({...})  proto(file) (GRPC only)
```

Pure steps:

```text
then(X) tap(X) as(name) when(...) check(T)
map filter find any all sort_by reverse first last last(n) (last n) take(n) len sum min max unique append(x) join(sep) range(n)
get("a.0.b") pick("a","b") omit("a") merge({...}) keys() values()
or(default) json() text() trim lower upper split(sep?) contains(s) starts_with(s) ends_with(s) matches(regex) replace(a, b)
```

- Written `"/path"`: the file's one `api`; if several, write `api_name, "/path"`. Built URLs need the name.
- HTTP sends records and lists as JSON, parses JSON answers, raises `http_error` on non-2xx. `raw()` returns `{status, headers, body}` without raising.
- `retry(n)` adds n tries, for temporary failures only. Plain, it is only for `GET HEAD OPTIONS LLM`. Anything writing, action calls included, needs `retry(n, safe)`; HTTP writes then send one `Idempotency-Key`.
- `catch` runs after retries and follows HTTP, `GRPC TOOL RUN LLM ASK READ WRITE`, an action call, `then` or `map`; in it `_` is `{code, message, fix, where, retryable}`.
- `RUN` returns stdout, or raises `run_failed`.
- `KV(k)...SAVE(k)` in one chain is atomic. Fetch first, then `KV`. A read in a called action or `map` item loses its lock too early (`lock_released_early`).
- `TOOL` returns text unless the server sends structured content (`.json()`). `LLM` asks Claude (`ANTHROPIC_API_KEY`); `.model(m)` also takes `"openai/M"` (`OPENAI_API_KEY`), `"gemini/M"` (`GEMINI_API_KEY`), `"ollama/M"` (local) or `"groq/M"` (an `llm` block's name). It returns text, or a validated value if `check(T)` follows or it ends a non-`str` action.
- `GRPC("grpcs://h:443/pkg.Service/Method", {...})`: schema from `actum types f.act --grpc grpcs://h:443` or `.proto(file)`. `grpc://` is localhost only.

## Values

- `[].first()` and missing fields are `null`. Reading `.id` on null raises `null_access`; `.get("id")` returns `null`. `.or(x)` replaces null.
- Conditions are `bool`.
- `"hi {input.name}"`: braces hold any pure expression (`{input.n + 1}`, `{items.first().title}`; no quotes, newlines or UPPERCASE calls). `"\n"` escapes; `"""` spans lines; `r"^\d{4}$"` and `r"""..."""` are raw (literal). `+` joins text or lists, never text and numbers.
- Types: `str int float bool null any list<T> map<T> {a: str, b: int?} "a" | "b" T?`. Output types drop undeclared fields.

## Secrets and permissions

`secret X` comes from the environment or `.env`. It appears only in `auth()`, `basic()`, a `header()` value, `env({...})` and the `auth` of `api`/`mcp`/`llm`; elsewhere it is `secret_leak`.

Literal hosts, programs, paths and servers give permission. A run-time-built target needs `allow { net = ["*.x.com"], run = ["git"], read = ["./docs"] }` (also `write`, `mcp`) on the action, or it is `permission_denied`. `READ`/`WRITE` paths are relative to the file's folder; a run-time-built path never reaches `.env`, `.actum` or a `.act` file unless `allow` names that file. `RUN` arguments are not path-checked.

## Server, triggers, settings

```actum
server "ops" {
  description = "Nightly site check"
  codemode    = true // adds run_script
  model       = "gemini/MODEL" // every LLM step
}
secret HOOK_TOKEN
secret GROQ_KEY
llm "groq" { base = "https://api.groq.com/openai/v1", auth = GROQ_KEY } // any OpenAI-format API
setting SITE = "example.com" // no default = required at start
mcp "files" { stdio = "npx -y some-mcp-server" } // or http = "https://.../mcp"

action "check_site" {
  description = "Judge the home page."
  output = {ok: bool, reason: str}
  allow { net = ["example.com"] }
  do { GET("https://{SITE}/").text().as(page).LLM("Is this page healthy? {page}") }
}

action "nightly" {
  description = "Write an alert file when the page is unhealthy."
  output = any
  do { check_site().when(not _.ok, TOOL("files/write_file", {path: "alert.txt", content: _.reason})) }
}

schedule "daily" { at = "07:00 UTC", action = nightly } // or every = 30m, cron = "0 7 * * 1"; with = {...}
webhook "/check" { token = HOOK_TOKEN, action = check_site } // POST /hooks/check
```

Schedules and webhooks need `serve --http`. `a2a { actions = [...] }` inside `server` offers actions to other agents: read `actum guide --agents`.

## Hooks (guard Claude Code)

```actum
hook "guard" {
  on    = before_tool // before_tool | after_tool | stop
  match = "Bash"      // whole-name regex; not for stop
  do {
    input.args.command.or("").when {
      _.matches(r"rm -rf|push --force") => DENY("Blocked: {_}")
      _.matches(r"DROP TABLE")          => CONFIRM("Deletes data: {_}")
    }
  }
}

test "guard" {
  expect guard(tool: "Bash", args: {command: "rm -rf /"}).decision == "deny"
  expect guard(tool: "Bash", args: {command: "ls"}) == null
}
```

`input` is `{tool, args, result, session, cwd}`. `after_tool` allows `DENY NOTE`, `stop` only `DENY`. A failing `before_tool` hook blocks the call, unless `fail = open`. `actum hooks print f.act` prints settings.

## Tests

Lines: `mock`, `call X`, `expect cond`, `expect X fails "code"`. Mock `GET "host/path*"` (each verb), `TOOL "server/tool"`, `RUN "prog"`, `ASK "host"`, `GRPC "host/pkg.Service/Method"`, `LLM`, `READ "path"`, `WRITE "path"`, `KV "key"`, `secret X`, `setting X`, `NOW` and `UUID` (`UUID` may take a list), with `= value` or `fails "code"` (`WRITE` may have neither). Every UPPERCASE step (including `NOW`, `UUID`) needs `mock` (`not_mocked`); write `mock setting X = ...`. Test stores start empty.

## Common mistakes

- `do { "n=" + input.n }` → `do { "n={input.n}" }`.
- `when(..).when(..)` → one `when { c1 => X }`.
- `"token {KEY}"` → `.auth(KEY)` (Bearer) or `.header("X-Key", KEY)`.
- Regexes or literal `{`: use `r"^\d{4}$"` (raw) or `\{`.
- `when(_.name, ..)` → `when(_.name != null, ..)`.
- Only `header` (new names) and `catch("code", X)` (new codes, plus one `catch(X)`) repeat.
- `map(GET(_)).retry(2)` → `map(GET(_).retry(2))`.
- `{x}` directly in a url is one encoded piece (`../`, null, empty refused; leading/host `{x}` is raw). Multi-segment: `GET(catalog, "/f/" + input.path)`.
- Outer value inside `map`: `.as(x)` first.
- `a ?? b` or `a or "x"` → `a.or("x")`. No single quotes, no `;`.
- Null before a text step: `input.x.or("")`.

## CLI

```text
actum run f.act name [key=value ...] [--args '{json}']
actum serve f.act [--http ADDR]
```
