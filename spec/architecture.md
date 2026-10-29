# Architecture

## Components

```
                         ┌──────────────── router: `serve` ────────────────┐
 coordinator ──HTTP────▶ │  HTTP API ── channel registry ── notification   │
 (Python, curl)  :8790   │                 │                 records      │
                         │        link listener (router.sock)              │
                         └────────────────────┬────────────────────────────┘
                                              │ NDJSON, one connection per shim
                         ┌────────────────────┼────────────────────┐
                         ▼                    ▼                    ▼
                  shim `channel`        shim `channel`        shim `channel`
                  id=implementer_<uuid> id=…                  id=…
                         │ stdio MCP           │                    │
                         ▼                    ▼                    ▼
                  Claude Code session   Claude Code session   Claude Code session
```

| Component | Process | Responsibility |
|---|---|---|
| HTTP API | router | Five operations; the `Host` and `Content-Type` guards; the error envelope |
| Channel registry | router | A map from channel ID to link connection, holding connected channels only |
| Notification records | router | Notification states, ack timeouts, a cap of 1000 records |
| Link listener | router | Accepts shim connections on the Unix socket; one reader goroutine per connection |
| MCP server | shim | MCP over stdio (official Go SDK), the channel capability, `instructions`, writing channel notifications |
| Link client | shim | Connects after the MCP handshake, sends `hello`, turns `notify` frames into notifications, sends `ack`, applies the retry rule (D-7) |

## Flows

### Router startup

1. Bind the HTTP listener, which must be a loopback address. If the port is taken (another router, for example), exit 1. This bind doubles as the single-instance check.
2. Create the socket directory with mode 0700 if it's missing. Remove any stale socket file, bind the socket, and set it to mode 0600. Anything else at that path is an error, and so is a socket something still listens on (another router on another port): exit 1.
3. Log `router started`. `GET /healthz` now returns 200.

### Registration

```
Claude Code ──spawn──▶ shim (YASDEF_CHANNEL_ID=X)
shim: missing or invalid X → log it and exit 2 (Claude Code shows the server as failed in /mcp)
Claude Code ⇄ shim: MCP initialize / initialized
shim ──connect router.sock──▶ router
shim ── hello{channelId:X, pid} ──▶ router
router: X is free → registry[X] = connection   ◀── ok ──
        X is taken → ◀── error{code:"channel_id_in_use"} ── and close   (the shim applies D-7)
```

**`ok` is always the first frame on a connection.** Registration holds the connection's write lock from inserting X into the registry until `ok` is written. A notify handler that finds X must take the same lock, so a POST arriving during registration waits until `ok` is on the wire. If writing `ok` fails, X is removed and the connection closed.

### Notify (the E1b path)

```
coordinator ── POST /v1/channels/X/notifications {content} ──▶ router
router: guards (Host, Content-Type, body ≤ 64 KiB), then look up X (404 if absent)
router: create record N (state sent), then write notify{id:N, content} to X's link
        write error, or the write not done within the ack timeout (a shim that stopped reading)
                    → N failed{channel_lost}, X removed, 502 channel_lost
router ── 202 {notificationId:N, state:"sent"} ──▶ coordinator
router: time.AfterFunc(ack timeout 5 s) → if N is still sent: failed{timeout}
shim: write notifications/claude/channel {content} to stdout
shim ── ack{id:N} ──▶ router: N written      (ack{id:N, error} → failed{shim_error})
coordinator ── GET /v1/channels/X/notifications/N ──▶ router: {state:"written"}
Claude Code: <channel source="yasdef_channel">content</channel>
             (an idle session starts a turn; a busy one gets it on its next turn; there is no ack)
```

The record is created **before** the frame is written, so a fast `ack` always finds it.

### Disconnect

When the session ends, Claude Code closes the shim's stdin and the shim exits. The router's reader sees EOF on the link, removes X from the registry, and marks X's notifications still in `sent` as `failed{channel_lost}`. The same happens for any link error.

Two rules keep reconnecting and duplicate rejection (D-8) from conflicting:

1. **Whichever side decides the link is broken closes the socket.** Examples: a protocol error or shutdown on the router side, a write error on the shim side. On a local Unix socket the other side then sees EOF at once, so there's no half-open link that keeps an ID taken.
2. **Cleanup removes the ID only if the registry still maps it to the closing connection.** A stale cleanup can then never remove a newer registration of the same ID.

As a result, a shim that lost its link and retries 5 s later (D-7) finds its ID free and registers normally. `channel_id_in_use` happens only while a *different* live connection holds the ID.

### Shim connection rule (D-7)

```
connect ─fail─▶ wait 5 s ─▶ connect ─fail─▶ exit 1
   │ ok                         │ ok
   ▼                            ▼
 registered ─link lost─▶ wait 5 s ─▶ connect …     (each incident gets one retry)
```

An `error` frame counts as a failed attempt. A retry that succeeds resets the rule for the next incident. A retry uses the same channel ID; it isn't treated as a duplicate, because the router removed the ID when the old connection closed (see Disconnect).

### Shutdown (SIGINT or SIGTERM)

Stop the HTTP server (`http.Server.Shutdown`, at most 5 s). Close the link listener and all links; shims then follow D-7. Remove the socket file and exit 0. Notification records are discarded (D-5).

## Notification lifecycle

```
 sent ──ack ok──────────▶ written                (terminal)
   ├──ack error─────────▶ failed{shim_error}     (terminal)
   ├──link lost─────────▶ failed{channel_lost}   (terminal)
   └──no ack within 5 s─▶ failed{timeout}        (terminal)
```

- The first terminal state wins. A late `ack` after a timeout is logged at debug level and ignored.
- `written` means the shim wrote the MCP notification to Claude Code's stdin pipe without error. That is the most the router can observe (see Q-2).
- A broken stdout never produces `ack error`: the shim's write ends it with SIGPIPE, so the notification becomes `failed{channel_lost}` (channel-shim.md §1.5).
- Records are kept in insertion order, and the oldest is dropped when there are more than 1000. Records outlive their channel, so a caller can still read `failed{channel_lost}` after a disconnect.

## Concurrency

- **Registry:** a map behind a `sync.RWMutex`. It's held only for lookups and updates, never during I/O.
- **Notification records:** a map plus an insertion-order list behind one mutex. Each record has a stop-able `time.AfterFunc` timer, stopped when the record reaches a terminal state.
- **Lock order:** the connection's write lock first, then the registry lock, never the reverse. Registration takes the registry lock briefly while holding the connection lock. Notify handlers look the channel up, release the registry lock, and only then take the connection lock.
- **Link connection:** writes are serialized by a per-connection mutex, so frames never interleave and sequential notifications keep their order. One reader goroutine per connection decodes frames and applies `ack`s. When the connection closes, that goroutine is the single cleanup path: it removes the channel, only if the registry still points at this connection, and fails that channel's pending records.
- **Shim:** the MCP SDK runs its own loop over stdio. The link client runs in one goroutine and writes notifications through the SDK connection (`Connection.Write` is documented as safe for concurrent calls).
- **Shutdown:** every goroutine ends when the root `context.Context` is cancelled or its connection closes.
- **Testing timing:** the ack timeout and the 5 s retry delay are parameters, so tests run them in milliseconds without a clock abstraction.

## Limits

| Limit | Value |
|---|---|
| HTTP request body (so the content too) | 64 KiB |
| Link frame | 1 MiB |
| Notification records kept | 1000 (the oldest is dropped) |
| Ack timeout | 5 s (`--ack-timeout`) |
| One link write | the ack timeout; past it the link is closed |

## Package layout (planned)

```
cmd/yasdef-channel-router/  main: subcommands serve | channel | version, flags, signals, version variables
internal/router/            HTTP API and guards, channel registry, notification records, link listener
internal/shim/              MCP server (go-sdk), notification emitter, link client, retry rule
internal/link/              frame types and the NDJSON codec, shared by router and shim
test/integration/           //go:build integration
```

Dependency rule: `internal/shim` and `internal/router` never import each other. They share only `internal/link`.
