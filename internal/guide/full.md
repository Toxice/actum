## 5. The language

### 5.1 A complete example

```actum
server "todo" {
  description = "A small to-do list that agents can read and update"
  codemode    = true
}

type Task = {id: str, title: str, done: bool, priority: "low" | "high"}

action "add_task" {
  description = "Add a task to the list and return it."
  input {
    title:    str                     "What needs doing"
    priority: "low" | "high" = "low"  "Task priority"
  }
  output = Task
  do {
    input.title.trim()
      .when(_ == "", FAIL("empty_title", "A task needs a title", fix: "pass a non-empty title"))
      .then({id: UUID(), title: _, done: false, priority: input.priority}).as(task)
      .tap(KV("tasks", []).append(task).SAVE("tasks"))
  }
}

action "top_story" {
  description = "Title and link of the top Hacker News story"
  output { title: str, url: str }
  do {
    GET("https://hacker-news.firebaseio.com/v0/topstories.json").retry(3)
      .first()
      .then(GET("https://hacker-news.firebaseio.com/v0/item/{_}.json"))
  }
}

test "an empty title is refused" {
  expect add_task(title: "   ") fails "empty_title"
}
```

`top_story` needs no `.pick("title", "url")`: the output block keeps only the fields it declares (5.8).

### 5.2 The five rules

1. A file is a list of **top-level blocks** with `{ }` **[user]**: `server`, `secret`, `setting`, `type`, `api`, `mcp`, `llm`, `action`, `script`, `hook`, `schedule`, `webhook`, `test`, `use`.
2. An action's body is **one chain** (`do { head.step().option().step() }`), optionally preceded by immutable **`let name = expr`** bindings (`do { let a = ...; ... }`) **[v2.1 Tier 2]**. The value flowing along a chain is `_`. The last expression is the output. There is no `return`, mutable variable, loop, `try`, pipe, lambda, ternary or user-defined function.
3. **UPPERCASE steps do things** (network, programs, store, model, clock, files, logging, failing). They are the only steps that are mocked in tests and the only steps that need permission. **lowercase steps are pure** transforms, or options **[call]**. No exceptions: the store write is `SAVE`, not `save` **[call]**.
4. An **option** changes the step right before it: `GET(u).retry(2).timeout(5s)` **[user]**.
5. A later step reaches an earlier value through a **named step**: `.as(task)`, then `task` or `task.id`. `input.x` is the tool input. That is the whole variable story **[user]**.

**The dot rule [v2.1]:**
- `.name(...)` (with parentheses) or `.when { ... }` is always the next step or an option, from the fixed list in 5.4 (or an action/script call). Users cannot define new built-in steps.
- A dot **without** parentheses (`.field` or `.0`) reads a field or list index on the preceding value — whether a reference (`task.id`), a step call (`GET(u).items.or([])`, `list_tasks().tasks.0.title`), a literal (`{a: 1}.a`), or a parenthesized expression (`(a + b).text()`).
- `.field` raises `null_access` when the preceding value is `null` and is statically checked against known record types; `.get("a.b")` remains the explicit null-safe and dynamic-path step.

### 5.2a Chain semantics [grill]

- **The head of a `do`:** `_` starts as `input` (an empty record when the action has no input). In a `script`, `hook` or Code Mode script, `_` starts as that block's `input` too.
- **Action and script steps never receive `_` implicitly.** Arguments are always named and always explicit: `.then(read_file(path: _))`, never `.read_file()`. A call with a missing required argument is a check error.
- **Order:** steps run left to right; arguments and record-literal fields are evaluated left to right; `and`/`or` short-circuit.
- **Names (`.as`):**
  - scoped to the chain they are made in and to the chains nested inside it, from that point on;
  - cannot be redefined in the same scope (`duplicate_name`);
  - must not clash with an UPPERCASE effect/decision step, `_`, `input`, `caller`, or a declared action, script, hook, api, secret or setting name; lowercase built-in step and option names (`text`, `query`, `model`, `limit`, `first`) are allowed because calls always require `(...)` **[v2.1]**;
  - inside `map`, each item gets its own scope, so parallel items never share a name; a name made inside `map` is not visible after it.
- **`map` and errors:** items start in order, up to the `limit`. If any item fails, no new items start, the items already running finish, and the error of the lowest-index failed item is raised. Results stay in item order, but the **side effects** of parallel items happen in any order; `.limit(1)` makes a `map` run one item at a time, for when the order of stores or writes matters **[grill: found converting the appendix]**. Mocks that return lists (`mock UUID = [...]`) are consumed in item order, not in time order.
- **`retry` and `catch` placement:** `retry` is allowed only directly after an effect step or after that step's other options (`LLM(p).system(s).retry(2)` is fine) (`.map(POST(...).retry(2, safe))`, never `.map(...).retry(...)`, which would repeat writes that already succeeded). `catch` is allowed after an effect step, after `then(...)` and after `map(...)`.
- **`retry(n)`** means n retries after the first try (v1's meaning).
- **Options are a set on their step [grill 2]:** their order does not matter. `timeout` covers each try; `catch` applies after all retries have failed. The same option twice on one step is a check error, except two **[user, 2026-12-22]**: `header(name, value)` may repeat with different names (the same name twice, in any case, is a check error), and `catch("code", X)` may repeat with different codes. `catch(X)` without a code may stand once, next to coded ones, and takes what they do not. An error raised inside a catch's own `X` is not caught by the other catches of that step.

### 5.2b Null rules [grill]

| Case | Result |
|---|---|
| `first() last() min() max()` on an empty list | `null` |
| `sum()` on an empty list | `0` |
| path to a field that is missing on a record (`input.args.command` with no `command`) | `null` |
| path on a name that is null (`task.id` when `task` is null) | `null_access`, fix: "use `.get(id)`, which is null-safe" |
| `get(path)` through a null | `null` |
| `==` / `!=` with null | normal comparison |
| `< <= > >= + - * /` with null | `type_error` at run time |
| `.or(x)` | replaces null with `x`; `a or b` on non-boolean values is a check error with the fix "use `.or()`" |

### 5.3 Grammar (summary)

```ebnf
file      = { block } ;
block     = "use" STRING
          | "secret" UPPER | "setting" UPPER [ "=" literal ]
          | "type" Pascal "=" type
          | ("server"|"action"|"script"|"hook"|"api"|"mcp"|"llm"|"schedule"|"webhook"|"test") STRING "{" body "}" ;
body      = { (attr | fieldblock | doblock | nested | testline) [","|NL] } ;
attr      = ident "=" ( expr | WORD ) ;               (* description = "...", timeout = 20s; WORD: a fixed enum word such as on = before_tool, fail = open *)
nested    = ident [ STRING ] "{" body "}" ;           (* a2a { }, allow { } *)
fieldblock= ("input"|"output") "{" { field [","|NL] } "}" | "output" "=" type ;
field     = ident ":" type [ "=" literal ] [ STRING ] ; (* STRING = description; required in input *)
doblock   = "do" "{" { "let" ident "=" expr NL } expr "}" ; (* single-chain do has no let lines *)
chain     = head { "." (step | ident | INT) } ;       (* newlines before "." are free *)
head      = VERB "(" args ")" | ref | literal | step | "(" expr ")" ; (* a bare step starts from _ *)
step      = ident "(" [ args ] ")" | "when" "{" whenarm { (","|NL) whenarm } "}" ;
whenarm   = (expr | "else") "=>" expr ;
ref       = ("_" | "input" | name | UPPER) { "." (ident | INT) } ;
expr      = chain { binop chain } | "not" expr | "(" expr ")" ;
binop     = "==" | "!=" | "<" | "<=" | ">" | ">=" | "+" | "-" | "*" | "/" | "%" | "and" | "or" ;
args      = arg { "," arg } ;   arg = [ ident ":" ] expr ;
literal   = STRING | NUMBER | DURATION | "true" | "false" | "null" | "[" args "]" | "{" [ (ident | STRING) ":" expr {"," ...} ] "}" ;
mocktarget= VERB STRING | "GRPC" STRING | "ASK" STRING | "TOOL" STRING | "RUN" STRING | "READ" STRING | "WRITE" STRING | "KV" STRING
          | "LLM" | "NOW" | "UUID" | "secret" UPPER | "setting" UPPER ;
type      = "str"|"int"|"float"|"bool"|"any"|"null" | "list<" type ">" | "map<" type ">"
          | "{" ident ":" type {"," ...} "}" | STRING { "|" STRING } | Pascal | type "?" ;   (* optional field: name: T? *)
testline  = "mock" mocktarget ( "=" expr | "fails" STRING ) | "call" chain | "expect" expr | "expect" chain "fails" STRING ;
```

- Comments: `// to end of line`. Strings: `"..."` and `"""..."""`, with `{ref}` interpolation; raw strings `r"..."` and `r"""..."""` take their body verbatim with no escape processing and no `{...}` interpolation **[v2.1]**.
- **Interpolation [v2.1 Tier 2]:** braces hold any pure expression referencing at least one value (no quotes, newlines, UPPERCASE effect/decision steps, options, or action/script calls): `"{input.title}"`, `"{input.n + 1}"`, `"{items.first().title}"`, `"{name.trim().upper()}"`. A secret inside interpolation is a `secret_leak` check error.
- **One record syntax [user, 2026-12-21]:** `name: type` everywhere, in `type` declarations, record types and `input`/`output` blocks: `input { title: str "Note title" }`. Record literals use the same colon: `{id: "p1"}`. Keys that are not identifiers are quoted: `{"Accept": "application/json"}`.
- **Bare names in arguments [user, 2026-12-21]:** field paths and error codes are strings: `get("items.0.name")`, `pick("title", "url")`, `catch("run_failed", X)`. A bare name in an argument is always a reference, so `get(items)` never means two things.
- Names: actions, scripts and hooks are `snake_case` (MCP tool names); types `PascalCase`; secrets and settings `UPPER_CASE`.
- Lexical details, numbers, durations and the type system (gradual checking, boundary validation, extra fields kept on input) are as in v1 §5.2–5.3, except where this section differs.

### 5.4 Built-in steps and options (the whole list)

**Effect steps** (UPPERCASE). They can start a chain, or appear after a dot, or inside `then/tap/map/when`:

| Step | Out | Options |
|---|---|---|
| `GET HEAD OPTIONS DELETE (url)`, `POST PUT PATCH (url, body)`. `url` may be `"/path"` or `api_name, "/path"` (5.6) | parsed JSON when the content type is JSON, else text | retry, timeout, auth, header, query, raw, catch |
| `GRPC("grpcs://host:port/pkg.Service/Method", body)` | response message as a record; server-streaming → list | retry, timeout, auth, header, proto, catch |
| `ASK(agent_url, message)` (A2A client) | final text, or the data part when `.check(T)` follows | timeout, auth, raw, catch (no retry, see 5.12) |
| `TOOL("server/tool", args)` (MCP client) | structured content if the tool sent any, else its text **as text** (call `.json()` to parse) **[grill]** | retry, timeout, catch |
| `RUN(program, [args])` | stdout text; non-zero exit raises `run_failed` | retry, timeout, cwd, stdin, env, catch |
| `LLM(prompt)` | text, or a validated value (see "LLM schema" below) | retry, timeout, system, model, max_tokens, catch |
| `READ(path)`, `WRITE(path, text)` | text | catch |
| `KV(key, default)` | the stored value | — |
| `SAVE(key)` | stores `_`, passes it on | — |
| `NOW()`, `UUID()` | ISO time, id | — |
| `LOG(msg)` | `_` unchanged; a JSON line on stderr | — |
| `FAIL(code, message, fix: "...")` | raises | — |
| `DENY(reason)`, `CONFIRM(reason)`, `REWRITE({...})`, `NOTE(text)` | a hook decision (hooks only, see 5.13) | — |
| any action or script name: `read_file(path: _)` | that action's output | `retry(n, safe)` only (a plain retry could repeat its writes), timeout, catch |

**Options** (lowercase, change the step before them): `retry(n)` / `retry(n, safe)` · `timeout(d)` · `auth(SECRET)` / `auth(basic(U, P))` · `header(name, value)` · `query({...})` · `raw()` · `catch("code", X)` / `catch(X)` · `limit(n)` (after `map`) · `system(s)` `model(m)` `max_tokens(n)` · `cwd(dir)` `stdin(x)` `env({...})` · `proto("./x.proto")`.

- `retry` keeps v1's rules (v1 §5.11) **[grill]**: plain `retry` only for `GET`, `HEAD`, `OPTIONS` and `LLM`; `retry(n, safe)` also retries `POST/PUT/PATCH/DELETE` (with one `Idempotency-Key` on every try), `GRPC`, `TOOL` and `RUN`, where `safe` is the author's statement that the call can be repeated. Transient failures only, same backoff. `ASK` takes no retry: A2A does not promise that a repeated `messageId` is deduplicated, so a retry could run the remote task twice (anti-goal).
- **LLM schema [grill]:** `LLM` asks for JSON when a schema is known: the type in the next `.check(T)`, skipping options, `.as` and `.tap`; or the action's output type when nothing but those follows it. A reply that still does not match after one automatic retry raises `llm_error`. Everywhere else a shape mismatch is `validation_error`.
- **`LLM` models [user, 2026-12-23]:** a model is `vendor/name`, cut at the first `/`; without a `/` it is a Claude model. The model is `.model()` on the step, else `model` of the `server` block, else `ACTUM_MODEL`, else the Claude default. A name built at run time can reach only the vendors below and declared `llm` blocks, and each vendor gets only its own key.

  | Prefix | Key | Address |
  |---|---|---|
  | `claude/`, or none | `ANTHROPIC_API_KEY` | Anthropic's API |
  | `openai/` (ChatGPT's models) | `OPENAI_API_KEY` | OpenAI |
  | `gemini/` | `GEMINI_API_KEY` | Google, in OpenAI's format |
  | `ollama/` | none | `http://localhost:11434` |
  | the name of an `llm` block | its `auth` | its `base`, in OpenAI's format |

  `max_tokens` is 1024 for Claude when not written; the others get a limit only when it is.
- `auth(SECRET)` sends `Authorization: Bearer <value>`; `auth(basic(U, P))` sends basic auth.
- `raw()`: for HTTP, returns `{status, headers, body}` and never raises on status; for `ASK`, returns the whole A2A Task.
- An option in the wrong place (after a pure step, or one that does not apply to the step before) is a check error naming the step it needs.

**Pure steps** (lowercase):
- Flow: `then(X)` replaces `_` with X · `tap(X)` runs X and keeps `_` · `as(name)` names the current value · `when(cond, X, ..., else: Y)` (5.5) · `check(T)` validates, raising `validation_error` with the JSON path.
- Lists: `map(X)` `filter(cond)` `find(cond)` `any(cond)` `all(cond)` `sort_by(X)` `reverse()` `first()` `last()` `last(n)` `take(n)` `len()` `sum()` `min()` `max()` `unique()` `append(x)` `join(sep)` `range(n)` (only as a head).
- Records: `get("path")` (null-safe, e.g. `get("items.0.name")`), `pick("a", "b")`, `omit("a")`, `merge({...})`, `keys()`, `values()`.
- Values: `or(default)` (null → default), `json()` (parses text into a value), `text()` (turns a value into JSON text, or a string unchanged), `trim()` `lower()` `upper()` `split(sep?)` (no argument: split on runs of whitespace, empty strings dropped) `contains(s)` `starts_with(s)` `ends_with(s)` `matches(regex)` `replace(a, b)`.
- `sort_by` orders `null` first, then `false` before `true`, numbers numerically, strings by code point.
- Removed after the review as bloat **[grill]**: `cache`, `abs`, `round`.

Each v1 construct that left was replaced, not dropped: lambdas → chains that start with a step; `??` → `.or()`; `try` → `.catch`; loops and `par` → `map`/`filter`/`range`; `fn` helpers → `script` and `api` blocks; `store.update` → `KV(...)...SAVE(...)` with key locking (5.9).

### 5.5 Branching and lists, without loops or variables

Only four constructs:
- **`when(cond, X)`**, with an optional `else:` argument: the one branch. Mostly a guard: `.when(_ == "", FAIL(...))`.
  - **Several branches [user, 2026-12-21 / v2.1]:** `when` takes either comma-separated pairs with an optional `else:` (`.when(_ == "a", "A", _ == "b", "B", else: "other")`) or the block form `.when { _ == "a" => "A", _ == "b" => "B", else => "other" }` (newline- or comma-separated arms, desugared to the same `when` step). Stray `=>` outside `when { ... }` remains a `parse_error` (`"there are no lambdas"`). All conditions test the same incoming `_`. A `when` directly after another `when` is a check error with the fix "merge them into one `when`". Without this, `.when(..).when(..)` tests the first branch's result, a trap the review found.
  - Without `else`, an unmatched `when` passes `_` on unchanged, so its type is the union of `_` and the branch's type; the checker reports a `type_error` when that union cannot fit the place it flows into **[grill]**.
- **`map(X)`**: ordered; runs in parallel when X has an effect step; `.limit(n)` caps parallel calls (default 8). Inside, `_` is the item. Replaces `for` and `par`.
- **`filter(cond)` / `find(cond)`**.
- **Chains that start with a step** stand in for lambdas: `map(when(_.id == input.id, done))` means "for each item, `_.when(...)`".

**Shadowing:** inside `map/filter/find/sort_by/when`, `_` is the inner value. To reach the outer value, name it with `.as(...)` before. The checker reports `shadowed_value` when an inner chain refers to a field that the inner value's type does not have but the unnamed outer value's type does, and suggests `.as(name)` **[call]**.

### 5.6 Blocks

```actum
server "helpdesk" {
  description = "Helpdesk tools"
  model       = "openai/MODEL"  // the LLM model of the whole program (5.4)
  codemode    = true          // adds the run_script tool
  a2a {                       // serves /.well-known/agent-card.json and an A2A endpoint (5.12)
    action   = triage_ticket
    version  = "1.2.0"
    examples = ["My login is broken"]
  }
}
secret DESKLY_KEY             // from the environment, then .env; usable only in auth(), header(), env() and the auth attribute of api/mcp/llm blocks
setting WATCH_SKU = "sku-1"   // non-secret config; missing with no default = a startup error
api "gh" { base = "https://api.github.com", auth = GITHUB_TOKEN, headers = {...}, timeout = 15s }
mcp "files" { stdio = "npx -y some-server" }      // or http = "https://.../mcp", auth = KEY
llm "groq" { base = "https://api.groq.com/openai/v1", auth = GROQ_KEY }   // any OpenAI-format service
schedule "watch" { every = 30m, action = check_price }   // or at = "09:00 Asia/Jerusalem", cron = "0 9 * * 1"; with = {...}
webhook "/form" { token = FORM_TOKEN, action = create_ticket }
script "nightly" { do { ... } }    // not an MCP tool; callable by name; `actum run f.act nightly`
```

- **The `server` block** is the one-per-file switch that makes the file an MCP server (renamed from v1's `server` line; same meaning). It serves stdio by default and streamable HTTP with `--http`, exactly as v1 §5.15 **[user: no HTTP server code by hand]**.
- **`action "x"`** needs `description`, an `input` block whose fields each carry a description string, and an `output` (`output { ... }` or `output = Type`). An action with no input leaves out `input`. Attributes `timeout = 20s` and `allow { }` sit on the action **[user: descriptions per tool and per input]**.
- **`api "name"`** is a named base URL with its auth, headers and timeout. A path written in the code, as in `GET("/repos/{input.repo}")`, uses the one `api` block of the same `.act` file. `GET(gh, "/repos/{input.repo}")` names the block, which a file with several requires; a path in a file with several or none is a `validation_error`. A URL built only at run time, such as `GET(input.path)` or `GET("{input.path}")`, uses a block only if you name it, as in `GET(gh, input.path)`. The key never goes to another host. A caller's `{...}` value stays one piece of the path (5.7); a bare value joined with `+`, or a path given whole, can still reach other paths of that host. It replaces v1's hand-written client helpers.
- **`llm "name"`** adds a model vendor that accepts OpenAI's chat format. `base` is required and must be `https://`, or `http://` on this computer; `auth` is an optional secret. The name is lower-case letters, digits, `-` and `_`, starting with a letter or digit, and may not be `claude`, `openai`, `gemini` or `ollama`.
- **`schedule`, `webhook`**: v1 behaviour (v1 §5.13–5.14), now as blocks. Schedules run only under `serve --http`; webhooks require a token.
- **`script "name"`** may have `input` and `output` blocks like an action (descriptions optional) **[call, grill 2]**. It is a reusable chain that is not an MCP tool: the v2 replacement for `fn` helpers and for v1 scripts. Its permissions are inferred like an action's. Code Mode cannot call scripts, only actions, so a script's effects cannot leak into the sandbox **[grill]**.
- **One namespace:** actions, scripts and hooks share one set of names, and none may be named after a built-in step or option (`filter`, `retry`) **[grill 2]**.
- **Calls are by named argument only:** `add_note(title: "a", body: "b")`.
- **`use "./other.act"`** imports the other file's types, actions, scripts, `secret` and `setting` declarations, `api`, `mcp` and `llm` blocks. Its `schedule`, `webhook`, `hook` and `test` blocks are ignored with a warning **[grill 2]**. Only the entry file's `server` block counts; a `server` block in a used file is ignored with a warning **[grill]**.
- **`setting` without a default:** `actum check` passes; `serve` and `run` fail at start with `missing_setting` and the variable name **[grill]**.

### 5.7 Permissions, inferred

The checker works out each action's permissions from the code **[call]**:
- a literal host in `GET("https://h/...")`, or an `api` block's base URL → net to that host
- a literal program in `RUN` → run that program
- the literal path prefix of `READ`/`WRITE` before the first `{` → read or write under it; `..` escapes are refused at run time
- a literal `TOOL("files/...")` → that MCP server
- a literal host in `ASK("https://h")` or `GRPC("grpcs://h:443/...")` → net to that host; an A2A card whose interface URL is on another host needs that host in `allow` **[grill 2]**
- any `KV`/`SAVE` → store; any `LLM` → the model

Only a target built at run time needs `allow { net = ["*.deskly.io"], run = ["git"] }` on the action; without it, the runtime refuses the call with `permission_denied` and the exact `allow` line to add. The `allow` keys are `net`, `run`, `read`, `write` and `mcp`. `actum check --json` prints the inferred permission list for each tool, so a human can still review what a file may touch.

**Hardening [grill]:**
- A host is inferred from a literal URL only when the literal reaches the first `/` after the host, or the end of the string, (`"https://api.x.com/{input.p}"`). `"https://api.x.com{input.p}"` infers nothing and needs `allow`, because `input.p = "@evil.com"` would change the host.
- The runtime checks the **final** host of every request against the permission list, including after each redirect. A redirect to a host that is not allowed fails with `permission_denied`.
- With an `api` block, the path argument must start with a single `/`. A path that starts with `//` or holds a scheme (`https://`) is refused at run time.
- In text written directly as the URL of a step, a `{...}` value stays one piece of it, on either side of `+`: in the path it is percent-encoded (`/` becomes `%2F`), and after a `?` it is query-encoded, judged by all that stands before it, earlier values included. A null value, or one holding `../`, is refused in a path, and so is a path segment holding a value that comes out empty, or as `.` or `..` (also written `%2e`, or followed by `;`), with `validation_error` before anything is sent. A value at the very start of the URL, or in the scheme or host, goes in as it is. A bare value joined with `+` is not encoded, which is how several segments are passed, as in `GET(gh, "/files/" + input.path)`. Text inside `when(...)` or built earlier in the chain is not encoded either. A mock matches the decoded path, except that `%2F` and `%25` stay encoded.
- MCP `readOnlyHint` is true only when the action, **and every action and script it calls**, has no write HTTP verb, `GRPC`, `RUN`, `WRITE`, `TOOL`, `SAVE` or `ASK`.

**Known limit [call]:** `RUN` arguments are not path-checked, as in v1. `RUN("pandoc", ["../secret.md"]).cwd("./docs")` still runs. The guide says so; a `path()` argument marker is on the later list.

### 5.8 Types, inputs and outputs

- Input fields: `name type [= default] "description"`. A default makes the field optional in the MCP `inputSchema`; enums become `enum`; the description becomes the field's `description`.
- **The output block is a contract and a projection [call]:** the final value is validated against it and fields it does not declare are dropped, at every depth: inside nested records and inside the items of a `list<T>` **[grill]**. That keeps MCP `outputSchema` honest and removes most `.pick()` calls. `output = any` turns projection off and sends no `outputSchema` (there is no valid object schema for "anything") **[grill]**.
- Non-record outputs are wrapped as `{"result": value}` for MCP, as in v1. Every result is sent as `structuredContent` **plus a text copy** of the same JSON, as the MCP spec recommends and v1 does **[grill]**.

### 5.9 Store

- `KV(key, default)` reads, `SAVE(key)` writes `_` and passes it on. The store file, location and cross-process locking are v1's (v1 §5.8, store details).
- **Atomic read-modify-write [grill]:** `KV(k)` takes a lock on key `k`, and the `SAVE(k)` that follows releases it (or the end of the action, if no `SAVE(k)` comes). So `KV("tasks", []).append(task).SAVE("tasks")` cannot lose an update.
  - The lock is **re-entrant only along the caller's own chain of ancestors**: an action that holds `tasks` and calls `add_task(...)` does not deadlock on itself, but sibling items of a parallel `map` wait for each other like separate calls, so no update is lost **[grill 2]**.
  - The checker warns `lock_held_across_effect` when an effect step that does I/O (`GET`, `RUN`, `LLM`, ...; not `NOW`, `UUID`, `LOG` or `FAIL`) sits between `KV(k)` and `SAVE(k)`, because the lock would be held during a slow call. The fix hint: fetch first, then `KV(...)...SAVE(...)`.
  - The lock lives in the store's existing cross-process lock file, with a lock table per key; the 5-second wait and 30-second stale rules are v1's.
  - Keys built at run time (`"hits:{input.name}"`) are allowed; the checker warns `dynamic_key_lock` when one action holds more than one key at a time, since two actions taking two keys in opposite order could deadlock.
  - A Code Mode script that calls several actions is **not** atomic across them; each action is atomic on its own. The guide says so.

### 5.10 Errors and tests

- Error codes: v1's list plus `a2a_error`, `grpc_error`, `hook_denied`, `missing_setting`, and user codes from `FAIL`. New check warnings: `shadowed_value`, `dynamic_key_lock`, `lock_held_across_effect`, `lock_released_early` (a `KV` in a called block or a `map` item, saved outside it), `grpc_schema_missing`. Error JSON is unchanged: `code, message, fix, where, retryable`.
- `.catch(code, X)` catches that code from the step before; `.catch(X)` catches every code. Inside X, `_` is the error record. `.catch(null)` means "use null". To cover several steps, wrap them in `then(...)` and catch after it.
- Tests are blocks of lines:

```actum
test "create_ticket reports a Deskly failure" {
  mock secret DESKLY_KEY = "t"
  mock POST "api.deskly.io/*" fails "http_error"
  expect create_ticket(subject: "a", body: "b") fails "http_error"
}
```

- Mock targets are exactly the effect steps: `GET/POST/... "host/path*"`, `GRPC "host/pkg.Svc/Method"`, `ASK "host"`, `TOOL "server/tool"` (a record mock stands for `structuredContent`, a string mock for text), `RUN "prog"` (a non-string value is sent as JSON stdout), `LLM`, `READ "path"`, `WRITE "path"` (records what was written; `READ` of the same path in the test returns it), `NOW`, `UUID` (a list = values in order), `KV "key"` (seed), `secret X`, `setting X`. An effect that is not mocked fails with `not_mocked`; `LOG`, `SAVE`, `KV` (the per-test store) and `FAIL` need no mock. A secret that is used but not mocked fails with `missing_secret` only when the step using it runs **[grill 2]**. The store is in memory, per test.
- A test may call actions, scripts and hooks by name. `call X` runs a step for its effect; `expect cond` checks; `expect X fails "code"` replaces v1's seven-line `try`/`catch` pattern **[user complaint, v1]**.

### 5.11 gRPC (calling only)

- `GRPC("grpcs://pay.internal:443/payments.v1.Payments/GetInvoice", {id: input.id})`. `grpc://` is plaintext and is allowed only for localhost unless an `allow` names the host.
- Where the schema comes from, in order: `.proto("./protos/payments.proto")` when given; otherwise **server reflection** (`grpc.reflection.v1`, falling back to `v1alpha`).
- **No network during `check` [grill]:** `actum types --grpc grpcs://host:port` fetches the descriptors by reflection (with `--auth SECRET_NAME` if needed) and stores them in `.actum/grpc/`; `--refresh` replaces them. `actum check` reads only `.proto()` files and that cache, and type-checks the request body against the request message. With neither, check gives a `grpc_schema_missing` warning and the call is validated at run time instead.
- `.proto()` imports resolve relative to the `.proto` file's folder; the well-known types (`google/protobuf/*.proto`) are bundled.
- **JSON mapping [grill]:** messages use the ProtoJSON mapping, with two changes so types line up: 64-bit integers become `int` (not strings) and enums become their name as a string-literal union.
- **Retryable gRPC codes:** `UNAVAILABLE`, `DEADLINE_EXCEEDED` and `RESOURCE_EXHAUSTED`. Any other non-OK status raises `grpc_error` with the status name.
- Unary and server-streaming calls only. Client and bidirectional streaming, and gRPC serving, are not in v2 **[call, accepted by user]**.

### 5.12 A2A (both directions)

Based on the A2A protocol v1.0.0 (a2a-protocol.org, checked 2026-12-21). Version 0.3 is supported next to it, both when calling and when serving, over JSON-RPC and (calling only) HTTP+JSON, because agents such as Gemini CLI speak only 0.3 **[user, 2026-12-22]**. Actum prefers 1.x when a card offers both. No syntax differs, and an error or output looks the same for both versions.

- **Calling:** `ASK("https://agent.example.com", "Summarize {input.url}")`.
  - The runtime fetches `/.well-known/agent-card.json`, picks the first entry of `supportedInterfaces` whose `protocolBinding` it speaks (JSON-RPC or HTTP+JSON), and sends `SendMessage`.
  - `SendMessage` may answer with a **Message** or a **Task** **[grill]**. A Message is final: its parts are the output. A Task that is not final is polled with `GetTask` until a final state or the step timeout.
  - Output: the text parts joined, or with `.check(T)` the first data part, validated. `.raw()` returns the whole Message or Task.
  - States (v1.0 names carry the `TASK_STATE_` prefix): `COMPLETED` gives the output; `FAILED`, `REJECTED`, `CANCELED`, `INPUT_REQUIRED` and `AUTH_REQUIRED` raise `a2a_error` naming the state **[grill]**.
  - No `retry` (5.4).
- **Serving: one action per server [user, 2026-12-21].** An `LLM` router that picks among several actions is on the later list. `server { a2a { action = triage_ticket, version = "1.2.0", tags = [...], examples = [...] } }`. `version` is the agent's own version; the protocol version on each interface is set by the runtime **[grill]**. The card is generated: name, description, version, `supportedInterfaces` from the `--http` address, `capabilities.streaming = false`, and one skill with the action's description. A data part maps to the action input by field name; a lone text part goes to the action's single `str` input. The output becomes a completed Task with one artifact (a data part plus a text copy).
- **Endpoint [grill 2]:** JSON-RPC binding at `POST /a2a` under `serve --http`, next to `/mcp`. It uses the same bearer-token rule as `/mcp` (v1: required when the address is not localhost, `ACTUM_TOKEN`), and the card advertises it as a bearer security scheme. A text part sent to an action without a single `str` input is rejected with an A2A error naming the expected data fields. The card itself is checked by a Go acceptance test, not an Actum `test`.
- **Why one action:** A2A skills are descriptive; the spec has no standard "call skill X". Generic clients from other vendors send plain text, so routing between several skills (by `metadata.skill`) would work only for Actum clients. One action per server works for everyone. More skills need more servers.
- Push notifications and streaming as syntax are on the later list.

### 5.13 Harness hooks

```actum
hook "block_danger" {
  description = "Stop destructive shell commands before they run."
  on    = before_tool            // before_tool | after_tool | stop
  match = "Bash"                 // regex on the tool name
  do {
    input.args.command
      .when(_.matches("rm -rf /|git push --force|DROP TABLE"), DENY("Blocked: {_}"))
  }
}

hook "log_web" {
  description = "Keep a log of every web request the agent makes."
  on    = after_tool
  match = "WebFetch|WebSearch"
  fail  = open                   // a logging problem must never block the agent
  do { KV("web_log", []).append({at: NOW(), tool: input.tool}).last(500).SAVE("web_log") }
}
```

- `input` is the same shape for every harness: `tool`, `args`, `result` (after_tool only), `session`, `cwd`.
- A chain that ends without a decision means "no opinion": the harness carries on as normal.
- **No `ALLOW()` [user, 2026-12-21]:** in Claude Code an "allow" answer skips the user's permission prompt, so a hook could grant the agent permissions (anti-goal 3). Hooks can only tighten, never loosen.
- **`stop` hooks default to `fail = open`, and the runtime returns no opinion without running the chain when the input has `stop_hook_active: true`**, so a broken stop hook can never trap the agent in a loop **[grill 2]**.
- **Fail closed [grill]:** if the hook itself fails at run time (any error that its chain does not `catch`), `actum hook` exits with code 2 and the error on stderr, which Claude Code treats as a block. A normal decision is printed as JSON with exit code 0. `fail = open` on the hook block switches a runtime error to "no opinion", for logging hooks that must never block work.

**Decisions per event [grill]** (target: Claude Code):

| Decision | `before_tool` (PreToolUse) | `after_tool` (PostToolUse) | `stop` (Stop) |
|---|---|---|---|
| `DENY(reason)` | block the call; the reason goes to the model | tell the model the result was rejected, with the reason | keep the agent working, with the reason as its next instruction; ignored when the harness reports the stop hook is already active, so it cannot loop |
| `CONFIRM(reason)` | ask the user | check error | check error |
| `REWRITE({...})` **[user]** | run the call with these arguments instead (merged over `input.args`) | check error | check error |
| `NOTE(text)` | add context for the model | add context for the model | check error |

- `actum hook f.act block_danger` reads the harness's event JSON on stdin and prints the harness's reply. `actum hooks print f.act --target claude-code` prints the `settings.json` snippet to paste; **it never writes settings itself** (project rule: no changes to the user's tool config without asking).
- v2 supports one harness target, Claude Code. The `prompt` and `session_start` events were dropped as bloat **[grill]**; they and other harnesses (Codex, Gemini CLI, Cursor) are on the later list. An `on` value the target cannot map is a check error.
- **Checked against the live Claude Code hooks reference (code.claude.com/docs/en/hooks, 2026-12-21):**
  - `before_tool` → `PreToolUse`, reply in `hookSpecificOutput`: `DENY` = `permissionDecision: "deny"` with `permissionDecisionReason`; `CONFIRM` = `"ask"`; `NOTE` = `additionalContext`.
  - `REWRITE` = `updatedInput` **paired with `"ask"`**: the user sees the changed call and approves it. Pairing it with `"allow"` would skip the prompt, and with no decision auto mode may deny the call, so Actum always sends `"ask"`. `updatedInput` replaces the whole input, so the runtime merges the hook's fields over `input.args` before sending.
  - `after_tool` → `PostToolUse`: `DENY` = top-level `decision: "block"` with `reason`; `NOTE` = `additionalContext`.
  - `stop` → `Stop`: `DENY` = `decision: "block"` with `reason` ("prevents Claude from stopping"); the runtime returns no opinion when the input has `stop_hook_active: true`.
  - **Fail closed** uses the official setting: `actum hooks print` emits `"onFailure": "block"` on every hook without `fail = open` (needs Claude Code v2.1.295 or later; the printed snippet says so). Exit code 2 is kept as a second layer, since a `PreToolUse` call stays blocked on exit 2 whatever the JSON says.
  - The hook snippet uses exec form (`command` plus `args`), so paths with spaces need no quoting, and on Windows `command` points at `actum.exe`.
- **Hooks in tests [call]:** a test calls a hook by name with its input fields, `block_danger(tool: "Bash", args: {command: "rm -rf /"})`, and gets a decision record `{decision, reason?, args?, note?}`, where `decision` is `"deny"`, `"ask"`, `"rewrite"` or `"note"` and `args` is the merged input after a `REWRITE`; or `null` for no opinion. This tests the meaning without the Claude Code JSON; `actum hook` adds that layer, and has its own acceptance test (section 8).
- **Several hooks on one tool:** each hook block becomes its own entry in the settings snippet, and Claude Code combines their answers (a deny from any hook wins). Actum does not merge hooks itself.
- **Guarding Actum's own calls:** inside an Actum server, hooks whose `match` names `server/tool` also guard its outgoing `TOOL(...)` calls. There is no user to ask there, so `DENY` and `CONFIRM` both make the call fail with `hook_denied`; `REWRITE` and `NOTE` apply as above **[grill]**.

### 5.14 Code Mode

`codemode = true` on the `server` block adds the `run_script(code)` tool. The script is exactly a `do` body: one chain that sees this server's actions as steps plus the pure steps. It has no effect steps of its own and no secrets, so it can reach the outside world only through the actions (v1's sandbox, unchanged). Limits: 30 s, 1 MB result, as in v1. The tool description lists each action's typed signature from its input and output blocks. A model writes:

```actum
list_files(dir: "src")
  .filter(_.ends_with(".go"))
  .then(summarize_files(paths: _))
  .filter(_.lines > 300)
  .sort_by(_.lines).reverse().take(5)
```

One call instead of four tool round-trips. A value used twice is named with `.as(...)`.
