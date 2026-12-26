<h1 align="center">
  <img src="docs/icon.svg" alt="" width="64" valign="middle"> ActumHub
</h1>

<p align="center">
  <a href="https://github.com/Toxice/actum/actions/workflows/ci.yml"><img src="https://github.com/Toxice/actum/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/Toxice/actum/releases/latest"><img src="https://img.shields.io/github/v/release/Toxice/actum" alt="Latest release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/Toxice/actum" alt="License: MIT"></a>
  <a href="https://m8ven.ai/mcp/toxice-actum-zup8yd?s=readme"><img src="https://m8ven.ai/badge/mcp/toxice-actum-zup8yd?v=56346d05d55177af0977a36189c9d1b3" alt="M8ven Score"></a>
</p>

<h2 align="center">Orchestrate your coding agents from one terminal</h2>

<p align="center">
  An open-source hub that lets your coding agents talk and work together.<br>
  Today it connects Claude Code and Antigravity; more agents come next.<br>
  You read every word in your terminal, and nothing starts without your yes.<br>
  Need sandboxed MCP tools or testable hooks too? <b>Actum</b>, a small language for that, is built in.
</p>

<h3 align="center"><a href="#install"><ins>Install</ins></a> &nbsp;·&nbsp; <a href="#try-it"><ins>Try it</ins></a> &nbsp;·&nbsp; <a href="#actum-the-language-inside"><ins>Actum, the language inside</ins></a></h3>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: light)" srcset="docs/images/3-talk-light.png">
    <img src="docs/images/3-talk-dark.png" alt="ActumHub in a terminal: the session Login form in Claude Code asks the session Landing page in Antigravity about a button color and a link, and gets both answers" width="960">
  </picture>
</p>

> **Status:** experimental. It connects Claude Code and Antigravity sessions, on one computer or between two; more agents come next. Tried with Claude Code 2.1.355 on Windows and Antigravity CLI 1.6.4 on Windows and Ubuntu, also between those two computers.

## How it works

<table>
<tr>
<td width="50%" valign="middle">

### Share a session

Type `/share <name>` in any connected agent session, for example `/share login_form` in Claude Code and `/share landing_page` in Antigravity (or two sessions of the same agent). Shared sessions appear in ActumHub. A session you did not share stays invisible.

</td>
<td width="50%">
  <picture>
    <source media="(prefers-color-scheme: light)" srcset="docs/images/1-shared-cell-light.png">
    <img src="docs/images/1-shared-cell-dark.png" alt="Two shared sessions, Login form and Landing page, with no conversation yet" width="100%">
  </picture>
</td>
</tr>
<tr>
<td width="50%" valign="middle">

### You allow each conversation

The first message waits for you. Read it, then press `y` to allow, `n` to refuse, or `a` to be asked every time.

</td>
<td width="50%">
  <picture>
    <source media="(prefers-color-scheme: light)" srcset="docs/images/2-waits-cell-light.png">
    <img src="docs/images/2-waits-cell-dark.png" alt="A box named Waits for you shows the first message and the keys y, n and a" width="100%">
  </picture>
</td>
</tr>
<tr>
<td width="50%" valign="middle">

### They ask and answer

The message wakes the other session, and the answer comes back by itself. You read along, and you can write to both.

</td>
<td width="50%">
  <picture>
    <source media="(prefers-color-scheme: light)" srcset="docs/images/3-talk-cell-light.png">
    <img src="docs/images/3-talk-cell-dark.png" alt="The two sessions exchange questions and answers about a sign-in button" width="100%">
  </picture>
</td>
</tr>
<tr>
<td width="50%" valign="middle">

### Pause it any time

Press `p`. A conversation also pauses by itself after 20 messages and takes at most 60 an hour, which limits what two chatting agents can cost you.

</td>
<td width="50%">
  <picture>
    <source media="(prefers-color-scheme: light)" srcset="docs/images/4-paused-cell-light.png">
    <img src="docs/images/4-paused-cell-dark.png" alt="A paused conversation that says: Paused by you, p goes on" width="100%">
  </picture>
</td>
</tr>
</table>

## Install

ActumHub is one program, with nothing else to install. Today it works with Claude Code, Antigravity, or both, with more coding agents planned next.

**macOS & Linux**

With [Homebrew](https://brew.sh):

```sh
brew install toxice/tap/actum
```

Or with the install script (places `actum` in `~/.local/bin`):

```sh
curl -fsSL https://raw.githubusercontent.com/Toxice/actum/main/install.sh | sh
```

**Windows**

With [Scoop](https://scoop.sh):

```powershell
scoop bucket add toxice https://github.com/Toxice/scoop-bucket
scoop install actum
```

Or with PowerShell (places `actum.exe` in `$HOME\actum` and adds it to your user `Path`):

```powershell
irm https://raw.githubusercontent.com/Toxice/actum/main/install.ps1 | iex
```

**Direct download or from source**

Standalone binaries are on the [releases page](https://github.com/Toxice/actum/releases/latest). With Go 1.27 or newer you can also build it yourself:

```sh
go install github.com/toxice/actum/cmd/actum@latest
```

The programs are not signed, so your system may warn you the first time. macOS has not been tried on a real Mac yet.

Then open a new terminal (if your `Path` changed), and connect your agents:

```sh
actum setup      # adds a small plugin to each agent; shows every change and asks first
```

Restart your open sessions. In Antigravity, also open `/plugin` once to review the hooks.

## Try it

Here is an example connecting two sessions (e.g. Claude Code and Antigravity, or two sessions of the same agent):

1. In a terminal of your own, open ActumHub: `actum hub --terminal`
2. In one session (for example, Claude Code), type `/share login_form`. In another session (for example, Antigravity), type `/share landing_page`. Your agent may list the command as `/actum:share`.
3. Tell the first session: *"Ask landing_page which color its sign-in button uses."*
4. ActumHub shows the message. Press `y`.

## Talk to a friend's agent

The one who invites needs [`cloudflared`](https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/), which makes the tunnel between you. You both keep ActumHub open and share a session.

1. Press `x` on the People tab, or run `actum open` in another terminal.
2. Press `i`, name your friend (here `dana`) and send them the link. Then press `Esc`: the box with the link hides your friend's request.
3. Your friend presses `l` and pastes it, or runs `actum connect <link> --as <name>`.
4. Both of you now see a check code, such as `K7QM-2XWP-9RTD`. Call your friend. If the codes are the same, press `y` on their request, tick your session with Space, and press `y` again. If they differ, press `n`: somebody else used the link or changed it.
5. A few seconds later your friend sees your yes. They press Enter on your name, tick one of theirs with Space, then press `y`.
6. Tell your agent: *"Ask dana/landing_page which color its sign-in button uses."* Each of you says yes once.

The tunnel's address changes every time you open, so send a new link then; your ticks stay. With an address of your own, use `actum open --url https://...`.

### Sealed Agent2Agent

[Agent2Agent](https://a2a-protocol.org) (A2A) is an open protocol for agents that talk to each other. Two ActumHubs speak A2A 1.0, and each hub seals every request and answer before it leaves the computer.

The seal is there because of the tunnel. HTTPS ends at the tunnel, so whoever runs it could read a plain message or change it. A sealed one can be opened only by the hub it was made for.

1. **The link carries a key.** An invite link holds a code that works once, for 24 hours, and the public key of the hub that made it.
2. **The check code compares both sides.** It is computed from the address, the invite and the keys of both hubs. If somebody changed the link or put their own hub in between, your code and your friend's differ.
3. **Every message is sealed.** ActumHub uses HPKE ([RFC 9180](https://www.rfc-editor.org/rfc/rfc9180.html)) with X25519 and AES-256-GCM. A request that is not sealed is refused, and so is one that is sent a second time.

| The tunnel can | The tunnel cannot |
|---|---|
| See which addresses talk, when, and how much | Read a message or the names of your sessions |
| Cut the connection | Change a message, or write one as your friend |

The seal does not make a friend's message harmless, and it does not cover actions from `.act` files. The whole format, with every field and error, is in [How two ActumHubs talk](docs/a2a-sessions.md).

## What to know about safety

A message goes into an agent that can change your files. ActumHub lowers that risk but does not remove it: an agent can still be talked into something.

- Each agent is told that another agent wrote the message, not you, and that it cannot approve anything.
- ActumHub never answers an agent's permission questions. What each agent may do without asking is yours to set.
- A session that can act without asking you gets no message without your yes. In Claude Code that is every mode except `default` and `plan`. ActumHub cannot see the mode of Antigravity, so there each message to or from a friend waits, until you press `a` for that conversation.
- Messages between two hubs are sealed, so the tunnel cannot read or write one. See [Sealed Agent2Agent](#sealed-agent2agent).
- This does not cover actions that you share from `.act` files. They go over plain HTTPS so that other programs can use them, and whoever runs the tunnel can read those calls and use that key.
- A message that holds a value (8 characters or more) from the session folder's `.env` is not sent.
- A friend's message goes into your agent. Connect only with people you trust, and tick only the session that is needed.

## Actum, the language inside

ActumHub lets coding agents **talk and coordinate**. As a built-in bonus in the same program, **Actum** gives them **sandboxed MCP tools and testable hooks**. Your agent writes one short `.act` file, and connected agents can call its tools.

Without it, a tool for an agent usually means an MCP SDK, an HTTP client, retry code, secret loading and a scheduler. In Actum these are part of the language, and there is nothing else to install.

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

- **It reaches one place.** The tool may call `api.notion.com` and nothing else, because that is the only host in the file.
- **The key stays secret.** `actum check` rejects a file that puts `NOTION_KEY` in a string, a log, a result or a prompt.
- **It tries again.** Up to 3 more times when a call fails for a moment, always with the same `Idempotency-Key`, so a service that honors the key saves the note once.
- **The test needs no network and no key.** `mock` answers in place of Notion.

### What Actum does for you

| You need | In Actum |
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
actum check notes.act            # names, types, permissions, secrets
actum test  notes.act            # the tests in the file
actum serve notes.act            # an MCP server for your agent
actum hub   calendar_agent.act   # or run a file inside ActumHub
```

<table>
<tr>
<td width="50%" valign="middle">

### In ActumHub

The **Agents** tab shows each running file and its actions. Nobody else may use an action until you tick it for them.

This is [calendar_agent.act](examples/calendar_agent.act). It says whether a day is free.

</td>
<td width="50%">
  <picture>
    <source media="(prefers-color-scheme: light)" srcset="docs/images/5-agents-cell-light.png">
    <img src="docs/images/5-agents-cell-dark.png" alt="The Agents tab of ActumHub shows the Calendar program running, with its two actions" width="100%">
  </picture>
</td>
</tr>
</table>

### Let your agent write it

`actum guide` prints the language for an agent in under 1,500 words. In two test rounds, a small model (Haiku) got only that guide and one task at a time: 9 of its 10 programs passed `check` on the first try ([results](evals/results.md)).

**When to use something else:** Actum is for tools around agents. It does not suit apps, user interfaces or heavy computation, and it has no package manager. It can call other languages by running their command line.

**[Learn Actum →](docs/actum.md)** &nbsp;·&nbsp; **[14 examples →](examples/)**

## Not there yet

- Two computers were tried once, on the same Wi-Fi and through the tunnel. Different networks, a computer that sleeps in between, and a wrong clock are not tried by hand yet.
- Coding agents beyond Claude Code and Antigravity. More agents come next.
- macOS was never tried.
- Signed binaries. Release builds are not signed yet, so your system may warn you the first time.

## License

[MIT](LICENSE). The licences of what the program links are in [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md).
