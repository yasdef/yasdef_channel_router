# Architecture

## Components

```
                    ┌─────────────────────────── one OS user, one machine ───────────────────────────┐
                    │                                                                                 │
 coordinator ──HTTP─┼──▶ ┌──────────────────────── router: `serve` ─────────────────────────┐          │
 (Python, curl)  :8790   │  controlapi ── registry ── notify tracker      session resolver ─┼──▶ `claude agents --json`
                    │    │       │            │            │                                 │          │
                    │    │       └────────────┴──── link listener (router.sock) ────────────┘          │
                    │    └──────────────────────────────────┬──────────────────────────────────┘          │
                    │                          NDJSON v1   │   (one connection per shim)                  │
                    │         ┌────────────────────────────┼────────────────────────────┐                 │
                    │         ▼                            ▼                            ▼                 │
                    │   shim `channel`               shim `channel`               shim `channel`         │
                    │   id=implementer_<uuid>        id=…                         id=…                   │
                    │      │ stdio MCP                  │                            │                   │
                    │      ▼                            ▼                            ▼                   │
                    │   Claude Code session         Claude Code session         Claude Code session      │
                    └─────────────────────────────────────────────────────────────────────────────────────┘
```

| Component | Process | Responsibility |
|---|---|---|
| `controlapi` | router | HTTP server, authentication, `Host` check, request IDs, error envelope, request validation, translating API models |
| `registry` | router | Channel records, the channel state machine, the single-holder rule for channel IDs, retention of disconnected records |
| `notify` | router | Notification records and their state machine, per-channel FIFO queues, idempotency keys, retention |
| `link` (router side) | router | Unix-socket listener, peer-UID check, frame codec, heartbeats, one session object per connection |
| `session` | router | Best-effort lookup of Claude sessions through `claude agents --json`: a cache, one call in flight at a time, timeouts |
| `link` (shim side) | shim | Connects to the router, reconnects with backoff, sends `hello` and `mcp_state`, receives `notify`, sends `ack` |
| `mcpchannel` | shim | MCP server over stdio (official Go SDK), the channel capability, `instructions`, writing channel notifications. **The only package that writes to stdout.** |
| `config` | both | Flags, then environment, then defaults; validation |

## Startup and discovery

1. `serve` loads its configuration, then creates or validates the state directory (mode 0700, owned by the current user).
2. Single instance: if `router.sock` exists and accepts a connection, exit with code 1 and `router already running`. If it exists but nothing answers, remove it as stale.
3. Load the token file. If it's missing, create it with 32 random bytes, hex-encoded, mode 0600. Refuse to start if its permissions are wider than 0600.
4. Bind the link socket (mode 0600) and the HTTP listener, which must be a loopback IP. Port 0 is allowed; the OS picks the port.
5. Write `router.json` atomically (temp file, then rename): `{"listen": "127.0.0.1:8790", "pid": …, "version": …, "startedAt": …, "socket": …}`.
6. Log `router started`. `GET /healthz` now returns 200.

Coordinators find the router through `router.json` and authenticate with the token file. Both live in the state directory (see operations.md).

## Flows

### Registration

```
Claude Code ──spawn──▶ shim(channel, YASDEF_CHANNEL_ID=X)
shim: start MCP stdio server at once (never waits for the router)          FR-7
shim ──connect router.sock──▶ router: peer-UID check
shim ── hello{v:1, channelId:X, shim{pid,ppid,version}, mcp{initialized:false}} ──▶ router
router: validate X, then check the single holder for X
  ok        ◀── welcome{v:1, heartbeatMs:5000} ──    channel X: registered
  conflict  ◀── reject{code:channel_id_in_use} ──    shim logs it, retries every 5 s
Claude Code ⇄ shim: MCP initialize / initialized
shim ── mcp_state{initialized:true, client{name,version}, protocolVersion} ──▶ router
router: channel X becomes ready
```

### Notify (the E1b path)

```
coordinator ── POST /v1/channels/X/notifications {content, meta, waitFor:"written"} ──▶ router
router: authenticate, validate, check idempotency key, check channel X is ready, check queue limit
router: create notification N (accepted), add it to X's FIFO queue
X's writer: send notify{notificationId:N, content, meta+reserved} on the link      N: forwarded
shim: write the JSON-RPC notification notifications/claude/channel to stdout
shim ── ack{notificationId:N, result:"written"} ──▶ router                          N: written
router ── 202 {notification N, state:"written"} ──▶ coordinator   (waitFor reached, or timeout)
Claude Code: <channel source="yasdef_channel" channel_id="X" notification_id="N">content</channel>
             (an idle session starts a turn; a busy one gets it on its next turn; there is no ack)
```

### Status

```
coordinator ── GET /v1/channels/X/status ──▶ router
router: copy channel X's fields from the registry and its counters from notify
session resolver: cached `claude agents --json` (TTL 1 s; one call in flight; 5 s timeout)
  match entry.pid == shim.ppid     → resolvedBy:"pid"
  else entry.name == X (interactive) → resolvedBy:"name"
  else                              → resolvedBy:"none" plus a reason
router ── 200 ChannelStatus ──▶ coordinator
```

### Disconnect and router restart

- **Session ends:** Claude Code closes the shim's stdin. The shim closes the link and exits 0. The router marks channel X `disconnected`. Notifications not yet acknowledged become `failed`: `channel_disconnected` if never forwarded, `outcome_unknown` if forwarded but not acknowledged.
- **Heartbeat loss:** after 3 missed `ping`s, at the default 5 s interval, the router closes the link and handles it as a session end.
- **Router restart:** shims see the link close and reconnect with exponential backoff: 100 ms doubling to 5 s, with ±20 % jitter. Each sends `hello` and, if MCP is already initialized, `mcp_state`. Channel records are rebuilt; notification history is gone (D-5).
- **Retention:** a disconnected channel record stays visible for `--channel-retention` (15 min), then is removed. A new `hello` for the same ID replaces a disconnected record.

### Shutdown (SIGINT or SIGTERM)

1. Stop accepting HTTP requests and drain in-flight ones (`http.Server.Shutdown`, bounded by `--shutdown-timeout`, 10 s).
2. Mark queued notifications `failed: router_shutdown`.
3. Send `shutdown{reason}` to every shim, then close the links. Shims keep retrying in the background.
4. Close the link listener, then remove `router.sock` and `router.json`. Exit 0.

## State machines

### Channel

```
            hello ok              mcp_state{initialized}
  (none) ───────────▶ registered ─────────────────────▶ ready
                          │                              │
                          │ link closed / heartbeat lost │
                          ▼                              ▼
                     disconnected ◀──────────────────────┘
                          │  retention expired, or a new hello for the same ID
                          ▼
                       (removed)
```

- Notifications are accepted only in `ready`. In `registered` the API returns 409 `channel_not_ready`; in `disconnected`, 409 `channel_not_connected`.
- `ready` means the MCP handshake finished. It does **not** prove that Claude Code registered the server as a channel (Q-3). A missing `--dangerously-load-development-channels` flag, or an organization policy, still makes Claude Code drop events silently.

### Notification

```
 accepted ──forward on link──▶ forwarded ──ack written──▶ written      (terminal: success)
    │                              │
    │                              ├─ack error──────────▶ failed{shim_write_error}
    │                              └─link lost──────────▶ failed{outcome_unknown}
    ├─link lost before forward──────────────────────────▶ failed{channel_disconnected}
    └─router shutting down──────────────────────────────▶ failed{router_shutdown}
```

- `written` is the strongest guarantee available. The shim wrote the MCP notification to Claude Code's stdin pipe without error. Claude Code gives no further acknowledgement.
- There is no automatic retry from any state (D-6).

## Concurrency model

- **Registry:** a single `sync.RWMutex` over a map from channel ID to record. Records are copied out for reads, so HTTP handlers never hold the lock during I/O.
- **One link session per shim connection:** a reader goroutine decodes frames, and a writer goroutine drains a bounded channel of outgoing frames. Writes go through that goroutine, so frames never interleave. A ticker drives heartbeats.
- **Per-channel FIFO:** the notification queue belongs to the channel's link session, with capacity `--max-pending-per-channel` (32). If it's full, the API returns 429 `too_many_pending`.
- **Waiting for `written`:** a notification record exposes a done channel that closes on any terminal state. The handler waits on it, its own timeout, and the request context.
- **Session resolver:** `singleflight` around the `claude` subprocess (`exec.CommandContext` with a 5 s timeout), plus a cache with a time-to-live.
- **Shim:** the MCP SDK runs its own loop over stdio. The link client runs in its own goroutine and calls the emitter, which writes notifications through the SDK connection (`Connection.Write` is documented as safe for concurrent calls).
- **Shutdown:** every goroutine is tied to a root `context.Context` cancelled by the signal handler. Tests assert no leaks with `goleak.VerifyTestMain`.

## Limits

| Limit | Default | Flag |
|---|---|---|
| Live and retained channels | 256 | `--max-channels` |
| Content size per notification | 64 KiB (UTF-8 bytes) | `--max-content-bytes` |
| Caller meta keys / key length / value length | 16 / 64 / 1024 | — |
| Unacknowledged notifications per channel | 32 | `--max-pending-per-channel` |
| Retained notification records | 10 000 or 1 h, whichever comes first | `--max-notifications`, `--notification-retention` |
| Link frame size | 1 MiB | — |
| HTTP request body | max content + 16 KiB | — |
| Timeout when waiting for `written` | 2 s by default, 30 s maximum | request field `timeoutMs` |

## Package layout (planned)

```
cmd/yasdef-channel-router/   main: subcommand dispatch (serve | channel | version), signal handling, wiring
internal/config/             flags, environment, defaults, validation (both modes)
internal/controlapi/         HTTP handlers, middleware (auth, Host check, request ID, recovery, body limit), error envelope
internal/registry/           channel records and state machine
internal/notify/             notification records, per-channel FIFO, idempotency, retention
internal/link/               NDJSON frame codec (v1), router listener, shim client, peer credentials
internal/session/            `claude agents --json` resolver
internal/mcpchannel/         shim MCP server, channel capability, notification emitter (owns stdout)
internal/statedir/           state directory, token and router.json files, permission checks
internal/version/            Version and Commit, set through -ldflags
test/integration/            //go:build integration — real binary, fake MCP client over stdio, HTTP calls
```

Dependency rule: `internal/mcpchannel` and `internal/link` (shim side) never import router packages, and router packages never import `mcpchannel`. A shim and the router share only `link` frame types, `config`, and `version`.
