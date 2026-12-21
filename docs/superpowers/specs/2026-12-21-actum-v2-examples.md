# Actum v2: example programs (appendix to 2026-12-21-actum-v2-design.md)

All programs here follow the design doc as written, including the [pending] defaults in its section 11 (colons in fields, strings for paths and error codes, multi-branch `when`, interpolation of a name plus no-argument steps). If the user picks a different answer for one of those, these programs change with it. None has been parsed: no v2 parser exists. **The design doc wins wherever they disagree.**

Contents:
1. The 14 programs first drafted by the syntax subagent (v1 examples, github/, the 5 eval tasks), converted to the final syntax after the review.
2. Four programs written after the review for what the drafts did not cover: gRPC, `ASK`, A2A serving, hooks.
3. The two programs from the Haiku learnability probe, kept as written.

## Converted programs (final syntax)

Converted from the drafts on 2026-12-21, following the design doc including the [pending] defaults. Still not parsed: no v2 parser exists. Line counts are the code inside each block.

### notes.act

```actum
server "notes" { description = "Notes tools for agents" }

secret NOTION_KEY

action "add_note" {
  description = "Save a note to Notion. Returns the new note's id."
  input {
    title: str "Note title"
    body:  str "Note text"
  }
  output { id: str "Notion page id" }
  timeout = 20s
  do { POST("https://api.notion.com/v1/pages", input).auth(NOTION_KEY).retry(3, safe) }
}

action "preview_note" {
  description = "Show how a note will read, without saving it."
  input {
    title: str "Note title"
    body:  str "Note text"
  }
  output { line: str "The note as one line" }
  do { {line: "{input.title}: {input.body}"} }
}

test "add_note returns the new id" {
  mock secret NOTION_KEY = "test"
  mock POST "api.notion.com/*" = {id: "p1"}
  expect add_note(title: "a", body: "b").get("id") == "p1"
}

test "add_note reports a Notion failure" {
  mock secret NOTION_KEY = "test"
  mock POST "api.notion.com/*" fails "http_error"
  expect add_note(title: "a", body: "b") fails "http_error"
}

test "preview_note joins title and body" {
  expect preview_note(title: "Hi", body: "there").get("line") == "Hi: there"
}
```

### todo.act

```actum
server "todo" { description = "A small to-do list that agents can read and update" }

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

action "complete_task" {
  description = "Mark a task as done."
  input { id: str "The task id from add_task" }
  output = Task
  do {
    KV("tasks", []).as(stored)
      .find(_.id == input.id)
      .when(_ == null, FAIL("not_found", "No task with id {input.id}", fix: "call list_tasks to see the ids"))
      .merge({done: true}).as(finished)
      .tap(stored.map(when(_.id == input.id, finished)).SAVE("tasks"))
  }
}

action "list_tasks" {
  description = "List tasks, high priority first."
  input { only_open: bool = true "Hide finished tasks" }
  output { tasks: list<Task> "The tasks", summary: str "Counts in one line" }
  do {
    KV("tasks", [])
      .filter(not (input.only_open and _.done))
      .sort_by(_.priority == "low").as(shown)
      .filter(_.priority == "high").as(high)
      .then({tasks: shown, summary: "{shown.len()} tasks, {high.len()} high priority"})
  }
}

test "tasks come back high priority first" {
  mock UUID = ["a", "b"]
  call add_task(title: "Buy milk")
  call add_task(title: "Submit homework", priority: "high")
  expect list_tasks().get("tasks.0.title") == "Submit homework"
  expect list_tasks().get("summary") == "2 tasks, 1 high priority"
}

test "a completed task leaves the open list" {
  mock UUID = ["a"]
  call add_task(title: "Buy milk")
  expect complete_task(id: "a").get("done") == true
  expect list_tasks().get("tasks").len() == 0
  expect list_tasks(only_open: false).get("tasks").len() == 1
}

test "an empty title is refused" {
  expect add_task(title: "   ") fails "empty_title"
}
```

### webhook.act

```actum
server "orders" { description = "Order intake" }

secret ORDERS_TOKEN

action "save_order" {
  description = "Store an order and return how many orders are stored."
  input {
    id:    str   "Order id"
    total: float "Order total"
  }
  output { count: int "Orders stored" }
  do {
    input
      .when(_.total < 0, FAIL("bad_total", "The total of order {input.id} is negative", fix: "send a total of 0 or more"))
      .then(KV("orders", []).append(input).SAVE("orders"))
      .then({count: _.len()})
  }
}

webhook "/orders" { token = ORDERS_TOKEN, action = save_order }

test "save_order counts orders" {
  expect save_order(id: "o1", total: 12.5).get("count") == 1
  expect save_order(id: "o2", total: 3).get("count") == 2
}

test "save_order rejects a negative total" {
  expect save_order(id: "o3", total: -1) fails "bad_total"
}
```

### daily_digest.act

```actum
server "digest" { description = "Daily digest kept in the store" }

type Entry = {at: str, note: str}

action "record_day" {
  description = "Add an entry stamped with the current time and return how many entries exist."
  input { note: str "What happened today" }
  output { count: int "Entries stored" }
  do { KV("entries", []).append({at: NOW(), note: input.note}).SAVE("entries").then({count: _.len()}) }
}

action "read_digest" {
  description = "Return every entry, oldest first."
  output = list<Entry>
  do { KV("entries", []) }
}

schedule "daily" { at = "09:00 Asia/Jerusalem", action = record_day, with = {note: "daily"} }

test "record_day stamps and counts" {
  mock NOW = "2026-01-01T09:00:00Z"
  expect record_day(note: "first").get("count") == 1
  expect record_day(note: "second").get("count") == 2
  expect read_digest().len() == 2
  expect read_digest().get("0.at") == "2026-01-01T09:00:00Z"
  expect read_digest().get("1.note") == "second"
}

test "the store starts empty in every test" {
  expect read_digest().len() == 0
}
```

### extract.act

```actum
server "extractor" { description = "Structured extraction with an LLM" }

type Contact = {name: str, email: str?, company: str?}

action "extract_contact" {
  description = "Pull the contact details of the person out of free text."
  input { text: str "Free text that mentions one person" }
  output = Contact
  do { LLM("Extract the contact from this text:\n{input.text}").system("Answer with the contact only.").retry(2) }
}

test "extract_contact returns a validated record" {
  mock LLM = {name: "Dana Levi", email: "dana@acme.io", company: "Acme"}
  expect extract_contact(text: "Dana Levi from Acme, dana@acme.io").get("name") == "Dana Levi"
  expect extract_contact(text: "Dana Levi from Acme, dana@acme.io").get("company") == "Acme"
}

test "extract_contact fails when the model skips a required field" {
  mock LLM = {email: "dana@acme.io"}
  expect extract_contact(text: "someone") fails "llm_error"
}
```

### mcp_proxy.act

```actum
server "proxy" { description = "Front for another MCP server" }

mcp "files" { stdio = "npx -y @modelcontextprotocol/server-filesystem ./data" }

action "read_note" {
  description = "Read a note through the filesystem MCP server."
  input { path: str "File path inside the shared folder" }
  output = str
  do { TOOL("files/read_file", {path: input.path}).retry(2, safe) }
}

test "read_note returns the remote content" {
  mock TOOL "files/read_file" = "hello"
  expect read_note(path: "a.txt") == "hello"
}

test "read_note surfaces a remote error" {
  mock TOOL "files/read_file" fails "mcp_error"
  expect read_note(path: "missing.txt") fails "mcp_error"
}
```

### csv_clean.act

```actum
server "csv_tools" { description = "CSV cleaning tools" }

type Row = {name: str, email: str, age: int?}

action "clean_csv" {
  description = "Clean a CSV file with the Python script and return its rows."
  input { path: str "CSV file, relative to this folder" }
  output = list<Row>
  do { RUN("python", ["clean.py", input.path]).json() }
}

test "clean_csv parses rows" {
  mock RUN "python" = [{name: "Ada", email: "ada@x.io", age: 36}, {name: "Bo", email: "bo@x.io", age: null}]
  expect clean_csv(path: "in.csv").len() == 2
  expect clean_csv(path: "in.csv").get("0.name") == "Ada"
  expect clean_csv(path: "in.csv").get("1.age") == null
}

test "clean_csv rejects rows of the wrong shape" {
  mock RUN "python" = [{name: "Ada", email: 7}]
  expect clean_csv(path: "in.csv") fails "validation_error"
}

test "clean_csv reports a script failure" {
  mock RUN "python" fails "run_failed"
  expect clean_csv(path: "missing.csv") fails "run_failed"
}
```

### codemode_script.act

```actum
use "./notes.act"
use "./daily_digest.act"

script "record_previews" {
  output = list<int>
  do {
    ["alpha", "beta", "gamma"]
      .map(preview_note(title: _, body: "from a script"))
      .map(record_day(note: _.line).get("count")).limit(1)
      .as(counts)
      .tap(LOG("recorded {counts.len()} entries"))
  }
}

test "preview_note and record_day work through map" {
  mock NOW = "2026-01-01T09:00:00Z"
  expect record_previews() == [1, 2, 3]
  expect read_digest().get("1.note") == "beta: from a script"
}
```

`.limit(1)` makes the second `map` run one item at a time, so the entries are stored in list order and the test can check `1.note`.

### github.act

```actum
server "github" { description = "Simple GitHub MCP tools" }

secret GITHUB_TOKEN

api "gh" {
  base    = "https://api.github.com"
  auth    = GITHUB_TOKEN
  headers = {"Accept": "application/vnd.github+json", "X-GitHub-Api-Version": "2022-11-28"}
  timeout = 15s
}

type Repo = {full_name: str, description: str?, html_url: str, stargazers_count: int, open_issues_count: int, private: bool}
type Issue = {number: int, title: str, state: "open" | "closed", html_url: str, body: str?}
type PullRequest = {number: int, title: str, state: str, html_url: str, draft: bool}

action "get_repo" {
  description = "Fetch summary metadata for a GitHub repository."
  input {
    owner: str "Repository owner or org"
    repo:  str "Repository name"
  }
  output = Repo
  do { GET(gh, "/repos/{input.owner}/{input.repo}").retry(2) }
}

action "list_prs" {
  description = "List pull requests for a repository (open, closed, or all)."
  input {
    owner: str "Repository owner or org"
    repo:  str "Repository name"
    state: "open" | "closed" | "all" = "open" "Which pull requests to list"
  }
  output = list<PullRequest>
  do { GET(gh, "/repos/{input.owner}/{input.repo}/pulls").query({state: input.state}).retry(2) }
}

action "create_repo" {
  description = "Create a new GitHub repository under the authenticated user."
  input {
    name:        str         "New repository name"
    description: str = ""    "Repository description"
    private:     bool = true "Make it private"
  }
  output = Repo
  do { POST(gh, "/user/repos", input).retry(2, safe).timeout(20s) }
}

action "create_empty_file" {
  description = "Create an empty file in a GitHub repository."
  input {
    owner:   str "Repository owner or org"
    repo:    str "Repository name"
    path:    str "File path in the repository"
    message: str = "Add empty file" "Commit message"
  }
  output { path: str "Path in the repo", sha: str "Blob sha", html_url: str "Link to the file" }
  do { PUT(gh, "/repos/{input.owner}/{input.repo}/contents/{input.path}", {message: input.message, content: ""}).retry(2, safe).get("content") }
}

action "list_issues" {
  description = "List issues in a GitHub repository filtered by state."
  input {
    owner: str "Repository owner or org"
    repo:  str "Repository name"
    state: "open" | "closed" = "open" "Issue state"
  }
  output = list<Issue>
  do { GET(gh, "/repos/{input.owner}/{input.repo}/issues").query({state: input.state}).retry(2) }
}

action "create_issue" {
  description = "Create a new issue in a GitHub repository."
  input {
    owner: str "Repository owner or org"
    repo:  str "Repository name"
    title: str "Issue title"
    body:  str = "" "Issue body"
  }
  output = Issue
  do { POST(gh, "/repos/{input.owner}/{input.repo}/issues", {title: input.title, body: input.body}).retry(2, safe) }
}

test "get_repo keeps the declared fields" {
  mock secret GITHUB_TOKEN = "t"
  mock GET "api.github.com/repos/me/app" = {full_name: "me/app", description: null, html_url: "https://github.com/me/app", stargazers_count: 3, open_issues_count: 1, private: true, owner: {login: "me"}}
  expect get_repo(owner: "me", repo: "app").get("stargazers_count") == 3
  expect get_repo(owner: "me", repo: "app").keys().any(_ == "owner") == false
}

test "list_prs sends the state filter" {
  mock secret GITHUB_TOKEN = "t"
  mock GET "api.github.com/repos/me/app/pulls*" = [{number: 7, title: "Fix", state: "closed", html_url: "u", draft: false}]
  expect list_prs(owner: "me", repo: "app", state: "closed").get("0.number") == 7
}

test "create_empty_file returns the content part" {
  mock secret GITHUB_TOKEN = "t"
  mock PUT "api.github.com/repos/me/app/contents/a.txt" = {content: {path: "a.txt", sha: "abc", html_url: "u"}, commit: {sha: "c1"}}
  expect create_empty_file(owner: "me", repo: "app", path: "a.txt").get("sha") == "abc"
}

test "create_issue reports a GitHub failure" {
  mock secret GITHUB_TOKEN = "t"
  mock POST "api.github.com/repos/me/app/issues" fails "http_error"
  expect create_issue(owner: "me", repo: "app", title: "Bug") fails "http_error"
}

test "a bad state is refused before any call" {
  expect list_issues(owner: "me", repo: "app", state: "merged") fails "validation_error"
}
```

### e1_helpdesk.act

```actum
server "helpdesk" { description = "Helpdesk tools" }

secret DESKLY_KEY
secret FORM_TOKEN

action "create_ticket" {
  description = "Create a support ticket. Returns the new ticket's id and status."
  input {
    subject:  str "Ticket subject"
    body:     str "Ticket body"
    priority: "low" | "normal" | "urgent" = "normal" "How urgent the ticket is"
  }
  output { id: str "Ticket id", status: str "Ticket status" }
  do { POST("https://api.deskly.io/v2/tickets", input).auth(DESKLY_KEY).retry(3, safe) }
}

action "get_ticket" {
  description = "Get one support ticket by id."
  input { id: str "Ticket id" }
  output { id: str "Ticket id", status: str "Ticket status" }
  do { GET("https://api.deskly.io/v2/tickets/{input.id}").auth(DESKLY_KEY) }
}

webhook "/form" { token = FORM_TOKEN, action = create_ticket }

test "create_ticket returns id and status" {
  mock secret DESKLY_KEY = "t"
  mock POST "api.deskly.io/*" = {id: "42", status: "open", extra: 1}
  expect create_ticket(subject: "Login broken", body: "Cannot log in") == {id: "42", status: "open"}
}

test "get_ticket returns the ticket" {
  mock secret DESKLY_KEY = "t"
  mock GET "api.deskly.io/*" = {id: "42", status: "open"}
  expect get_ticket(id: "42").get("status") == "open"
}
```

### e2_docconv.act

```actum
server "docconv" { description = "Doc converter" }

action "md_to_html" {
  description = "Convert a Markdown file in ./docs to HTML with pandoc. Returns the HTML and its length."
  input { path: str "File name inside ./docs, for example intro.md" }
  output { html: str "The HTML", length: int "Characters in the HTML" }
  do {
    input.path
      .when(_.contains("..") or _.starts_with("/"), FAIL("bad_path", "Only files inside ./docs", fix: "pass a file name like intro.md"))
      .then(RUN("pandoc", [_, "-t", "html"]).cwd("./docs"))
      .catch("run_failed", FAIL("pandoc_failed", "pandoc could not convert {input.path}", fix: "install pandoc from https://pandoc.org/installing.html and put it on PATH"))
      .then({html: _, length: _.len()})
  }
}

action "word_count" {
  description = "Count the words in a Markdown file in ./docs."
  input { path: str "File name inside ./docs, for example intro.md" }
  output = int
  do { READ("./docs/{input.path}").split().len() }
}

test "md_to_html returns html and length" {
  mock RUN "pandoc" = "<h1>Hi</h1>"
  expect md_to_html(path: "a.md") == {html: "<h1>Hi</h1>", length: 11}
}

test "md_to_html asks for pandoc when it fails" {
  mock RUN "pandoc" fails "run_failed"
  expect md_to_html(path: "a.md") fails "pandoc_failed"
}

test "md_to_html refuses paths outside ./docs" {
  expect md_to_html(path: "../secret.md") fails "bad_path"
}

test "word_count counts words across lines" {
  mock READ "./docs/a.md" = "one two\nthree\n\n  four"
  expect word_count(path: "a.md") == 4
}
```

The `bad_path` guard covers the known limit that `RUN` arguments are not path-checked (design 5.7). `word_count` needs no guard: `READ` refuses `..` escapes by itself.

### e3_price.act

```actum
server "price_watch" { description = "Price watcher" }

setting WATCH_SKU

type Entry = {at: str, price: float}

action "check_price" {
  description = "Fetch the watched product's price and append it to the price history."
  output = Entry
  timeout = 20s
  do {
    GET("https://shop.example.net/api/products/{WATCH_SKU}").retry(2)
      .then({at: NOW(), price: _.price}).as(entry)
      .tap(KV("prices", []).append(entry).last(48).SAVE("prices"))
  }
}

action "price_history" {
  description = "Return the most recent stored prices, newest first."
  input { limit: int = 10 "How many entries to return" }
  output = list<Entry>
  do { KV("prices", []).reverse().take(input.limit) }
}

action "lowest_price" {
  description = "Return the lowest stored price, or null when no price is stored yet."
  output = float?
  do { KV("prices", []).sort_by(_.price).first().get("price") }
}

schedule "watch" { every = 30m, action = check_price }

test "check_price stores the price with its time" {
  mock setting WATCH_SKU = "sku-1"
  mock NOW = "2026-01-01T09:00:00Z"
  mock GET "shop.example.net/api/products/*" = {price: 19.5}
  call check_price()
  expect price_history() == [{at: "2026-01-01T09:00:00Z", price: 19.5}]
}

test "history keeps only the last 48 prices" {
  mock setting WATCH_SKU = "sku-1"
  mock NOW = "2026-01-01T09:00:00Z"
  mock GET "shop.example.net/api/products/*" = {price: 20}
  call range(50).map(check_price())
  expect price_history(limit: 100).len() == 48
}

test "lowest_price is null when nothing is stored" {
  expect lowest_price() == null
}
```

### e4_receipts.act

```actum
server "receipts" { description = "Receipt extraction" }

type Item = {name: str, qty: float, price: float}
type Receipt = {merchant: str, date: str, currency: "USD" | "EUR" | "GBP" | "ILS", total: float, items: list<Item>}

action "extract_receipt" {
  description = "Extract merchant, ISO date, currency, total and line items from receipt text. Fails with total_mismatch when the total differs from the item sum."
  input { text: str "Raw OCR text of a shop receipt" }
  output = Receipt
  do {
    LLM("Extract this shop receipt. Date as an ISO string.\n\n{input.text}").retry(2).check(Receipt).as(r)
      .then(r.total - r.items.map(_.price).sum()).as(gap)
      .when(gap > 0.01 or gap < -0.01, FAIL("total_mismatch", "Total {r.total} does not match the item sum", fix: "check the OCR text"))
      .then(r)
  }
}

test "extract_receipt returns the receipt" {
  mock LLM = {merchant: "Corner Shop", date: "2026-03-04", currency: "EUR", total: 5.5, items: [{name: "Milk", qty: 2, price: 3.0}, {name: "Bread", qty: 1, price: 2.5}]}
  expect extract_receipt(text: "raw ocr text").get("total") == 5.5
}

test "extract_receipt fails on total mismatch" {
  mock LLM = {merchant: "Corner Shop", date: "2026-03-04", currency: "EUR", total: 9.0, items: [{name: "Milk", qty: 2, price: 3.0}]}
  expect extract_receipt(text: "raw ocr text") fails "total_mismatch"
}
```

`.check(Receipt)` right after the `LLM` step (options skipped) is what makes the model answer in JSON; without it the step is followed by `.as`, `.then` and `.when`, and would return text.

### e5_repo.act

```actum
server "repo_assistant" {
  description = "Repo assistant over a workspace filesystem"
  codemode    = true
}

mcp "files" { stdio = "npx -y @modelcontextprotocol/server-filesystem ./workspace" }

action "list_files" {
  description = "List the entries of a workspace directory."
  input { dir: str "Directory inside the workspace" }
  output = list<str>
  do { TOOL("files/list_directory", {path: input.dir}).split("\n") }
}

action "read_file" {
  description = "Read a text file from the workspace."
  input { path: str "File path inside the workspace" }
  output = str
  do { TOOL("files/read_file", {path: input.path}) }
}

action "summarize_files" {
  description = "Return each path with its line count. Reads at most 4 files at once."
  input { paths: list<str> "Workspace file paths" }
  output = list<{path: str, lines: int}>
  do { input.paths.map({path: _, lines: read_file(path: _).split("\n").len()}).limit(4) }
}

test "list_files returns the directory entries" {
  mock TOOL "files/list_directory" = "[FILE] a.md\n[FILE] b.md"
  expect list_files(dir: "docs") == ["[FILE] a.md", "[FILE] b.md"]
}

test "summarize_files counts lines per file" {
  mock TOOL "files/read_file" = "one\ntwo\nthree"
  expect summarize_files(paths: ["a.md", "b.md"]).get("1") == {path: "b.md", lines: 3}
}
```

Inside `map`, the record literal is the head of the item chain; both `_` uses are the item, because `read_file(path: _)` takes `_` as an argument before its own chain starts.

---

## Programs written after the review

These four cover what the drafts above do not. They follow the design doc as written, including the [pending] defaults (colons in fields, strings for paths and codes, multi-branch `when`). Still not parsed: no v2 parser exists.

### billing.act: a gRPC call (23 lines)

```actum
server "billing" { description = "Billing lookups for agents" }

secret PAY_TOKEN

type Invoice = {id: str, amount_cents: int, status: "OPEN" | "PAID" | "VOID"}

action "get_invoice" {
  description = "Look up one invoice in the payments service."
  input { id: str "Invoice id, for example inv_123" }
  output = Invoice
  do {
    GRPC("grpcs://pay.internal:443/payments.v1.Payments/GetInvoice", {id: input.id})
      .auth(PAY_TOKEN).retry(2, safe).timeout(5s)
      .catch("grpc_error", FAIL("invoice_unavailable", "Could not load invoice {input.id}: {_.message}", fix: "check the id, or try again later"))
  }
}

test "get_invoice keeps only the declared fields" {
  mock secret PAY_TOKEN = "t"
  mock GRPC "pay.internal/payments.v1.Payments/GetInvoice" = {id: "inv_1", amount_cents: 1200, status: "PAID", customer: "c9"}
  expect get_invoice(id: "inv_1").get("status") == "PAID"
  expect get_invoice(id: "inv_1").keys().any(_ == "customer") == false
}

test "a gRPC failure becomes invoice_unavailable" {
  mock secret PAY_TOKEN = "t"
  mock GRPC "pay.internal/payments.v1.Payments/GetInvoice" fails "grpc_error"
  expect get_invoice(id: "inv_9") fails "invoice_unavailable"
}
```

Notes: `retry(2, safe)` because plain `retry` covers only GET/HEAD/OPTIONS/LLM. No `.proto()`: the schema comes from `actum types --grpc grpcs://pay.internal:443` and its cache. The second `expect` shows output projection dropping `customer`.

### research_desk.act: asking another vendor's agent over A2A (27 lines)

```actum
server "research_desk" { description = "Asks a partner research agent for page summaries" }

secret PARTNER_KEY

action "summarize_url" {
  description = "Ask the partner research agent to summarize a web page."
  input { url: str "Page to summarize, starting with https://" }
  output { summary: str "A three-sentence summary" }
  do {
    input.url
      .when(not _.starts_with("https://"), FAIL("bad_url", "Only https pages can be summarized", fix: "pass a URL that starts with https://"))
      .then(ASK("https://research.partner.example", "Summarize {input.url} in three sentences.").auth(PARTNER_KEY).timeout(2m))
      .then({summary: _})
  }
}

test "summarize_url returns the agent's text" {
  mock secret PARTNER_KEY = "t"
  mock ASK "research.partner.example" = "The page explains the new tariff rules."
  expect summarize_url(url: "https://news.example/a").get("summary") == "The page explains the new tariff rules."
}

test "a refused task is reported" {
  mock secret PARTNER_KEY = "t"
  mock ASK "research.partner.example" fails "a2a_error"
  expect summarize_url(url: "https://news.example/a") fails "a2a_error"
}

test "plain http is refused before any call" {
  expect summarize_url(url: "http://news.example/a") fails "bad_url"
}
```

Notes: no `retry` on `ASK` (5.12). `.then({summary: _})` turns the text into the declared output record. The third test needs no mocks, because `FAIL` runs before `ASK`.

### triage_agent.act: serving an action to any A2A agent (27 lines)

```actum
server "triage_agent" {
  description = "Sorts support messages into a queue and an urgency"
  a2a {
    action   = triage
    version  = "1.0.0"
    examples = ["My card was charged twice", "How do I export my data?"]
  }
}

type Triage = {queue: "billing" | "account" | "other", urgent: bool}

action "triage" {
  description = "Decide which support queue a message belongs to and whether it is urgent."
  input { message: str "The customer's message, as written" }
  output = Triage
  do {
    LLM("Classify this support message: {input.message}")
      .system("Queues: billing, account, other. Urgent means money was lost or the account is locked.")
  }
}

test "triage returns the model's classification" {
  mock LLM = {queue: "billing", urgent: true}
  expect triage(message: "Charged twice!").get("queue") == "billing"
}

test "a reply of the wrong shape is an llm_error" {
  mock LLM = {queue: "sales"}
  expect triage(message: "Hi") fails "llm_error"
}
```

Notes: `actum serve triage_agent.act --http :8080` serves MCP at `/mcp` and the agent card at `/.well-known/agent-card.json`. A Gemini or ChatGPT agent sending plain text reaches `triage`, because the text part maps to its single `str` input. `LLM` is the last step (options skipped), so it is asked for JSON matching `Triage`.

### guard.act: Claude Code hooks (36 lines)

```actum
hook "block_danger" {
  description = "Stop destructive shell commands before they run."
  on    = before_tool
  match = "Bash"
  do {
    input.args.command.when(
      _.matches("rm -rf /|git push --force"), DENY("Blocked: {_}"),
      _.matches("DROP TABLE|TRUNCATE"),       CONFIRM("This command deletes data: {_}")
    )
  }
}

hook "safer_installs" {
  description = "Add --ignore-scripts to npm installs, and show the user the changed command."
  on    = before_tool
  match = "Bash"
  do {
    input.args.command
      .when(_.starts_with("npm install") and not _.contains("--ignore-scripts"), REWRITE({command: "{_} --ignore-scripts"}))
  }
}

hook "log_web" {
  description = "Keep a log of the last 500 web requests the agent made."
  on    = after_tool
  match = "WebFetch|WebSearch"
  fail  = open
  do { KV("web_log", []).append({at: NOW(), tool: input.tool}).last(500).SAVE("web_log") }
}

test "rm -rf / is denied and DROP TABLE asks" {
  expect block_danger(tool: "Bash", args: {command: "rm -rf /"}).get("decision") == "deny"
  expect block_danger(tool: "Bash", args: {command: "psql -c 'DROP TABLE users'"}).get("decision") == "ask"
  expect block_danger(tool: "Bash", args: {command: "ls"}) == null
}

test "log_web keeps the last 500 entries" {
  mock NOW = "2026-01-01T09:00:00Z"
  mock KV "web_log" = range(500).map({at: "old", tool: "WebFetch"})
  call log_web(tool: "WebSearch", args: {query: "actum"})
  expect KV("web_log", []).len() == 500
  expect KV("web_log", []).last().get("tool") == "WebSearch"
}

test "npm install gets --ignore-scripts" {
  expect safer_installs(tool: "Bash", args: {command: "npm install left-pad"}).get("args.command") == "npm install left-pad --ignore-scripts"
}
```

Notes: `actum hooks print guard.act --target claude-code` prints a `PreToolUse` entry for the first two and a `PostToolUse` entry for `log_web`; the first two get `"onFailure": "block"`, `log_web` does not. `REWRITE` reaches Claude Code as `updatedInput` with `"ask"`, so the user approves the changed command. Tests call a hook by name with its input fields and get the decision record (5.13).

---

## Learnability probe (2026-12-21)

Haiku read only the guide draft and the task text of evals Task 1 and Task 3, then wrote these. Reviewed by hand against the design doc: both are correct except `setting WATCH_SKU = ""`, an invented default that hides a missing setting (the guide draft did not explain settings without a default; fixed). The guide gaps it reported are fixed in the guide draft (operators, `last(n)`, `auth` meaning, webhook token and body, `NOW()` type, `mock KV` and `SAVE`).

### probe_task1.act (helpdesk)

```actum
server "helpdesk" {
  description = "Helpdesk tools for the Deskly support API"
}

secret DESKLY_KEY
secret FORM_TOKEN

action "create_ticket" {
  description = "Create a Deskly support ticket. Returns the new ticket's id and status."
  input {
    subject:  str "Ticket subject"
    body:     str "Ticket text"
    priority: "low" | "normal" | "urgent" = "normal" "How urgent the ticket is"
  }
  output {
    id:     str "Deskly ticket id"
    status: str "Ticket status"
  }
  do { POST("https://api.deskly.io/v2/tickets", input).auth(DESKLY_KEY).retry(3, safe) }
}

action "get_ticket" {
  description = "Get a Deskly ticket by id. Returns its id, subject and status."
  input {
    id: str "Ticket id"
  }
  output {
    id:      str "Deskly ticket id"
    subject: str "Ticket subject"
    status:  str "Ticket status"
  }
  do { GET("https://api.deskly.io/v2/tickets/{input.id}").auth(DESKLY_KEY) }
}

webhook "/form" { token = FORM_TOKEN, action = create_ticket }

test "create_ticket returns the new ticket id" {
  mock secret DESKLY_KEY = "t"
  mock POST "api.deskly.io/v2/tickets" = {id: "42", status: "open"}
  expect create_ticket(subject: "Printer down", body: "Floor 2", priority: "urgent").get("id") == "42"
}

test "create_ticket reports an API failure" {
  mock secret DESKLY_KEY = "t"
  mock POST "api.deskly.io/v2/tickets" fails "http_error"
  expect create_ticket(subject: "a", body: "b") fails "http_error"
}

test "get_ticket returns the ticket status" {
  mock secret DESKLY_KEY = "t"
  mock GET "api.deskly.io/v2/tickets/42" = {id: "42", subject: "Printer down", status: "open"}
  expect get_ticket(id: "42").get("status") == "open"
}
```

### probe_task3.act (price watcher)

```actum
server "price_watcher" {
  description = "Price watcher tools for one shop product"
}

setting WATCH_SKU = ""

action "check_price" {
  description = "Fetch the watched product's price and append it to the stored history with a timestamp."
  output = list<{price: float, at: str}>
  do {
    GET("https://shop.example.net/api/products/{WATCH_SKU}").retry(2)
      .get("price").as(price)
      .then(NOW()).as(at)
      .then(KV("price_history", []))
      .append({price: price, at: at})
      .reverse().take(48).reverse()
      .SAVE("price_history")
  }
}

schedule "watch_price" { every = 30m, action = check_price }

action "price_history" {
  description = "Return the most recent stored prices, newest first."
  input {
    limit: int = 10 "How many entries to return"
  }
  output = list<{price: float, at: str}>
  do {
    KV("price_history", []).reverse().take(input.limit)
  }
}

action "lowest_price" {
  description = "Return the lowest stored price, or null when no price is stored yet."
  output = float?
  do {
    KV("price_history", []).sort_by(_.price).first().get("price")
  }
}

test "check_price appends the fetched price with its timestamp" {
  mock setting WATCH_SKU = "SKU-1"
  mock GET "shop.example.net/api/products/SKU-1" = {price: 19.9}
  mock NOW = "2026-12-21T10:00:00Z"
  mock KV "price_history" = []
  expect check_price().first().get("price") == 19.9
}

test "price_history returns the newest entries first" {
  mock KV "price_history" = [{price: 1.0, at: "t1"}, {price: 2.0, at: "t2"}]
  expect price_history().first().get("price") == 2.0
}

test "lowest_price is null when nothing is stored" {
  mock KV "price_history" = []
  expect lowest_price() == null
}
```
