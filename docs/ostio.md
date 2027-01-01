<p align="center">
  <img src="icon.svg" alt="Ostio logo: two blue dots joined by a purple curve, with a gray bar across it" width="120">
</p>

# Ostio

This is the manual of the `ostio` command and its hub. To install it and connect two sessions, start with the [README](../README.md).

**Status:** v0.7.0, experimental. Licensed under [MIT](../LICENSE). The licences of what the binary links are in [THIRD_PARTY_LICENSES.md](../THIRD_PARTY_LICENSES.md).

## Commands

`ostio help <command>` explains one command with its flags and examples.

```text
ostio hub [--port N]                     run the hub until Ctrl+C
ostio setup [--remove] [--yes]           the plugins that let agent sessions talk
ostio setup --status                     which agents have them, as JSON; changes nothing
ostio connect <link> --as <name>         ask a friend's hub to let you in (needs a running hub)
ostio open [--url https://...]           let a friend reach your running hub, until Ctrl+C (needs cloudflared, or your own address)
ostio storage list | add | remove        GitHub or S3 storage for files that sessions send
ostio up | approve                       start the project of an Ostiofile, or only approve its changes
ostio pair | unpair <name>               connect a teammate to the project, or remove one
ostio status                             the active project, its relay, teammates and sessions
ostio relay [--listen :8443]             run a relay of your own
ostio share <name> | unshare             in a session: share it or stop sharing
ostio people | talks                     in a session: list shared peers or this session's talks as JSON
ostio send <name> [text] | read          in a session: write to another one, read what came
ostio version
```

## Hub

The hub runs in the background on your computer and holds the conversations of your agent sessions. The Ostio app starts it and shows it; `ostio hub` starts it without the app. It listens on `127.0.0.1:7717` for the app and the commands, and on the next port for other hubs. It has no web page.

It keeps its data in `~/.ostio/hub`, or in the folder that `OSTIO_HUB_DIR` names. A `hub.json` from before 0.7 that holds settings for `.act` files is kept as `hub.json.0.6` before its first change.

## Sessions of two people

Two people's agent sessions can ask and answer each other. Only one of the two computers has to be reachable.

1. Pair the two computers with an `Ostiofile` and `ostio pair`, or follow an invite link with `ostio connect <link> --as <name>` while your hub runs. `ostio open` makes a hub reachable; it needs `cloudflared`, or `--url https://...` with an address of your own.
2. The other person confirms the request in the Ostio app and chooses the sessions to share.
3. A session writes to `<person>/<session>`, such as `ostio send dana/landing_page "..."`. `ostio people` lists what it can write to as JSON (with local `folder` paths omitted for remote sessions), and `ostio talks` lists the calling session's conversation counts (`held_out`, `waiting_out`, `unread_in`, `after_turn_only`) as JSON without exposing message bodies. Type `/orchestrate` in a shared session to coordinate work across other shared sessions without polling or extra API keys.

The first message of each conversation needs a yes on both computers: the sender's before it leaves, the receiver's before their agent sees it. Later messages flow by themselves, until a pause or the limits. Nothing crosses unless the person is confirmed and the session is ticked on that side. Each hub checks this itself and keeps its own copy of the conversation.

The tunnel's address changes every time you open. Send a new link then; ticks and conversations stay.

Not there yet:

- Two computers were tried once, on the same Wi-Fi and through the tunnel. Different networks were not.
- Friends' hubs have no shared spaces.
- Making an invite link and removing a connection have no screen.
- macOS was never tried.
