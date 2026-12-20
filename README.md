<p align="center">
  <img src="docs/logo.png" alt="Actum logo: a white terminal prompt and an orange cursor on a dark navy square" width="200">
</p>

# Actum

A small language for writing MCP servers and agent automations, with permissions, secrets, retries and tests built in.

AI agents write Actum programs, and other agents call them as tools. One `.act` file of about 20 lines does the job of a few hundred lines of Python or TypeScript plus an MCP SDK, an HTTP client, retry code, secret loading and a scheduler. The interpreter is a single Go binary with no runtime to install.

**Status:** v0.1.0, experimental. The language and CLI may still change. Anthropic is the only LLM provider. Licensed under [MIT](LICENSE).

## What it looks like

<!-- Actum has no GitHub grammar yet; Swift's grammar colors it closest. -->
```swift
server notes "Notes tools for agents"

secret NOTION_KEY

action add_note(title: str "Note title", body: str) -> {id: str}
  "Save a note to Notion. Returns the new note's id."
  allow net "api.notion.com"
  retry 3 safe
  timeout 20s
{
  let page = http.post("https://api.notion.com/v1/pages", {title, body}, auth: NOTION_KEY)
  return {id: page.id}
}

test "add_note returns the new id" {
  mock secret NOTION_KEY = "test"
  mock http.post "api.notion.com/*" -> {id: "p1"}
  expect add_note("a", "b").id == "p1"
}
```

That file is an MCP server with one tool. The tool:
- may only reach `api.notion.com`;
- retries a failed write 3 times with the same idempotency key, so the note is never created twice;
- cannot leak `NOTION_KEY`: a log line, an error, a return value or an LLM prompt that would contain it fails `actum check` with `secret_leak`.

## Why Actum

An agent that builds a tool in Python or TypeScript writes the same plumbing every time, and the plumbing is where it makes mistakes. Actum moves that plumbing into the language:

| You need | In Actum |
|---|---|
| An MCP tool with a JSON schema | Write an `action`; the schema comes from its types. |
| Only the access the tool needs | `allow net "host"`, `allow run "git"`, `allow read "./dir"`. The runtime refuses everything else. |
| Retries that don't repeat a write | `retry 3 safe` sends one `Idempotency-Key` for all attempts. |
| Secrets that stay secret | `secret` is a type. The checker rejects every path into a log, an error, a result or the model. |
| Schedules and webhooks | `every 10m do refresh()`, `webhook "/orders" do save_order token HOOK_TOKEN`. |
| Code Mode | Add `codemode`: models get a `run_script` tool that calls your actions from a short script, with no permissions of its own. |
| Tests without network | `test` blocks with `mock http`, `mock llm`, `mock run`, `mock mcp`. |
| Errors an agent can fix | Every error has a `code`, a `message` and a `fix` hint. |

A short guide teaches the language to an agent: `actum guide` prints it in under 1,500 words. In our test, 5 Haiku agents given only that guide each wrote a program for a new task, and all 5 passed `actum check` on the first try ([evals/results.md](evals/results.md)).

**When to use something else:** Actum is for tools around agents, not for apps, UIs or heavy computation. It has no package manager, formatter or language server yet, and it serves MCP tools only (no resources or prompts). It calls other languages only by running their command line (`run`). If you need a library from Python or npm inside the tool itself, use that ecosystem's MCP SDK.

## Install

You need Go 1.27 or newer. Clone the repository and build:

```sh
git clone https://github.com/Toxice/actum.git
cd actum
go build -o actum ./cmd/actum     # on Windows: -o actum.exe
./actum version                   # actum 0.1.0
```

To build all three platforms (windows/amd64, linux/amd64, darwin/arm64) into `dist/`, run `bash scripts/build.sh`.

## First run

```sh
./actum check examples/notes.act    # type and permission check; warns that NOTION_KEY is not set
./actum test examples/notes.act     # 3 passed, 0 failed (no network needed)
./actum run examples/notes.act preview_note --args '{"title":"Hi","body":"there"}'
# {"line":"Hi: there"}
```

To use it as an MCP server in Claude Code:

```sh
claude mcp add actum-notes -- /full/path/to/actum serve /full/path/to/examples/notes.act
```

To teach Claude Code to write Actum, copy [skills/actum](skills/actum/SKILL.md) into `~/.claude/skills/actum/`.

For syntax highlighting of `.act` files in VS Code, install the extension in [editors/vscode](editors/vscode/README.md) (copy or symlink it into `~/.vscode/extensions/toxice.actum-0.1.0`, or package a `.vsix` with `npx @vscode/vsce package`).

## Commands

```
actum check f.act [--json]               check types, permissions and secrets
actum run f.act                          run a script
actum run f.act name --args '{"a":1}'    run one action
actum serve f.act [--http ADDR]          MCP server (stdio, or HTTP with schedules and webhooks)
actum test f.act [--json]                run the file's tests
actum types f.act [--mcp name] [--json]  print the typed API (or a remote MCP server's tools)
actum guide [--full]                     the agent guide (--full: the whole language reference)
actum deploy f.act [--json]              Dockerfile + Railway setup
```

`serve --http :8080` binds only 127.0.0.1. To listen on another address, set `ACTUM_TOKEN`; clients then send it as a bearer token.

`deploy` needs the Linux binary next to your `.act` file: copy `dist/actum-linux` there first. It refuses to run `railway up` while `.env` could be uploaded.

## Examples

Every example has its own tests with all outside calls mocked:

| File | Shows |
|---|---|
| [examples/notes.act](examples/notes.act) | MCP server, HTTP, secrets, `retry safe` |
| [examples/csv_clean.act](examples/csv_clean.act) | Calling a Python script with `run` |
| [examples/daily_digest.act](examples/daily_digest.act) | A daily schedule and the key-value `store` |
| [examples/webhook.act](examples/webhook.act) | A webhook protected by a token |
| [examples/extract.act](examples/extract.act) | LLM extraction into a typed record (`as T`) |
| [examples/codemode_script.act](examples/codemode_script.act) | Code Mode calling two actions in parallel |
| [examples/mcp_proxy.act](examples/mcp_proxy.act) | Calling another MCP server |

## Learn more

- [The agent guide](internal/guide/guide.md): the whole language in 1,500 words, also printed by `actum guide`.
- [The language design](docs/superpowers/specs/2026-12-19-actum-language-design.md): goals, non-goals and the full reference.
- [Release checks](evals/results.md): start-up time (3.7 ms on Linux, about 40 ms on Windows, where starting any process costs that much), the agent writing test, platform builds.
