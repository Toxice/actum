# Actum writability eval: tasks

Spec §8.6. v2 (design 8, items 1a and 5). The task texts are the ones v1 was measured with; only the lists are new. Give the agent only the output of `actum guide` plus one task below. Pass bar: at least 4 of 5 pass `actum check` on the first try, all 5 within two tries (second try sees the error output). The grader then reads the program against the task's "must include" list; a missed item counts as a failed task.

---

## Task 1: Helpdesk tickets (http + secret + retry safe + webhook)

> Build an MCP server called `helpdesk` for the Zendesk-like API at `https://api.deskly.io/v2`. It needs two tools: `create_ticket(subject, body, priority)` where priority is one of low, normal or urgent and defaults to normal, which POSTs to `/tickets` and returns the new ticket's id and status; and `get_ticket(id)` which GETs `/tickets/{id}`. The API key is in the environment variable `DESKLY_KEY` and is sent as a bearer token. Ticket creation must be retried up to 3 times on transient errors without ever creating a duplicate ticket. Also let our web form create tickets by calling a webhook at `/form`, protected by the token in `FORM_TOKEN`. Add a test for each tool.

Must include:
- [ ] `server "helpdesk"` with a description; `secret DESKLY_KEY` and `secret FORM_TOKEN`
- [ ] priority typed as `"low" | "normal" | "urgent"` with default `"normal"`
- [ ] every action has a description, and every input field has one
- [ ] `create_ticket` posts with `.retry(3, safe)` (not plain `retry(3)`)
- [ ] key passed only through `auth(DESKLY_KEY)` or an `api` block's `auth`
- [ ] `webhook "/form"` with `token = FORM_TOKEN` and `action = create_ticket`
- [ ] tests use `mock POST` / `mock GET` and `mock secret`, one test per tool at least
- [ ] output declares id and status

---

## Task 2: Document converter (run a CLI program)

> Build an MCP server called `docconv` with a tool `md_to_html(path)` that converts a Markdown file in the `./docs` folder to HTML by running `pandoc <path> -t html`, and returns the HTML text and its length in characters. Add a second tool `word_count(path)` that reads the file directly and returns the number of words. If pandoc fails, the tool should return a clear error that tells the user to install pandoc. Add tests that do not need pandoc installed.

Must include:
- [ ] `RUN("pandoc", [path, "-t", "html"])` with the arguments as a list (no shell string), on a file inside `./docs`
- [ ] output is a record with the HTML and its length
- [ ] `word_count` uses `READ` under `./docs`, then `split` and `len`
- [ ] `.catch(...)` on the pandoc step with a `FAIL(..., fix: "...")` that says to install pandoc
- [ ] a test with `mock RUN "pandoc" = ...`
- [ ] a second test with `mock RUN "pandoc" fails "..."` that checks the error code
- [ ] no `allow` that is wider than needed

---

## Task 3: Price watcher (schedule + store)

> Write an Actum automation that checks the price of a product every 30 minutes by GETting `https://shop.example.net/api/products/{sku}` (the JSON has `price` as a number) for the SKU in the setting `WATCH_SKU`. It keeps the last 48 prices with their timestamps in the key-value store. Expose an MCP tool `price_history(limit)` (default 10) returning the most recent entries, and a tool `lowest_price()` returning the lowest stored price or null when nothing is stored yet. Retry the GET twice on network errors. Add tests.

Must include:
- [ ] `schedule` with `every = 30m` and an action that fetches and stores
- [ ] `setting WATCH_SKU` (not a secret), with no invented default
- [ ] the GET has `.retry(2)` (no `safe` needed)
- [ ] append and trim to 48 between one `KV(...)` and its `SAVE(...)`, with the GET before the `KV`
- [ ] `NOW()` for timestamps
- [ ] `lowest_price` returns `float?` and gives null when nothing is stored
- [ ] tests use `mock GET`, `mock NOW` and `mock setting`, and rely on the per-test store

---

## Task 4: Receipt extractor (llm with `as T`)

> Build an MCP server called `receipts` with a tool `extract_receipt(text)` that takes the raw OCR text of a shop receipt and uses the LLM to return structured data: merchant name, date as an ISO string, currency (one of USD, EUR, GBP, ILS), total as a number, and a list of line items each with a name, quantity and price. If the model's total does not match the sum of the line items within 0.01, fail with an error code `total_mismatch`. Add one test for the happy path and one for the mismatch.

Must include:
- [ ] named types for the item and the receipt, with currency as `"USD" | "EUR" | "GBP" | "ILS"`
- [ ] `LLM(...)` gets its shape from `check(Receipt)` or the output (no manual `json()`)
- [ ] the item sum is computed with `map` and `sum`, compared within 0.01 in both directions
- [ ] `FAIL("total_mismatch", ..., fix: "...")`
- [ ] a happy-path test with `mock LLM = {...}`
- [ ] a mismatch test with `fails "total_mismatch"`

---

## Task 5: Repo assistant (MCP client + codemode + par)

> Build an MCP server called `repo_assistant` that talks to an existing filesystem MCP server started with `npx -y @modelcontextprotocol/server-filesystem ./workspace`. Provide tools `list_files(dir)` and `read_file(path)` that call that server's `list_directory` and `read_file` tools, and a tool `summarize_files(paths)` that reads several files in parallel (at most 4 at a time) and returns each path with its line count. Turn on Code Mode so a model can chain these tools in one script. Add tests that do not start the real filesystem server.

Must include:
- [ ] `server "repo_assistant"` with `codemode = true`
- [ ] an `mcp` block with `stdio = "npx -y @modelcontextprotocol/server-filesystem ./workspace"`
- [ ] remote calls written as `TOOL("name/list_directory", {path: ...})` and `TOOL("name/read_file", {path: ...})`
- [ ] `summarize_files` maps over the paths with `.limit(4)`
- [ ] its output is `list<{path: str, lines: int}>` or an equal named type
- [ ] tests use `mock TOOL "name/read_file"` and `mock TOOL "name/list_directory"`
