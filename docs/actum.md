<p align="center">
  <img src="logo.png" alt="Actum logo: a white terminal prompt and an orange cursor on a dark navy square" width="200">
</p>

# Actum

Actum is the language inside [ActumHub](../README.md), and this is its manual.

**One small file is a complete MCP server, and its HTTP calls can only reach the hosts written in that file.**

Actum is a small language that AI agents write and other agents call as tools. Permissions, secrets, retries and tests are part of the language, so one `.act` file replaces an MCP SDK, an HTTP client, retry code, secret loading and a scheduler. The interpreter is one program with nothing else to install.

[Download for Windows, Linux or macOS](https://github.com/Toxice/actum/releases/latest), then follow [Install](#install): it takes three commands to see a program pass its tests.

**Status:** v0.5.1, experimental. The v2 syntax replaces v1's and old `.act` files do not run. The `LLM` step works with Claude, OpenAI, Gemini, Ollama and any service that speaks OpenAI's chat format ([LLM vendors](#llm-vendors)). Licensed under [MIT](../LICENSE). The licences of what the binary links are in [THIRD_PARTY_LICENSES.md](../THIRD_PARTY_LICENSES.md).

## What it looks like

<!-- Actum has no GitHub grammar yet; Swift's grammar colors it closest. -->
```swift
server "notes" { description = "Notes tools for agents" }

secret NOTION_KEY
api "notion" { base = "https://api.notion.com/v1", auth = NOTION_KEY, headers = {"Notion-Version": "2026-12-01"} }

action "add_note" {
  description = "Save a note to Notion. Returns the new note's id."
  input {
    page:  str "Id of the Notion page to put it under"
    title: str "Note title"
    body:  str "Note text"
  }
  output { id: str "Notion page id" }
  timeout = 20s
  do { POST("/pages", {
    parent: {page_id: input.page}, markdown: input.body,
    properties: {title: [{text: {content: input.title}}]}
  }).retry(3, safe) }
}

test "add_note returns the new id" {
  mock secret NOTION_KEY = "test"
  mock POST "api.notion.com/v1/pages" = {id: "p1"}
  expect add_note(page: "x", title: "a", body: "b").get("id") == "p1"
}
```

That file is an MCP server with one tool. The `api` block holds the address, key and headers once; each call writes only its path (name the block, as in `POST(notion, "/pages", ...)`, only when a file has several). The tool:
- may reach `api.notion.com` and nothing else, because that is the only host in the code;
- retries transient failures up to 3 times, sending the same `Idempotency-Key` each time (whether that prevents a duplicate depends on the API honoring the key);
- cannot put `NOTION_KEY` in a string, log, result or prompt: `actum check` rejects that with `secret_leak`.

Steps run from left to right, joined by dots. The first step has no dot, because nothing comes before it. `_` is the value so far; inside `map` it is one item:

```swift
api "hn" { base = "https://hacker-news.firebaseio.com/v0" }

action "top_stories" {
  description = "The best-scored stories on the Hacker News front page."
  input { limit: int = 5 "How many stories" }
  output = list<{title: str, score: int}>
  do {
    GET("/topstories.json").retry(2)
      .take(30)
      .map(GET("/item/{_}.json").retry(2))
      .sort_by(_.score).reverse()
      .take(input.limit)
  }
}
```

It needs no key. Save it as `news.act` and run `actum run news.act top_stories limit=3`.

## How it works

| You need | In Actum |
|---|---|
| An MCP tool with a JSON schema | Write an `action`; the schema comes from its `input` and `output`. |
| Only the access the tool needs | Permissions are read from the code. A target built at run time needs `allow { }`. |
| Logic | One chain per action: `GET(u).get("items").filter(_.open).take(5)`. No variables or loops. |
| Retries that are safe to repeat | `retry(n)` on reads, `retry(n, safe)` on writes. |
| Schedules and webhooks | `schedule` and `webhook` blocks, under `serve --http`. |
| Code Mode | `codemode = true` adds a `run_script` tool: a model chains your actions, with no effect steps or secrets of its own. |
| Guard a coding agent | `hook` blocks for Claude Code. |
| Talk to other agents | `ASK(url, message)`, and `a2a { }` to be asked. |
| Tests without network | `test` blocks with `mock`. |
| Errors an agent can fix | Every error has a `code`, a `message`, a `fix` and a place. |

`actum guide` prints the language for an agent in under 1,500 words. Given only that guide, a small model (Haiku) wrote 4 of 5 programs that passed `check` on the first try, and the fifth on the second: see [evals/results.md](../evals/results.md).

**When to use something else:** Actum is for tools around agents, not apps, UIs or heavy computation. It has no package manager, formatter or language server, and it serves MCP tools only (no resources or prompts). It calls other languages by running their command line (`RUN`).

## Install

**Linux**

```sh
curl -Lo actum https://github.com/Toxice/actum/releases/latest/download/actum-linux && chmod +x actum
curl -LO https://github.com/Toxice/actum/releases/latest/download/notes.act
./actum test notes.act            # 3 passed, 0 failed (no network, no key)
```

**Windows** (PowerShell)

```powershell
curl.exe -LO https://github.com/Toxice/actum/releases/latest/download/actum.exe
curl.exe -LO https://github.com/Toxice/actum/releases/latest/download/notes.act
.\actum test notes.act            # 3 passed, 0 failed (no network, no key)
```

**macOS** (Apple silicon): as on Linux, with `actum-darwin-arm64` in place of `actum-linux`. This build has never been run on a real Mac; please [report](https://github.com/Toxice/actum/issues) how it goes.

The programs are not signed, so Windows or macOS may warn you the first time. With Go 1.27 or newer you can build it yourself: `go install github.com/toxice/actum/cmd/actum@latest`.

Put `actum` in a folder on your PATH to use it without `./`, as below.

## First program

```sh
actum check notes.act    # warns that NOTION_KEY is not set
actum run notes.act preview_note --args '{"title":"Hi","body":"there"}'
# {"line":"Hi: there"}
```

To save real notes, put a Notion key in a `.env` file next to `notes.act` as `NOTION_KEY=...`, and share a Notion page with that integration.

As an MCP server in Claude Code:

```sh
claude mcp add actum-notes -- /full/path/to/actum serve /full/path/to/notes.act
```

To teach Claude Code to write Actum, copy [skills/actum](../skills/actum/SKILL.md) into `~/.claude/skills/actum/`. For highlighting in VS Code, see [editors/vscode](../editors/vscode/README.md).

## LLM vendors

```swift
server "notes" { model = "openai/MODEL" }        // once, for the whole file

secret GROQ_KEY
llm "groq" {                                     // any other OpenAI-format service
  base = "https://api.groq.com/openai/v1"
  auth = GROQ_KEY
}

script "ask" {
  input { q: str }
  do {
    [LLM("{input.q}"),                           // the server's model
     LLM("{input.q}").model("gemini/MODEL"),     // only this step
     LLM("{input.q}").model("groq/MODEL")]
  }
}
```

Write your vendor's model name in place of `MODEL`.

| Prefix | Key | Notes |
|---|---|---|
| `claude/`, or none | `ANTHROPIC_API_KEY` | the default |
| `openai/` | `OPENAI_API_KEY` | ChatGPT's models |
| `gemini/` | `GEMINI_API_KEY` | through Google's OpenAI-compatible address, which Google calls beta |
| `ollama/` | none | models on this computer, `http://localhost:11434` |
| the name of an `llm` block | its `auth`, if any | `base` is `https://`, or `http://` on this computer |

The model is `.model()` on the step, else `model` in the `server` block, else `ACTUM_MODEL`, else Claude Haiku.

Tried live so far: Gemini (2026-12-23). OpenAI, Ollama and other services have only been tested against fake servers.

## Commands

```text
actum check f.act [--json]               check names, types, permissions and secrets
actum test f.act [--json]                run the file's tests
actum run f.act name [key=value ...]     run one action or script (also --args '{json}')
actum serve f.act [--http ADDR]          MCP server (stdio, or HTTP with schedules, webhooks, A2A)
actum types f.act [--mcp name] [--json]  print the tool signatures, or a remote MCP server's tools
actum types --a2a URL [--json]           print the skills on a remote agent's card
actum types [f.act] --grpc grpcs://h:443 [--auth SECRET] [--refresh]
                                         fetch a gRPC server's schema and list its methods
actum hook f.act name                    run one hook on an event read from stdin
actum hooks print f.act                  print the Claude Code settings for the file's hooks
actum guide [--full | --agents]          the agent guide (--full: the language reference; --agents: for programs that offer or ask actions)
actum hub [f.act ...] [--port N]         run your agents and their control page (see Hub)
actum hub --terminal                     the same hub, shown in this terminal
actum connect <link> --as <name>         ask a friend's hub to let you in (needs a running hub)
actum open [--url https://...]           let a friend reach your running hub, until Ctrl+C (needs cloudflared, or your own address)
actum setup [--remove] [--yes]           the plugins that let agent sessions talk
actum share <name> | unshare             in a session: share it or stop sharing
actum people | talks                     in a session: list shared peers or this session's talks as JSON
actum send <name> [text] | read          in a session: write to another one, read what came
actum deploy f.act [--json]              Dockerfile and Railway steps
actum version
```

`serve --http :8080` listens on 127.0.0.1 only. Any other address needs `ACTUM_TOKEN`, which clients send as a bearer token. Every webhook needs its own `token`. Without `ACTUM_TOKEN`, every route except the webhooks also refuses a `Host` other than this machine (403 `forbidden_host`). A webhook or A2A caller that hangs up does not stop its action; if the action then fails, `serve` logs it on stderr.

`actum test` runs `check` first and stops on errors (warnings do not stop it). Its mocks answer every effect, also one written in a test line, so a test needs no `allow`.

`deploy` needs the Linux binary next to your `.act` file (copy `dist/actum-linux` there). It runs `railway up` if the Railway CLI is installed, and refuses while a `.env`, in the folder or below and in any letter case, could be uploaded or copied into the image.

## Hooks

A `hook` block answers Claude Code's `PreToolUse`, `PostToolUse` or `Stop` event with `DENY`, `CONFIRM`, `REWRITE` or `NOTE`. It can only tighten what the agent may do: there is no "allow". See [examples/guard.act](../examples/guard.act).

`actum hooks print` writes nothing. Paste its output into `settings.json` yourself. Blocking when a hook breaks relies on `onFailure`, which needs Claude Code v2.1.295 or later. Claude Code is the only target.

## Hub

The hub runs your agents on your computer. Its page, at `http://127.0.0.1:7717`, lists them and the friends who may use them. A friend's agent can ask yours only after you confirm that friend and tick what they may reach: the actions they may call, or the sessions they may write to.

Try the actions with two hubs on one computer:

1. Your side: run `actum hub examples/calendar_agent.act`. On the page, press Invite, call your friend `sam`, and copy the link.
2. Your friend's side, in a second terminal: set `ACTUM_HUB_DIR` to a new folder, go to a folder that has an `.act` file with a `server` block, and run `actum hub --port 7727`. In a third terminal with the same `ACTUM_HUB_DIR`, run `actum connect <link> --as dana`. `dana` is what your friend calls you.
3. Your side again: confirm Sam and tick "Ask calendar". Within a minute (seconds while your friend's page is open), a program on your friend's side can ask you: `ASK("dana/calendar/ask_calendar", "2026-12-29")`.

The page is also an app you can install. `actum hub --terminal` shows the same hub in the terminal, and `actum hub --install` makes an icon that starts it.

### Sessions of two people

Two people's agent sessions can ask and answer each other. Only one of the two computers has to be reachable.

1. The one who invites runs `actum hub --terminal`, then `actum open` in a second terminal. `actum open` needs `cloudflared`, or `--url https://...` with an address of your own.
2. On the People tab, `i` makes a link for a name you choose. The other person follows it with `l`, or with `actum connect <link> --as <name>` while their hub runs.
3. The inviter presses `y` on the request and ticks sessions. After that the other person presses Enter on the inviter and ticks theirs.
4. A session writes to `<person>/<session>`, such as `actum send dana/landing_page "..."`. `actum people` lists what it can write to as JSON (with local `folder` paths omitted for remote sessions), and `actum talks` lists the calling session's conversation counts (`held_out`, `waiting_out`, `unread_in`, `after_turn_only`) as JSON without exposing message bodies. Type `/orchestrate` in a shared session to coordinate work across other shared sessions without polling or extra API keys.

The first message of each conversation needs a yes on both computers: the sender's before it leaves, the receiver's before their agent sees it. Later messages flow by themselves, until a pause or the limits. Nothing crosses unless the person is confirmed and the session is ticked on that side. Each hub checks this itself and keeps its own copy of the conversation.

The tunnel's address changes every time you open. Send a new link then; ticks and conversations stay.

This was tested between two hubs on one computer, not yet between two real computers.

Not there yet:

- A try between two real computers.
- Friends' hubs have no shared spaces.
- The page does not show shared sessions; the terminal screen does.
- macOS was never tried.
- A program started with `RUN` has your own rights, so it can read the hub's folder.

## A2A

`ASK("https://agent.example.com", "...")` calls an [A2A](https://a2a-protocol.org) 1.x or 0.3 agent over JSON-RPC or HTTP+JSON, preferring 1.x when the card offers both. With `server { a2a { action = x, version = "1.0.0" } }`, `serve --http` publishes `/.well-known/agent-card.json` and a JSON-RPC endpoint at `/a2a` for that one action, which answers both versions (the method name decides). `/a2a` refuses a request that could be read two ways: a repeated or wrongly cased key, or a part with two kinds of content. `ASK` with `auth` sends the credentials to a card's interface on another host only when `allow { net }` names that exact host. See [examples/triage_agent.act](../examples/triage_agent.act) and [examples/research_desk.act](../examples/research_desk.act).

Both versions were tested on loopback against the official Python SDK (a2a-sdk 1.4.1): its 1.0 and 0.3 clients calling Actum, and `ASK` calling its servers in 1.0 and 0.3, each over JSON-RPC and HTTP+JSON.

Not supported: streaming, push notifications, cancelling, and follow-up messages on a task. For a URL with a path, `ASK` first reads the card under that path, with the credentials; else it reads the card from the host's root without them. The card's endpoint address is taken from the request's `Host` header.

## gRPC

`GRPC("grpcs://host:443/pkg.Service/Method", body)` makes a unary or server-streaming call. The schema comes from `.proto("./file.proto")` (a file in the `.act` file's folder or below; its imports must be `.proto` files too), else from the cache that `actum types f.act --grpc grpcs://host:443` writes to `.actum/grpc/`, else from server reflection at run time. `check` never connects: with a `.proto` or a cache it type-checks the body, without them it warns `grpc_schema_missing`.

`grpc://` is plain text: it works for localhost, or when the action's `allow { net = [...] }` names the host. 64-bit integers are `int`, enums are their names, and `bytes`, `Timestamp` and `Duration` are text. See [examples/billing.act](../examples/billing.act).

In `actum test`, a mocked call is checked against the `.proto` file or the cache as a real one is; without either, any body passes. A running server keeps at most 64 gRPC connections, closing the oldest idle one, and drops one that never reached its server. A message type whose fields pass the 2000-field limit is `any`.

## Limits to know

- A `RUN` program inherits the environment without declared secrets, webhook tokens, `ACTUM_TOKEN`, `ANTHROPIC_API_KEY`, `OPENAI_API_KEY` and `GEMINI_API_KEY`. A stdio MCP server inherits it without declared secrets, webhook tokens, `ACTUM_TOKEN` and `ANTHROPIC_API_KEY`; it does see `OPENAI_API_KEY` and `GEMINI_API_KEY`, unless the file declares that name as a secret or uses it as a webhook token. Pass what a program needs with `.env({NAME: SECRET})`; an MCP server's own key must be a variable the file does not declare.
- A secret header is not repeated on a redirect to another scheme, host or port.
- A host written with `*`, and a literal path that climbs to a disk or share root, are never inferred: write `allow`.
- `use` takes only `.act` files (at most 200, 1 MB each). `READ` and `WRITE` take regular files, not devices or pipes. One type may expand to at most 2000 fields.
- A symbolic link or Windows junction inside an allowed folder is followed, even to a target outside it. Do not allow a folder that someone else can fill.
- A path built at run time cannot reach `.env`, the data folder (`.actum` or `ACTUM_DATA_DIR`) or the program's `.act` files, unless `allow` names that exact file or the code writes the path out.
- `RUN` arguments are not path-checked, and allowing a program allows whatever it can do.
- If a child of a `RUN` program still holds its output 2 seconds after the program ends, `RUN` returns what was printed by then and leaves the child running.
- A program you `RUN` that prints a secret hands it to the next step. Results, logs and errors show it as `***`, also after repeated JSON encoding (up to five times) and in quoted form. A program or action that changes it first (base64, hex, splitting it) gets it through.
- On Windows a `.bat` or `.cmd` program (`npm` and `npx` are two) is run by `cmd.exe`, so an argument holding any of `" % & | < > ^ ! ( )`, a line break or NUL is refused with `run_failed`. Call the real `.exe` instead, for example `node` with the script's path, or pass the text with `stdin`.
- In text written directly as the URL of a step, a `{...}` value stays one piece of it: it is encoded (`/` becomes `%2F`), on either side of `+`. A null value, or one holding `../`, is refused in a path, and so is a path segment that a value would leave empty, `.` or `..`. A value at the very start of the URL, or in the scheme or host, goes in as it is. To pass several segments, join a bare value with `+`, as in `GET(gh, "/files/" + input.path)`: it is not encoded. Text inside `when(...)` or built earlier in the chain is not encoded either.
- One action call stops at 1,000,000 list items; a script near that limit can use a lot of memory.
- Two actions that lock two store keys in opposite order fail with an error after 5 seconds. `check` warns only when one of the keys is built at run time.
- A key's lock belongs to the action or `map` item that read it. `check` warns `lock_released_early` when the key is saved outside it; keys built at run time are not checked.
- The store is guarded by an operating-system lock on `store.lock`; the file stays and holds nothing once its process ends. Keep `ACTUM_DATA_DIR` on a local disk. A file system without locks makes every store call fail. A network share may lock only within one machine, or drop a lock when the connection drops, and then processes can overwrite each other. Do not run an older actum on the same data folder.
- A call whose time ran out or that was cancelled is not caught by `.catch`. On shutdown `serve --http` starts no new schedule; running schedules, webhooks and A2A calls get 5 seconds, then are cancelled.
- `.retry` retries `LLM` on 408, 429 and every 5xx. A step reads its option arguments once, however many tries it takes.

## Examples

Each has tests with every outside call mocked.

| Concept | File | Shows |
|---|---|---|
| MCP tools | [notes.act](../examples/notes.act) | MCP server, HTTP, a secret, `retry(3, safe)` |
| | [github.act](../examples/github.act) | An `api` block |
| | [billing.act](../examples/billing.act) | A gRPC call |
| Hooks | [guard.act](../examples/guard.act) | Claude Code hooks |
| Scheduled jobs | [daily_digest.act](../examples/daily_digest.act) | A daily schedule |
| | [site_watch.act](../examples/site_watch.act) | An hourly check, `.catch` by error code |
| | [weekly_commits.act](../examples/weekly_commits.act) | A weekly `cron`, `RUN` with git, writing a file |
| Webhooks | [webhook.act](../examples/webhook.act) | A webhook with a token |
| | [remote_pull.act](../examples/remote_pull.act) | A request that runs `git pull` and answers with the result |
| | [deploy_log.act](../examples/deploy_log.act) | Fixed values for an input, a list of the newest 200 |
| AI steps | [extract.act](../examples/extract.act) | LLM extraction into a typed record |
| | [summarize.act](../examples/summarize.act) | A file into a title and three points, `.check` |
| | [second_opinion.act](../examples/second_opinion.act) | Two models at once, one may fail; `setting` |
| Agents | [triage_agent.act](../examples/triage_agent.act) | Being asked over A2A |
| | [calendar_agent.act](../examples/calendar_agent.act) | Two offered actions, a record input, `mock caller` in a test |
| | [research_desk.act](../examples/research_desk.act) | Asking another agent |
| | [translator_agent.act](../examples/translator_agent.act) | An agent that needs no key |
| | [ask_translator.act](../examples/ask_translator.act) | Asking that agent on the same computer |
| Scripts | [codemode_script.act](../examples/codemode_script.act) | A `script` over actions from two other files |
| | [seed_tasks.act](../examples/seed_tasks.act) | Filling the list of `todo.act`, safe to run twice |
| | [morning_brief.act](../examples/morning_brief.act) | Two files joined into one text |
| Code Mode | [inventory.act](../examples/inventory.act) | Small actions that a model chains in one script |
| | [expenses.act](../examples/expenses.act) | Totals by category without an action for them |
| Other tools | [csv_clean.act](../examples/csv_clean.act) | Calling a Python script with `RUN` |
| | [mcp_proxy.act](../examples/mcp_proxy.act) | Calling another MCP server |
| | [currency.act](../examples/currency.act) | A web API without a key, `let` |
| | [text_stats.act](../examples/text_stats.act) | Text to a Python script through `stdin` |
| Saving data | [todo.act](../examples/todo.act) | The store |
| | [habit_tracker.act](../examples/habit_tracker.act) | A store key for each habit |
| | [project_notes.act](../examples/project_notes.act) | `READ` and `WRITE` in one allowed folder |

## Learn more

- [The agent guide](../internal/guide/guide.md), also `actum guide`.
- [The full language reference](../internal/guide/full.md), also `actum guide --full`.
- [Syntax guide and examples](../examples/README.md).
