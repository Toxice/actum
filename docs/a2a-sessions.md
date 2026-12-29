# How two Ostio hubs talk

Ostio hub passes messages between the coding sessions of two people. Between the two hubs it speaks [Agent2Agent](https://a2a-protocol.org) 1.0 inside a sealed envelope. This page describes both parts, for anyone who wants to check them or write a program that speaks them.

| Part | URI |
|---|---|
| The binding: how a request travels | `https://github.com/Toxice/ostio-cli/blob/main/docs/a2a-sessions.md#sealed/v1` |
| The extension: what a message says about sessions | `https://github.com/Toxice/ostio-cli/blob/main/docs/a2a-sessions.md#sessions/v1` |

Both are in the hub's public agent card, at `/.well-known/agent-card.json`. The card names no person and no session.

This page is not about actions from `.act` files. Those are at `/agents/<agent>/<action>`, in plain Agent2Agent over HTTPS, for any program with a key, and whoever runs the tunnel can read those calls.

## Why an envelope

One hub is usually reached through a tunnel, and the tunnel ends the encryption of HTTPS itself. So the hubs encrypt once more, for each other. The tunnel still sees which addresses talk, when, and how much. It can also cut the connection.

## The link

```text
https://host/connect#<invite code>.<public key of the hub>
```

Both parts are 43 characters of base64url without padding, from 32 bytes each. The key is X25519. The code works once, for 24 hours. The part after `#` is never sent as it is: Ostio hub sends the code only inside an envelope.

## sealed/v1

Every request is a `POST` with `Content-Type: application/vnd.ostio.sealed`.

```text
request   version, 1 byte: 1 | enc, 32 bytes | length of the sealed head, 2 bytes, big-endian | sealed head | sealed body
answer    nonce, 12 bytes | AES-256-GCM of the answer, with its tag
```

- **HPKE** ([RFC 9180](https://www.rfc-editor.org/rfc/rfc9180.html)), base mode: DHKEM(X25519, HKDF-SHA256), HKDF-SHA256, AES-256-GCM. `info` is `ostio sealed v1`, a line feed and the path. The additional data is empty.
- The head and the body are the first and the second message of one HPKE context. The sealed head has at most 1040 bytes.
- The key of the answer is exported from the same context: exporter context `ostio sealed v1 answer`, 32 bytes. Only the hub that opened the request can make it.

The head is JSON:

| Field | |
|---|---|
| `key` | The session key at `/sessions`, the waiting code at `/connect/status`, else absent |
| `time` | Unix time in seconds |
| `a2a_version` | The service parameter `A2A-Version` |
| `a2a_extensions` | The service parameter `A2A-Extensions` |

The answer is JSON too: `status` (as in HTTP), `body`, `retry` (seconds, with status 429) and `a2a_extensions`. The HTTP status outside is 200 for every request that could be opened. A client must treat an answer that is not sealed as a failed connection, whatever it holds.

### Routes

| Path | Body | Answer |
|---|---|---|
| `/connect` | `invite`, `name`, `address`, `key_hash`, `session_hash`, `hub_key`, `back_invite` | 202 with `id` and `wait` |
| `/connect/status` | `id` | 200 with `state`: `waiting`, `confirmed` or `refused` |
| `/connect/moved` | `invite`, `nonce` | 200 with `proof` |
| `/sessions` | An Agent2Agent JSON-RPC request | The JSON-RPC answer |

`/connect` refuses with 400 (the form is not usable), 403 (the invite is unknown, used or old), 429 (too many failures from everyone together, 30 a minute) or 500. `/connect/moved` does the same.

`proof` shows that the hub at a new address is still the same one: HMAC-SHA256 as hex, with the hex text of `key_hash` as the key, over `nonce`, a line feed and the address of the hub. The hub uses the address it has itself, and the caller the one from the link.

Whoever connects makes two keys and sends only their SHA-256, as hex: one for the actions, and the **session key**, which is used only inside envelopes. `/sessions` takes no other key and no request without an envelope.

### Refused before the body is read

| Inside | When |
|---|---|
| 401 | The session key is unknown, or the owner removed or paused the connection |
| 409 `clock` | `time` is more than 10 minutes off. `now` holds the hub's time |
| 409 `repeated` | The same envelope came before |
| 429 | More than 16 requests of one person at once, 64 of everybody, or 5,000 of one person in 20 minutes. A held `ostio/fetch` does not count as "at once" |

Outside an envelope: 415 for another content type, 400 for an envelope that this hub cannot open.

### The check code

While a request to connect waits, both hubs show 12 characters. The two people compare them, for example by phone. The code is SHA-256 over these lines, joined with line feeds:

```text
ostio check v1
<address of the hub that invited, as in the link before /connect, in small letters>
<public key of the hub that invited>
<SHA-256 of the invite code, hex>
<key_hash>
<session_hash>
<hub_key of the one who asks>
```

The first 60 bits, 5 for each character, from `0123456789ABCDEFGHJKMNPQRSTVWXYZ`, written as `XXXX-XXXX-XXXX`. If somebody stole the link, changed the address in it, or put a hub of their own between the two, the codes differ. The tunnel of the hub that invited is not noticed this way: its address is the right one. It still cannot open an envelope.

## sessions/v1

This extension is required. It adds two things to Agent2Agent.

**Where a message comes from and goes to**, in the `metadata` of the message, under the URI of the extension: `from` and `to` are the names of the two sessions, and `person` is true when a person wrote it and not their agent.

**The method `ostio/fetch`**, for the hub that nobody can reach from outside. The answer comes when there is something new, or after 25 seconds.

| `params` | |
|---|---|
| `got` | What became of the messages of the last answer: `id` and `code`, empty when it was stored |
| `known` | The `digest` of the last answer |
| `sessions` | What the asking side shares: `name`, `agent`, `status` (`working`, `idle` or `away`) |

| `result` | |
|---|---|
| `messages` | Agent2Agent messages with the role `ROLE_AGENT` |
| `sessions`, `digest` | What the answering side shares with the caller, and a fingerprint of it |

A message that is not in `got` is given out again. A message with an id that is known is not stored twice.

**`contextId`** is the conversation of two sessions. Both hubs compute it: the first 32 hex characters of SHA-256 over `ostio context v1` and the two ends, sorted and joined with line feeds. An end is `<public key of the hub>/<name of the session>`. A message with none is refused. With another one it is refused with the reason `connection_changed`: one of the hubs has a new key, so the two people have to connect again. The message is kept until then.

### Methods

| Method | Answer |
|---|---|
| `SendMessage` | A `Message` that says `received`. It means "stored": the owner may still have to allow it |
| `ostio/fetch` | See above |
| `ListTasks` | An empty list. There are no tasks |
| `GetTask`, `CancelTask` | -32001 |
| `CreateTaskPushNotificationConfig`, `GetTaskPushNotificationConfig`, `ListTaskPushNotificationConfigs`, `DeleteTaskPushNotificationConfig` | -32003 |
| `SendStreamingMessage`, `SubscribeToTask`, `GetExtendedAgentCard` | -32004 |

### Errors

Each has one `google.rpc.ErrorInfo` in `data`, with a `reason`.

| Code | `reason` | |
|---|---|---|
| -32700 | `PARSE_ERROR` | Not JSON, or larger than 1 MB |
| -32600 | `INVALID_REQUEST` | Not JSON-RPC 2.0, or a key is repeated |
| -32601 | `METHOD_NOT_FOUND` | |
| -32602 | `validation_error` | The parameters are not usable. Do not send again |
| -32602 | `connection_changed` | The `contextId` is not that of the two sessions |
| -32001 | `TASK_NOT_FOUND` | Also for a message with a `taskId` |
| -32003 | `PUSH_NOTIFICATION_NOT_SUPPORTED` | |
| -32004 | `UNSUPPORTED_OPERATION` | |
| -32005 | `CONTENT_TYPE_NOT_SUPPORTED` | A part without text |
| -32008 | `EXTENSION_SUPPORT_REQUIRED` | `a2a_extensions` does not name this extension |
| -32009 | `VERSION_NOT_SUPPORTED` | `a2a_version` is not `1.0` |
| -32050 | `not_found` | No such session, or it is not shared with you: the two look the same |
| -32051 | `talk_refused` | The owner refused this conversation. Do not send again |
| -32052 | `too_many_requests` | Wait for `retry` seconds |
| -32053 | `internal_error` | Try again later |

The other errors of Agent2Agent cannot happen here, and keep their JSON-RPC codes: -32002 (there is no task to cancel), -32006 (this hub calls no other agent to answer) and -32007 (the card says that there is no extended card, so -32004 comes instead).

### Example

A `SendMessage`, as it looks before it is sealed:

```json
{
  "jsonrpc": "2.0",
  "id": 1,
  "method": "SendMessage",
  "params": {
    "message": {
      "messageId": "Dj6NUtkj4shpImnV",
      "contextId": "b7af23c2094398c92290ccc374173a10",
      "role": "ROLE_USER",
      "parts": [{"text": "Which color does the sign-in button use?"}],
      "extensions": ["https://github.com/Toxice/ostio-cli/blob/main/docs/a2a-sessions.md#sessions/v1"],
      "metadata": {
        "https://github.com/Toxice/ostio-cli/blob/main/docs/a2a-sessions.md#sessions/v1": {
          "from": "landing_page",
          "to": "api_work",
          "person": false
        }
      }
    }
  }
}
```

## What this does not protect from

- A friend you let in, or someone who took over their computer or agent, can still send text that talks your agent into something.
- Envelopes that somebody recorded can be opened later by whoever steals the private key of the hub that received them (`hub_key.json`).
- Nothing here hides who talks to whom, and when.
