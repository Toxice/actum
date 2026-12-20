# Actum writability eval: tasks

Spec §8.6. Give the agent only the output of `actum guide` plus one task below. Pass bar: at least 4 of 5 pass `actum check` on the first try, all 5 within two tries (second try sees the error output). The grader then reads the program against the task's "must include" list; a missed item counts as a failed task.

---

## Task 1: Helpdesk tickets (http + secret + retry safe + webhook)

> Build an MCP server called `helpdesk` for the Zendesk-like API at `https://api.deskly.io/v2`. It needs two tools: `create_ticket(subject, body, priority)` where priority is one of low, normal or urgent and defaults to normal, which POSTs to `/tickets` and returns the new ticket's id and status; and `get_ticket(id)` which GETs `/tickets/{id}`. The API key is in the environment variable `DESKLY_KEY` and is sent as a bearer token. Ticket creation must be retried up to 3 times on transient errors without ever creating a duplicate ticket. Also let our web form create tickets by calling a webhook at `/form`, protected by the token in `FORM_TOKEN`. Add a test for each tool.

Must include:
- [ ] `server helpdesk "..."` line; `secret DESKLY_KEY` and `secret FORM_TOKEN`
- [ ] priority typed as `"low" | "normal" | "urgent"` with default `"normal"`
- [ ] every action has a description line and `allow net "api.deskly.io"`
- [ ] `create_ticket` has `retry 3 safe` (not plain `retry 3`)
- [ ] key passed only via `auth: DESKLY_KEY` (no interpolation, no headers string building)
- [ ] `webhook "/form" do create_ticket token FORM_TOKEN`
- [ ] tests use `mock http.post` / `mock http.get` and `mock secret`
- [ ] return types declared (record with id and status)

---

## Task 2: Document converter (run a CLI program)

> Build an MCP server called `docconv` with a tool `md_to_html(path)` that converts a Markdown file in the `./docs` folder to HTML by running `pandoc <path> -t html`, and returns the HTML text and its length in characters. Add a second tool `word_count(path)` that reads the file directly and returns the number of words. If pandoc fails, the tool should return a clear error that tells the user to install pandoc. Add tests that do not need pandoc installed.

Must include:
- [ ] `allow run "pandoc"` on `md_to_html`; `allow read "./docs"` on both tools that read files
- [ ] `run("pandoc", [path, "-t", "html"])` with args as a list (no shell string)
- [ ] return type is a record, e.g. `{html: str, length: int}`
- [ ] `word_count` uses `fs.read` and string methods (`split`, `len`)
- [ ] `try { } catch e { }` around `run` that re-raises with `fail("...", "...", fix: "Install pandoc ...")`, or equivalent
- [ ] test with `mock run "pandoc" -> {code: 0, out: ..., err: ""}`
- [ ] a second test that mocks `run` with `fail(...)` and checks the error path

---

## Task 3: Price watcher (schedule + store)

> Write an Actum automation that checks the price of a product every 30 minutes by GETting `https://shop.example.net/api/products/{sku}` (the JSON has `price` as a number) for the SKU in the setting `WATCH_SKU`. It keeps the last 48 prices with their timestamps in the key-value store. Expose an MCP tool `price_history(limit)` (default 10) returning the most recent entries, and a tool `lowest_price()` returning the lowest stored price or null when nothing is stored yet. Retry the GET twice on network errors. Add tests.

Must include:
- [ ] `every 30m do ...` calling an action that fetches and stores
- [ ] `env("WATCH_SKU", ...)` used for the SKU (not `secret`)
- [ ] fetch action has `allow net "shop.example.net"`, `allow store`, and `retry 2` (no `safe` needed for a GET)
- [ ] `store.update` used for append-and-trim (read-modify-write), list sliced to 48
- [ ] `time.now()` for timestamps
- [ ] `lowest_price` returns `float?` and handles the empty case
- [ ] tests use `mock http.get`, `mock time`, `mock env`, and rely on the per-test store

---

## Task 4: Receipt extractor (llm with `as T`)

> Build an MCP server called `receipts` with a tool `extract_receipt(text)` that takes the raw OCR text of a shop receipt and uses the LLM to return structured data: merchant name, date as an ISO string, currency (one of USD, EUR, GBP, ILS), total as a number, and a list of line items each with a name, quantity and price. If the model's total does not match the sum of the line items within 0.01, fail with an error code `total_mismatch`. Add one test for the happy path and one for the mismatch.

Must include:
- [ ] named types, e.g. `type Item = {name: str, qty: int, price: float}` and a `Receipt` type with `currency: "USD" | "EUR" | "GBP" | "ILS"` and `items: list<Item>`
- [ ] `allow llm` on the action
- [ ] `llm.ask(..., as: Receipt)` (not a manual `json.parse`)
- [ ] item sum computed with `map(...)` and `sum()` or a loop
- [ ] `fail("total_mismatch", "...", fix: "...")` with a `snake_case` code
- [ ] tests use `mock llm -> {...}`; mismatch test catches the error with `try`/`catch` and checks `e.code`

---

## Task 5: Repo assistant (MCP client + codemode + par)

> Build an MCP server called `repo_assistant` that talks to an existing filesystem MCP server started with `npx -y @modelcontextprotocol/server-filesystem ./workspace`. Provide tools `list_files(dir)` and `read_file(path)` that call that server's `list_directory` and `read_file` tools, and a tool `summarize_files(paths)` that reads several files in parallel (at most 4 at a time) and returns each path with its line count. Turn on Code Mode so a model can chain these tools in one script. Add tests that do not start the real filesystem server.

Must include:
- [ ] `server repo_assistant "..." codemode`
- [ ] `mcp fs_server = stdio "npx -y @modelcontextprotocol/server-filesystem ./workspace"` (any snake_case name)
- [ ] each tool has `allow mcp "<name>"` matching the declaration
- [ ] remote calls written as `<name>.list_directory({path: dir})` / `<name>.read_file({path})`
- [ ] `par(paths, (p) => ..., limit: 4)`; lambda returning a record wrapped in parens `({...})`
- [ ] return type `list<{path: str, lines: int}>`
- [ ] tests use `mock mcp <name>.read_file -> ...` and `mock mcp <name>.list_directory -> ...`
