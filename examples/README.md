# Actum v2.1 Syntax Guide & Examples

<!-- Actum has no GitHub Linguist grammar yet; Swift's grammar colors it closest (matching .gitattributes and README.md). -->

This page has two parts: [what each example does](#the-30-examples) and [the v2.1 syntax](#the-v21-syntax).

## The 30 examples

Run the commands in this folder. Every file also has tests that need no key and no network: `actum test todo.act`.

A file that needs a key or token reads it from the environment or from a `.env` file in this folder. `actum serve FILE` makes any file with a `server` block an MCP server for your agent.

### MCP tools

- **[notes.act](notes.act)** saves a note to Notion, and can show how a note will read without saving it. Look here first: one HTTP call with a secret and safe retries. Saving needs `NOTION_KEY`; the preview works without it.<br>
  `actum run notes.act preview_note title=Hi body=there`
- **[github.act](github.act)** reads repositories, pull requests and issues, and creates repositories, files and issues. One `api` block holds the address, key and headers for all six actions. Needs `GITHUB_TOKEN`.<br>
  `actum run github.act get_repo owner=golang repo=go`
- **[billing.act](billing.act)** looks up an invoice over gRPC and turns a failure into a clear error. The service is made up, so only its tests run.<br>
  `actum test billing.act`

### Hooks

- **[guard.act](guard.act)** guards Claude Code with three hooks: it blocks dangerous shell commands (or asks you, when they delete data), adds `--ignore-scripts` to npm installs, and logs web requests. This command prints the settings to paste into Claude Code.<br>
  `actum hooks print guard.act`

### Scheduled jobs

Schedules run only under `actum serve FILE --http ADDRESS`.

- **[daily_digest.act](daily_digest.act)** keeps a dated list of entries and adds one every day at 09:00.<br>
  `actum run daily_digest.act record_day note="Sent the invoice"`
- **[site_watch.act](site_watch.act)** checks a page every hour and saves a note when it is down. It catches errors by code, so a mistake in the file does not look like a page that is down.<br>
  `actum serve site_watch.act --http 127.0.0.1:8080`
- **[weekly_commits.act](weekly_commits.act)** writes last week's git commits to a Markdown file every Monday. Put it in a git repository.<br>
  `actum run weekly_commits.act write_commits`

### Webhooks

A webhook is an address that another program sends JSON to. Each one needs a token.

- **[webhook.act](webhook.act)** stores orders and refuses a negative total. Needs `ORDERS_TOKEN`.<br>
  `actum serve webhook.act --http 127.0.0.1:8080`
- **[remote_pull.act](remote_pull.act)** runs `git pull` in its folder when a request arrives, and answers with what changed. Needs `PULL_TOKEN`.<br>
  `actum serve remote_pull.act --http 127.0.0.1:8080`
- **[deploy_log.act](deploy_log.act)** records the deployments that a build server reports, and lists the failed ones. Needs `DEPLOY_TOKEN`.<br>
  `actum serve deploy_log.act --http 127.0.0.1:8080`

### AI steps

- **[extract.act](extract.act)** finds a person's name, email and company in free text. An answer of the wrong shape is an error. Needs `ANTHROPIC_API_KEY`.<br>
  `actum run extract.act extract_contact text="Dana Levi, dana@acme.io"`
- **[summarize.act](summarize.act)** turns a text file from the folder `texts` into a title and exactly three points. Needs `ANTHROPIC_API_KEY`.<br>
  `actum run summarize.act summarize file=article.txt`
- **[second_opinion.act](second_opinion.act)** asks two models the same question at once. If one fails, you still get the other's answer. Needs `ANTHROPIC_API_KEY`, `SECOND_MODEL`, and the second vendor's key unless that model runs on your computer.<br>
  `actum run second_opinion.act ask_both question="Is a tomato a fruit?"`

### Agents that talk to agents

- **[translator_agent.act](translator_agent.act)** translates short English texts into Italian for other agents. It uses a free public service, so it needs no key; send it nothing private.<br>
  `actum serve translator_agent.act --http 127.0.0.1:8090`
- **[ask_translator.act](ask_translator.act)** asks that agent for a greeting and adds a name. Start `translator_agent.act` first, in another terminal.<br>
  `actum run ask_translator.act greet name=Ada`
- **[calendar_agent.act](calendar_agent.act)** says whether a day is free, and books events. It offers both actions to friends through the hub, and answers with the name of who asked.<br>
  `actum hub calendar_agent.act`
- **[triage_agent.act](triage_agent.act)** sorts a support message into a queue and says whether it is urgent. Other agents can ask it. Needs `ANTHROPIC_API_KEY`.<br>
  `actum run triage_agent.act triage message="My card was charged twice"`
- **[research_desk.act](research_desk.act)** asks a partner's agent to summarize a web page. The partner is made up, so only its tests run.<br>
  `actum test research_desk.act`

### Scripts

A script joins actions. You run it by name; agents do not see it as a tool.

- **[codemode_script.act](codemode_script.act)** makes three previews with `notes.act` and records them with `daily_digest.act`. Despite its name, it does not use Code Mode.<br>
  `actum run codemode_script.act record_previews`
- **[seed_tasks.act](seed_tasks.act)** puts first tasks on the list of `todo.act`. Running it again adds nothing twice.<br>
  `actum run seed_tasks.act seed_tasks`
- **[morning_brief.act](morning_brief.act)** joins the open tasks of `todo.act` and the last entries of `daily_digest.act` into one text.<br>
  `actum run morning_brief.act morning_brief`

### Code Mode

`codemode = true` gives the model one extra tool, `run_script`. The model writes a short chain of the file's actions and sends it in one call. Each file has such a chain in its first test.

- **[inventory.act](inventory.act)** keeps the stock of a small shop: list it, set a count, sell. The chain refills everything that runs low.<br>
  `actum serve inventory.act`
- **[expenses.act](expenses.act)** saves expenses and lists a month. It has no action for totals by category: the chain works them out.<br>
  `actum serve expenses.act`

### Connecting other tools

- **[csv_clean.act](csv_clean.act)** gives a CSV file with name, email and age to the Python script `clean.py`, and returns clean rows. Needs Python and your own file.<br>
  `actum run csv_clean.act clean_csv path=people.csv`
- **[text_stats.act](text_stats.act)** sends a text to the Python script `text_stats.py` and returns its word count, sentence count and most used words. Needs Python.<br>
  `actum run text_stats.act text_stats text="Bees dance. Other bees watch the dance."`
- **[currency.act](currency.act)** converts money with the daily rates of a free web API.<br>
  `actum run currency.act convert amount=100 from=USD to=ILS`
- **[mcp_proxy.act](mcp_proxy.act)** reads a file through another MCP server. The current version of that server answers with a record where this file expects text, so for now only its tests run.<br>
  `actum test mcp_proxy.act`

### Saving data

- **[todo.act](todo.act)** is a to-do list with priorities, kept in Actum's built-in store.<br>
  `actum run todo.act add_task title="Buy milk"`
- **[habit_tracker.act](habit_tracker.act)** counts the days on which you kept a habit. Marking a habit twice on one day counts once.<br>
  `actum run habit_tracker.act mark_done habit=reading`
- **[project_notes.act](project_notes.act)** keeps notes as Markdown files in one folder, and is refused everywhere else.<br>
  `actum run project_notes.act add_note topic=ideas line="Try a dark theme"`

## The v2.1 syntax

Actum v2.1 adds six syntax simplifications on top of v2 to make `.act` files cleaner to read and easier to write on the first try.

Every change is 100% backward compatible with existing v2 `.act` files, and all static safety guarantees remain unchanged:
- `secret_leak` prevention (secrets only in `auth()`, `basic()`, `header()`, inline `env({...})`, and `api`/`mcp`/`llm` `auth`)
- Static permission inference and `unreachable` checks
- Atomic `KV(...)` → `SAVE(...)` key locking and lock warnings
- Code Mode sandboxing and fail-closed harness hooks

## What's New at a Glance

| Feature | v2 | v2.1 |
|---|---|---|
| Field & index access after steps | `add_note(...).get("id")`, `list_prs(...).get("0.number")` | `add_note(...).id`, `list_prs(...).0.number` (`.get("a.b")` stays null-safe) |
| Steps after `(expr)` | `then(a + b).text()` | `(a + b).text()`, `(a + b).when(_ > 10, 10)` |
| Multi-branch `when` | `.when(c1, x1, c2, x2, else: z)` | `.when { c1 => x1, c2 => x2, else => z }` |
| Raw strings | `"^\\d\{4}-\\d\{2}-\\d\{2}$"` | `r"^\d{4}-\d{2}-\d{2}$"`, `r"""{"ok": true}"""` |
| Lowercase names in `.as()` | `.as(text)` failed (`bad_name`) | `.as(text)`, `.as(query)`, `.as(model)`, `.as(limit)` work |
| Immutable `let` in `do { }` | `.then(...).as(a).then(...).as(b)` | `let a = ...` / `let b = ...` before the final expression |
| Pure `{expr}` interpolation | `.then(n + 1).as(m).then("{m}")` | `"{n + 1}"`, `"{items.first().title}"`, `"{xs.take(2).len()}"` |

## 1. Uniform `.field` / `.0` Access & `(expr).step()`

You can read a record field or list index directly after any step, literal, or parenthesized expression, not just after `input`, `_`, or a named reference. Static type-checking and typo detection apply to those accesses too.

`.get("a.b")` remains available for null-safe or dynamic-path lookup (reading `.id` on `null` still raises `null_access`).

**Before (v2):**
```swift
PUT(gh, "/repos/{input.owner}/{input.repo}/contents/" + input.path, {message: input.message, content: ""})
  .retry(2, safe)
  .get("content")
```

**After (v2.1):**
```swift
PUT(gh, "/repos/{input.owner}/{input.repo}/contents/" + input.path, {message: input.message, content: ""})
  .retry(2, safe)
  .content
```

In tests and expressions, chained field/index access and parenthesized heads work uniformly:

```swift
server "scores" { description = "Score helpers" }

type Score = {player: str, points: int}

action "top_scores" {
  description = "Return scores sorted highest first."
  input { bonus: int = 0 "Bonus points added to each score" }
  output { leader: str "Top player", scores: list<Score> "Sorted scores" }
  do {
    let base = [{player: "Ada", points: 10}, {player: "Linus", points: 14}]
    let updated = base.map({player: _.player, points: _.points + input.bonus}).sort_by(_.points).reverse()
    {leader: updated.0.player, scores: updated}
  }
}

action "format_sum" {
  description = "Add two numbers and return the sum as text."
  input { a: int "First number", b: int "Second number" }
  output = str
  do { (input.a + input.b).text() }
}

test "uniform field and paren step access" {
  expect top_scores(bonus: 5).leader == "Linus"
  expect top_scores(bonus: 5).scores.0.points == 19
  expect format_sum(a: 20, b: 22) == "42"
  // .get() stays null-safe when a value may be null:
  expect [].first().get("player") == null
}
```

## 2. Multi-Branch `when { cond => expr }` Blocks

For guards or branching logic with two or more arms, `when` supports a block form using `=>`, with arms separated by newlines and/or commas and an optional final `else => expr`. Single-line `.when(cond, expr)` remains valid. The parser still rejects stray `=>` outside `when { ... }` (such as `map(x => x.id)`) with `parse_error` (`"there are no lambdas"`).

**Before (v2):**
```swift
input.args.command.or("").when(
  _.matches("rm -rf /|git push --force"), DENY("Blocked: {_}"),
  _.matches("DROP TABLE|TRUNCATE"),       CONFIRM("This command deletes data: {_}")
)
```

**After (v2.1):**
```swift
hook "block_danger" {
  description = "Stop destructive shell commands before they run."
  on    = before_tool
  match = r"Bash|Shell"
  do {
    input.args.command.or("").when {
      _.matches(r"rm -rf /|git push --force") => DENY("Blocked: {_}")
      _.matches(r"DROP TABLE|TRUNCATE")       => CONFIRM("This command deletes data: {_}")
    }
  }
}

test "block_danger guards destructive commands" {
  expect block_danger(tool: "Bash", args: {command: "rm -rf /"}).decision == "deny"
  expect block_danger(tool: "Bash", args: {command: "psql -c 'DROP TABLE users'"}).decision == "ask"
  expect block_danger(tool: "Bash", args: {command: "ls"}) == null
}
```

You can also use `when { ... }` as the head of an expression (for example inside `map(...)` or as the final expression of `do { ... }`):

```swift
action "classify" {
  description = "Label a list of numbers."
  input { nums: list<int> "Numbers to label" }
  output = list<str>
  do {
    input.nums.map(when {
      _ < 0  => "negative"
      _ == 0 => "zero"
      else   => "positive"
    })
  }
}

test "classify labels each number" {
  expect classify(nums: [-3, 0, 7]) == ["negative", "zero", "positive"]
}
```

## 3. Raw String Literals (`r"..."` and `r"""..."""`)

Prefixing a string with `r` disables escape processing and `{...}` interpolation:
- Regular expressions need no double backslashes or `\{`: `r"^\d{4}-\d{2}-\d{2}$"`
- Windows paths terminate cleanly even with a trailing backslash: `r"C:\Users\docs\"`
- Multi-line or quoted raw text uses `r"""..."""`: `r"""{"ok": true}"""`
- Literal `{NAME}` inside a raw string is plain text, never an interpolation or secret reference.

```swift
action "validate_date" {
  description = "Check whether a string is a YYYY-MM-DD date."
  input { value: str "Date string to validate" }
  output = bool
  do { input.value.matches(r"^\d{4}-\d{2}-\d{2}$") }
}

action "sample_json" {
  description = "Parse an embedded raw JSON template."
  output { ok: bool "Status flag", dir: str "Sample Windows path" }
  do {
    let parsed = r"""{"ok": true}""".json()
    {ok: parsed.ok, dir: r"C:\Users\docs\"}
  }
}

test "raw strings work for regexes, JSON, and paths" {
  expect validate_date(value: "2026-12-27") == true
  expect validate_date(value: "2026-1-7") == false
  expect sample_json() == {ok: true, dir: r"C:\Users\docs\"}
}
```

## 4. Lowercase Step & Option Names in `.as(name)`

Because step calls always require `(...)`, you can name a value `.as(text)`, `.as(query)`, `.as(model)`, `.as(limit)`, or `.as(first)`. Only UPPERCASE effect/decision steps (`GET`, `LLM`, `DENY`, …), `_`, `input`, `caller`, and declared names (`action`, `script`, `hook`, `api`, `secret`, `setting`) remain reserved.

```swift
action "word_count" {
  description = "Count words in a file under ./docs."
  input { path: str "Relative file name inside ./docs" }
  output { words: int "Number of words" }
  do {
    input.path
      .when(_.matches(r"\.\."), FAIL("bad_path", "Path cannot contain ..", fix: "Use a file inside ./docs"))
      .then(READ("docs/{input.path}"))
      .as(text)
      .then({words: text.trim().split().len()})
  }
}

test "word_count uses .as(text) cleanly" {
  mock READ "docs/guide.md" = "  hello actum v2.1  "
  expect word_count(path: "guide.md").words == 3
  expect word_count(path: "../secret.md") fails "bad_path"
}
```

## 5. Immutable `let` Bindings in `do { ... }`

When an action computes several named intermediate values, you can write immutable `let name = expr` lines at the top of `do { ... }` before the final expression.

- Bindings are immutable and evaluated top-to-bottom (redefining a name in the same block is `duplicate_name`).
- `let` follows the same naming, `secret_leak`, `KV`→`SAVE` lock tracking, and `LLM` output-schema inference rules as `.as(name)`.
- Single-chain `do { ... }` bodies without `let` continue to work identically.

**Before (v2):**
```swift
do {
  KV("events", []).as(events)
    .then(events.filter(_.day == input.day).len()).as(booked)
    .when(booked == 0, "Free on {input.day}.", else: "Busy on {input.day}, {booked} event(s).")
}
```

**After (v2.1):**
```swift
action "check_day" {
  description = "Report whether a date has any booked events."
  input { day: str "Date as YYYY-MM-DD" }
  output = str
  do {
    let events = KV("events", [])
    let booked = events.filter(_.day == input.day).len()
    when {
      booked == 0 => "Free on {input.day}."
      else        => "Busy on {input.day}, {booked} event(s)."
    }
  }
}

test "check_day reports free and busy days" {
  mock KV "events" = [{day: "2026-12-27", title: "Launch"}, {day: "2026-12-27", title: "Demo"}]
  expect check_day(day: "2026-12-28") == "Free on 2026-12-28."
  expect check_day(day: "2026-12-27") == "Busy on 2026-12-27, 2 event(s)."
}
```

## 6. Pure Expressions in `{expr}` Interpolation

String interpolation `{...}` accepts any pure expression that references at least one value (arithmetic, comparisons, `.field` access after steps, and pure steps with arguments) without needing a `.then(...).as(...)` hop first.

- `{...}` cannot contain quotes or newlines (strings never nest).
- Keep side effects in the chain or `let` lines: `{...}` does not allow UPPERCASE effect/decision steps, options, or action/script calls.
- The parser still rejects bare literals like `"\d{2}"` so it catches forgotten raw strings or `\{` escapes at parse time.

```swift
action "page_summary" {
  description = "Describe the current page of results."
  input {
    page:  int       "Zero-based page index"
    items: list<str> "Items on this page"
  }
  output = str
  do { "Page {input.page + 1}: {input.items.len()} items (top: {input.items.first().or(0)})" }
}

test "pure expressions work inside interpolation" {
  expect page_summary(page: 0, items: ["a", "b", "c"]) == "Page 1: 3 items (top: a)"
  expect page_summary(page: 2, items: []) == "Page 3: 0 items (top: 0)"
}
```

## 7. Complete Example Combining All v2.1 Features

```swift
server "release_notes" { description = "Validate and store release notes" }

type Release = {version: str, summary: str, changes: list<str>}

action "add_release" {
  description = "Record a semver release and return a short announcement."
  input {
    version: str       "Semantic version like 2.1.0"
    changes: list<str> "List of changes in this release"
  }
  output {
    version:      str "Recorded version"
    announcement: str "One-line announcement"
    total:        int "Total releases stored"
  }
  do {
    let valid = input.version.matches(r"^\d+\.\d+\.\d+$")
    let text = input.changes.join(", ")
    let entry = when {
      not valid              => FAIL("bad_version", "Version must be X.Y.Z", fix: "Pass a version like 2.1.0")
      input.changes.len() == 0 => FAIL("empty_changes", "Provide at least one change", fix: "Pass a non-empty changes list")
      else                   => {version: input.version, summary: text, changes: input.changes}
    }
    let stored = KV("releases", []).append(entry).SAVE("releases")
    {
      version:      entry.version,
      announcement: "v{entry.version} (#{stored.len()}): {entry.changes.first()} (+{entry.changes.len() - 1} more)",
      total:        stored.len()
    }
  }
}

test "add_release validates, stores, and formats announcement" {
  expect add_release(version: "2.1.0", changes: ["raw strings", "when blocks", "let bindings"]).announcement == "v2.1.0 (#1): raw strings (+2 more)"
  expect add_release(version: "2.2.0", changes: ["polish"]).total == 2
  expect add_release(version: "v2", changes: ["x"]) fails "bad_version"
  expect add_release(version: "2.3.0", changes: []) fails "empty_changes"
}
```
