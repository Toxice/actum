<h1 align="center">
  <img src="docs/icon.svg" alt="" width="64" valign="middle"> Ostio
</h1>

<p align="center">
  <a href="https://github.com/Toxice/ostio-cli/actions/workflows/ci.yml"><img src="https://github.com/Toxice/ostio-cli/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/Toxice/ostio-cli/releases/latest"><img src="https://img.shields.io/github/v/release/Toxice/ostio-cli" alt="Latest release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/Toxice/ostio-cli" alt="License: MIT"></a>
  <a href="https://m8ven.ai/mcp/toxice-actum-zup8yd?s=readme"><img src="https://m8ven.ai/badge/mcp/toxice-actum-zup8yd?v=56346d05d55177af0977a36189c9d1b3" alt="M8ven Score"></a>
</p>

<h2 align="center">Let your coding agents talk to each other</h2>

<p align="center">
  An open-source hub where your coding agents ask and answer each other.<br>
  You read each first message in the Ostio app, and nothing starts without your yes.<br>
  It also includes a small language for sandboxed MCP tools and testable hooks.
</p>

<h3 align="center"><a href="#install"><ins>Install</ins></a> &nbsp;·&nbsp; <a href="#try-it"><ins>Try it</ins></a> &nbsp;·&nbsp; <a href="#ostio-the-language-inside"><ins>Ostio, the language inside</ins></a></h3>

This repository is **Ostio CLI**: plain commands and the hub that runs in the background. The **Ostio** desktop app shows your sessions and is where you read and steer their messages. It comes with the CLI inside, so you need this one only to use the commands without the app.

> **Status:** experimental. It connects Claude Code and Antigravity sessions, on one computer or between two. Support for more agents is included but untested (see [Not there yet](#not-there-yet)). Tried with Claude Code 2.1.355 on Windows and Antigravity CLI 1.6.4 on Windows and Ubuntu, also between those two computers.

## How it works

1. **Share a session.** Type `/share <name>` in an agent session, for example `/share login_form` in Claude Code and `/share landing_page` in Antigravity. A session you did not share stays invisible.
2. **You answer for your own agents.** Your sessions on one computer write to each other at once, scripts and files too. In the Ostio app you can have a conversation ask you each time, take its permission back, pause it, or hold all messages. A session of another person always needs your yes first, and no command can give it, because an agent could run it.
3. **They ask and answer.** The message wakes the other session, and the answer comes back by itself. You read along, and you can write to both.
4. **Pause it any time.** A conversation also pauses by itself after 20 messages and takes at most 60 an hour, which limits what two chatting agents can cost you.

## Install

Ostio is one program, with nothing else to install.

**macOS & Linux**

With the install script (places `ostio` in `~/.local/bin`):

```sh
curl -fsSL https://raw.githubusercontent.com/Toxice/ostio-cli/main/install.sh | sh
```

**Windows**

With PowerShell (places `ostio.exe` in `$HOME\ostio` and adds it to your user `Path`):

```powershell
irm https://raw.githubusercontent.com/Toxice/ostio-cli/main/install.ps1 | iex
```

Homebrew and Scoop still have only the old version, from before the rename to Ostio.

**Direct download or from source**

Standalone binaries are on the [releases page](https://github.com/Toxice/ostio-cli/releases/latest). With Go 1.27 or newer you can also build it yourself:

```sh
go install github.com/toxice/ostio-cli/cmd/ostio@latest
```

The programs are not signed, so your system may warn you the first time. macOS has not been tried on a real Mac yet.

Then open a new terminal (if your `Path` changed), and connect your agents:

```sh
ostio setup      # adds a small plugin to each agent; shows every change and asks first
```

Restart your open sessions. In Antigravity, also open `/plugin` once to review the hooks.

## Try it

Here is an example connecting two sessions (e.g. Claude Code and Antigravity, or two sessions of the same agent):

1. Open the Ostio app. It starts the hub; without the app, `ostio hub` does.
2. In one session (for example, Claude Code), type `/share login_form`. In another session (for example, Antigravity), type `/share landing_page`. Your agent may list the command as `/ostio:share`.
3. Tell the first session: *"Ask landing_page which color its sign-in button uses."*
4. The app shows the message and its answer.

## Orchestrate sessions

Type `/orchestrate` in a shared Claude Code, Antigravity, or other connected session to use it as a read-only coordinator for your other sessions, with no extra API keys.

1. Share the sessions you want to coordinate, such as `/share backend` and `/share frontend`.
2. In a separate shared session, type `/orchestrate` (your agent may list it as `/ostio:orchestrate`) and describe the goal.
3. The coordinator finds the other sessions with `ostio people` and shows you its plan. After your yes it sends the tasks with `ostio send`, and checks their status with `ostio talks`. Its report names the session and the time of each reply. These are rules for the agent, not a lock.
4. Replies arrive live, including mid-task when the agent supports it, so the coordinator waits for answers without polling. The app can also deliver them only after a turn finishes.

```sh
ostio people    # [{"name","agent","status","folder","remote"}]
ostio talks     # [{"id","peer","state","after_turn_only","held_out","waiting_out","unread_in"}]
```

- `ostio people` prints other shared sessions as JSON by default. Local sessions include their `folder` path; remote sessions omit `folder`.
- `ostio talks` is scoped to the calling session and prints JSON by default. A coordinator can check delegation status (`held_out`, `waiting_out`, `unread_in`, and `after_turn_only`) without reading raw message bodies.

## Talk to a friend's agent

Use a shared project: put an `Ostiofile` in the repository and run `ostio pair` on both computers. See [Share a project with Ostiofile](#share-a-project-with-ostiofile). After that, tell your agent: *"Ask dana/landing_page which color its sign-in button uses."* Each of you says yes once.

`ostio connect <link> --as <name>` still follows an invite link, and `ostio open` still makes your hub reachable through [`cloudflared`](https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/) or an address of your own. Nothing in this version makes a new invite link.

### Sealed Agent2Agent

[Agent2Agent](https://a2a-protocol.org) (A2A) is an open protocol for agents that talk to each other. Two Ostio hubs speak A2A 1.0, and each hub seals every request and answer before it leaves the computer.

The seal is there because of the tunnel. HTTPS ends at the tunnel, so whoever runs it could read a plain message or change it. A sealed one can be opened only by the hub it was made for.

1. An invite link holds a one-time 24-hour code and the public key of the hub that made it.
2. Both hubs compute a check code from the address, the invite, and both hub keys. If somebody changed the link or put their own hub in between, your code and your friend's differ.
3. Ostio seals every message with HPKE ([RFC 9180](https://www.rfc-editor.org/rfc/rfc9180.html)) using X25519 and AES-256-GCM, and refuses any request that arrives unsealed or a second time.

| The tunnel can | The tunnel cannot |
|---|---|
| See which addresses talk, when, and how much | Read a message or the names of your sessions |
| Cut the connection | Change a message, or write one as your friend |

The seal does not make a friend's message harmless, and it does not cover actions from `.act` files. The whole format, with every field and error, is in [How two Ostio hubs talk](docs/a2a-sessions.md).

## Share a project with Ostiofile

When two or more people work on the same Git repository, opening a quick tunnel gives you a new address on every restart, and each person has to pick `.act` files, hourly limits, and shared sessions by hand.

Put an `Ostiofile` in the repository root to describe the project's `.act` tools, session slots, permission roles, and relay address:

```hcl
ostiofile 1

project "payments-api" {
  description = "Shared tools and sessions for the payments backend"
}

transport {
  relay = "https://relay.example.com"
}

load {
  files = [
    "./tools/repo.act",
    "./tools/ci.act",
  ]
}

slot "backend"  { description = "Go API and database work" }
slot "reviewer" { description = "Code review and test triage" }

role "teammate" {
  allow    = ["repo/search", "repo/diff", "ci/status"]
  sessions = ["backend", "reviewer"]
  per_hour = 120
}

role "reviewer" {
  allow    = ["repo/search", "ci/status"]
  sessions = ["reviewer"]
  per_hour = 60
}
```

Ostio refuses any key, secret, wildcard, external path, or peer list inside an `Ostiofile`. Keys and paired teammates stay on your machine under `~/.ostio/hub/`.

### Start and pair once

Both teammates clone the repo and run `ostio up`. The first time you run it, Ostio checks the `Ostiofile` and every `.act` file it loads (including files pulled in with `use`), prints the inferred permissions and roles, and waits for your `y` before starting.

With `ostio up` running on both machines, pair once from a second terminal:

1. One person runs `ostio pair --role teammate --as bob` and sends the 15-minute `ostio-pair://v1/...` code over chat or voice.
2. The other runs `ostio pair <code...> --as alice --role teammate`.
3. Both hubs print the same 12-character check code, such as `7F3K-9M2P-Q4W8`. Compare it out of band. Neither computer writes anything to `hub.json` or `reach.json` until both people type `y`.

After that, run `ostio up` when you want to work together. Both hubs connect outbound to the blind relay with their existing `~/.ostio/hub/hub_key.json` and reconnect on their own after Wi-Fi changes or sleep. Inside the repo, `ostio share backend` makes that session reachable by paired teammates whose role lists `backend`, and the first incoming message still waits for your `y`. Press Ctrl+C to stop and close the relay connection. Use `ostio status` to see who is online and `ostio unpair <name>` to remove a teammate from the active project.

### Drift checks and project boundaries

`ostio up` hashes the `Ostiofile` and the full contents of every loaded and `use`d `.act` file. If a `git pull` edits any of them, `ostio up` refuses to start, prints the permission, field, and file diff along with which paired teammates a role change affects, and waits for `y` (or `ostio approve`). Any actions you denied or hourly caps you lowered locally for a specific teammate stay in place when a role updates.

One `Ostiofile` project runs at a time, and teammates paired in one repository cannot call tools or reach sessions in another. Coding agents cannot run `ostio up`, `ostio approve`, `ostio pair`, `ostio unpair`, or `ostio relay`. `ostio status` is read-only and works from anywhere.

### Run your own blind relay

The relay is stateless, keeps nothing on disk, and forwards HPKE-sealed envelopes without decrypting them. Over a relay, `.act` tool calls and session traffic are both sealed end to end. You can run a relay behind TLS with the same binary:

```sh
ostio relay --listen :8443 --public-url https://relay.example.com
```

Add `--allow-key <hub_key>` or `--allow-keys-file <path>` to limit a relay to your team's public hub keys.

## What to know about safety

A message goes into an agent that can change your files. Ostio lowers that risk but does not remove it: an agent can still be talked into something.

- Ostio tells each agent that another agent wrote the message, not you, and that it cannot approve anything.
- Ostio never answers an agent's permission questions. What each agent may do without asking is yours to set.
- A session that can act without asking you gets no message without your yes. In Claude Code that is every mode except `default` and `plan`. Ostio cannot see the mode of Antigravity, so there each message to or from a friend waits.
- Messages between two hubs are sealed, so the tunnel cannot read or write one. See [Sealed Agent2Agent](#sealed-agent2agent).
- This does not cover actions that you share from `.act` files. They go over plain HTTPS so that other programs can use them, and whoever runs the tunnel can read those calls and use that key.
- A message that holds a value (8 characters or more) from the session folder's `.env` is not sent.
- A friend's message goes into your agent. Connect only with people you trust, and tick only the session that is needed.

## Ostio, the language inside

In the same program, Ostio includes a small language for sandboxed MCP tools and testable hooks. Your agent writes one short `.act` file, and connected agents can call its tools.

Without it, a tool for an agent usually means an MCP SDK, an HTTP client, retry code, secret loading and a scheduler. In Ostio these are part of the language, and there is nothing else to install.

### One file is a complete tool

This file is an MCP server with one tool, which saves a note to Notion, and its test:

```swift
server "notes" { description = "Notes tools for agents" }

secret NOTION_KEY
api "notion" {
  base    = "https://api.notion.com/v1"
  auth    = NOTION_KEY
  headers = {"Notion-Version": "2026-12-01"}
}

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

- The tool may call `api.notion.com` and nothing else, because that is the only host in the file.
- `ostio check` rejects a file that puts `NOTION_KEY` in a string, a log, a result or a prompt.
- Transient failures retry up to 3 more times with the same `Idempotency-Key`, so a service that honors the key saves the note once.
- The `test` block needs no network and no key because `mock` answers in place of Notion.

### What Ostio does for you

| You need | In Ostio |
|---|---|
| An MCP tool with a schema | Write an `action`. The schema comes from its `input` and `output` |
| Only the access the tool needs | Permissions are read from the code. A target built at run time needs `allow { }` |
| Logic | One chain of steps, read left to right: `GET(u).get("items").filter(_.open).take(5)` |
| A model's answer | `LLM(...)` with Claude, OpenAI, Gemini, Ollama and others |
| Schedules and webhooks | `schedule` and `webhook` blocks |
| Rules for Claude Code | `hook` blocks that can deny, ask or rewrite what it does |
| Another agent's help | `ASK(url, message)` |
| Errors an agent can fix | Every error has a code, a message, a fix and a place |

### Run it

```sh
ostio check notes.act            # names, types, permissions, secrets
ostio test  notes.act            # the tests in the file
ostio serve notes.act            # an MCP server for your agent
ostio hub   calendar_agent.act   # or run a file inside Ostio
```

### Let your agent write it

`ostio guide` prints the language for an agent in under 1,500 words. In two test rounds, a small model (Haiku) got only that guide and one task at a time: 9 of its 10 programs passed `check` on the first try ([results](evals/results.md)).

**When to use something else:** Ostio is for tools around agents. It does not suit apps, user interfaces or heavy computation, and it has no package manager. It can call other languages by running their command line.

**[Learn Ostio →](docs/ostio.md)** &nbsp;·&nbsp; **[30 examples →](examples/)**

## Not there yet

- Inviting a friend by link, removing a connection, and choosing which actions a friend may use have no screen yet. The hub supports them.
- Two computers were tried once, on the same Wi-Fi and through the tunnel. Different networks, a computer that sleeps in between, and a wrong clock are not tried by hand yet.
- Sharing a Gemini CLI or OpenCode session is expected to fail: neither gives its shell commands the session id that Ostio needs.
- Codex CLI, Cursor, Windsurf and ACP support was never tried in the real programs.
- macOS was never tried.
- Release builds are not signed yet, so your system may warn you the first time.

## License

[MIT](LICENSE). The licences of what the program links are in [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md).
