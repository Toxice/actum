---
name: actum
description: Use when asked to build an MCP server, MCP tool, automation, webhook, scheduled job, Claude Code hook or Code Mode script, or to write, fix or run any Actum program or `.act` file.
---

# Building things in Actum

Actum is a small language for agent tools, with a Go interpreter. One `.act` file is an MCP server, automation, webhook or hook. Every error carries a `fix`: trust it over memory.

## Workflow

1. **Get the binary.** Use `actum` from PATH; else, from the repo, `go build -o actum ./cmd/actum` (`actum.exe` on Windows).
2. **Run `actum guide` and read it before writing any code.** It is the syntax, worked examples and common mistakes. Do not write from memory, and do not use v1 syntax. `actum guide --full` is the whole reference.
3. **Write the `.act` file with tests** that mock every outside call.
4. **Loop `actum check f.act --json`**: apply each error's `fix` until no errors remain.
5. **`actum test f.act`** until green.
6. **Run it:** `actum serve f.act` (MCP over stdio), `actum serve f.act --http :8080` (HTTP, schedules, webhooks, A2A), or `actum run f.act name --args '{"a":1}'`.

When the program offers actions to other agents or asks them (`a2a { actions = [...] }`, `ASK("connection/agent/action")`, `caller`, `actum hub`), also read `actum guide --agents` before writing it. Its rules for text from other agents apply.

Register with Claude Code: `claude mcp add NAME -- /abs/path/actum serve /abs/path/f.act`. This changes the user's config: give the command and let the user run or approve it. The same applies to `actum hooks print`: the user pastes the settings, you do not.

## Shape of a tool with its test

```actum
server "greeter" { description = "Greets people by looking them up" }

secret DIRECTORY_KEY

action "greet" {
  description = "Return a greeting for one person."
  input { id: str "Person id" }
  output { message: str "The greeting" }
  do {
    GET("https://directory.example.com/people/{input.id}").auth(DIRECTORY_KEY).retry(2)
      .then({message: "Hello {_.name}"})
  }
}

test "greet uses the name" {
  mock secret DIRECTORY_KEY = "t"
  mock GET "directory.example.com/people/7" = {name: "Dana"}
  expect greet(id: "7").get("message") == "Hello Dana"
}

```

## Rules agents most often get wrong

- One `do` block is one chain. No `let`, `if`, `return` or loops: name values with `.as(x)`, branch with `when`, repeat with `map`.
- After a step, read a field with `.get("title")`, not `.title`.
- Writes need `retry(n, safe)`; plain `retry(n)` is only for `GET`, `HEAD`, `OPTIONS` and `LLM`.
- Secrets go only to `auth()`, `basic()`, a `header()` value, `env({...})` and an `api`/`mcp`/`llm` `auth`.
- A literal `{` in text or regex is `\{`.
- Actions and scripts take named arguments only.

## Deploy

`actum deploy f.act` needs `actum-linux` (the linux build) beside the file, writes a Dockerfile and prints the Railway steps, then runs `railway up` if the Railway CLI is installed. Never run it, or `railway`, unless the user asked. It refuses `railway up` while a `.env` could be uploaded.

## Examples

`examples/*.act` in the repo are checked, tested programs: an MCP server, a schedule, a webhook, Code Mode, hooks and A2A. Copy their shape.
