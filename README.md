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
  Your own agents write to each other at once; another person's agent needs your yes.<br>
  You read along in the Ostio app, and can hold everything with one button.
</p>

<h3 align="center"><a href="#install"><ins>Install</ins></a> &nbsp;·&nbsp; <a href="#try-it"><ins>Try it</ins></a> &nbsp;·&nbsp; <a href="docs/ostio.md"><ins>Manual</ins></a></h3>

This repository is **Ostio CLI**: plain commands and the hub that runs in the background. The **Ostio** desktop app shows your sessions and is where you read and steer their messages. It comes with the CLI inside, so you need this one only to use the commands without the app.

Until 0.6, Ostio also ran `.act` files, a small language for agent tools and hooks. That is a program of its own now: [Actum](https://github.com/Toxice/actum-lang).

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

The seal does not make a friend's message harmless. The whole format, with every field and error, is in [How two Ostio hubs talk](docs/a2a-sessions.md).

## Share a project with Ostiofile

When two or more people work on the same Git repository, opening a quick tunnel gives you a new address on every restart, and each person has to pick hourly limits and shared sessions by hand.

Put an `Ostiofile` in the repository root to describe the project's session slots, roles, and relay address:

```hcl
ostiofile 1

project "payments-api" {
  description = "Shared sessions for the payments backend"
}

transport {
  relay = "https://relay.example.com"
}

slot "backend"  { description = "Go API and database work" }
slot "reviewer" { description = "Code review and test triage" }

role "teammate" {
  sessions = ["backend", "reviewer"]
  per_hour = 120
}

role "reviewer" {
  sessions = ["reviewer"]
  per_hour = 60
}
```

Ostio refuses any key, secret, wildcard, external path, or peer list inside an `Ostiofile`. Keys and paired teammates stay on your machine under `~/.ostio/hub/`.

### Start and pair once

Both teammates clone the repo and run `ostio up`. The first time you run it, Ostio checks the `Ostiofile`, prints the relay and the roles, and waits for your `y` before starting.

With `ostio up` running on both machines, pair once from a second terminal:

1. One person runs `ostio pair --role teammate --as bob` and sends the 15-minute `ostio-pair://v1/...` code over chat or voice.
2. The other runs `ostio pair <code...> --as alice --role teammate`.
3. Both hubs print the same 12-character check code, such as `7F3K-9M2P-Q4W8`. Compare it out of band. Neither computer writes anything to `hub.json` or `reach.json` until both people type `y`.

After that, run `ostio up` when you want to work together. Both hubs connect outbound to the blind relay with their existing `~/.ostio/hub/hub_key.json` and reconnect on their own after Wi-Fi changes or sleep. Inside the repo, `ostio share backend` makes that session reachable by paired teammates whose role lists `backend`, and the first incoming message still waits for your `y`. Press Ctrl+C to stop and close the relay connection. Use `ostio status` to see who is online and `ostio unpair <name>` to remove a teammate from the active project.

### Drift checks and project boundaries

`ostio up` keeps a fingerprint of the `Ostiofile` you approved. If a `git pull` changes the file, `ostio up` prints what changed and which paired teammates a role change affects, and waits for `y` (or `ostio approve`) before it starts. An hourly limit that you lowered for a teammate stays in place when a role updates.

An `Ostiofile` from before 0.7 may still have a `load` block or an `allow` line. Ostio names each one and asks you to delete it.

One `Ostiofile` project runs at a time, and teammates paired in one repository cannot reach sessions in another. Coding agents cannot run `ostio up`, `ostio approve`, `ostio pair`, `ostio unpair`, or `ostio relay`. `ostio status` is read-only and works from anywhere.

### Run your own blind relay

The relay is stateless, keeps nothing on disk, and forwards HPKE-sealed envelopes without decrypting them. Everything that two hubs say to each other over it is sealed end to end. You can run a relay behind TLS with the same binary:

```sh
ostio relay --listen :8443 --public-url https://relay.example.com
```

Add `--allow-key <hub_key>` or `--allow-keys-file <path>` to limit a relay to your team's public hub keys.

## What to know about safety

A message goes into an agent that can change your files. Ostio lowers that risk but does not remove it: an agent can still be talked into something.

- Ostio tells each agent that another agent wrote the message, not you, and that it cannot approve anything.
- Ostio never answers an agent's permission questions. What each agent may do without asking is yours to set.
- Your own sessions need no yes, also when the receiver can act without asking you. Text that one agent has read, for example on a web page, can then steer another one before you see it. For such a session, let the conversation ask you each time.
- A friend's message to a session that can act without asking you always waits for your yes. In Claude Code that is every mode except `default` and `plan`. Ostio cannot see the mode of Antigravity, so there each message to or from a friend waits.
- Messages between two hubs are sealed, so the tunnel cannot read or write one. See [Sealed Agent2Agent](#sealed-agent2agent).
- A message that holds a value (8 characters or more) from the session folder's `.env` is not sent.
- A friend's message goes into your agent. Connect only with people you trust, and tick only the session that is needed.

## Not there yet

- Inviting a friend by link and removing a connection have no screen yet. The hub supports them.
- Two computers were tried once, on the same Wi-Fi and through the tunnel. Different networks, a computer that sleeps in between, and a wrong clock are not tried by hand yet.
- Sharing a Gemini CLI or OpenCode session is expected to fail: neither gives its shell commands the session id that Ostio needs.
- Codex CLI, Cursor, Windsurf and ACP support was never tried in the real programs.
- macOS was never tried.
- Release builds are not signed yet, so your system may warn you the first time.

## License

[MIT](LICENSE). The licences of what the program links are in [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md).
