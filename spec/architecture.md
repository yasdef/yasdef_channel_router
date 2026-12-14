# Architecture

## Components

```
                         ┌──────────────── router: `serve` ────────────────┐
 coordinator ──HTTP────▶ │  HTTP API ── channel registry ── notification   │
 (Python, curl)  :8790   │                 │                 records      │
 client commands ──────▶ │  control listener (control.sock) ─┘             │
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
| HTTP API | router | Six operations, one of them an event stream; the `Host` and `Content-Type` guards; the error envelope |
| Channel registry | router | A map from channel ID to link connection, holding connected channels only |
| Notification records | router | Notification states, ack timeouts, a cap of 1000 records |
| Control listener | router | Accepts client commands on `control.sock`: one request per connection, answered through the same code as the HTTP API |
| Link listener | router | Accepts shim connections on the Unix socket; one reader goroutine per connection |
| Session resolver | router | One shared observation of `claude agents --json` for every reader |
| Client commands | client (`notify`, `session start`, `session resume`) | One action per run through the control socket; print the last API object observed, map the outcome to an exit code. `session start` and `session resume` also open the Terminal window that launches the session |
| MCP server | shim | MCP over stdio (official Go SDK), the channel capability, `instructions`, writing channel notifications |
| Link client | shim | Connects after the MCP handshake, sends `hello`, turns `notify` frames into notifications, sends `ack`, applies the retry rule (D-7) |

## Flows

### Router startup

1. Bind the HTTP listener, which must be a loopback address. If the port is taken (another router, for example), exit 1. This bind doubles as the single-instance check.
2. Create the socket directory with mode 0700 if it's missing. Remove any stale socket file, bind the socket, and set it to mode 0600. Anything else at that path is an error, and so is a socket something still listens on (another router on another port): exit 1. Then bind `control.sock` in the same directory by the same rules.
3. Log `router started` and start the session resolver. `claude` isn't looked up at startup: delivery doesn't need it. `GET /healthz` now returns 200.

### Registration

```
Claude Code ──spawn──▶ shim (YASDEF_CHANNEL_ID=X)
shim: missing or invalid X → log it and exit 2 (Claude Code shows the server as failed in /mcp)
Claude Code ⇄ shim: MCP initialize / initialized
shim ──connect router.sock──▶ router
shim ── hello{channelId:X, pid, ppid} ──▶ router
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

### Client request over the control socket (P-3a)

```
client command ──connect control.sock──▶ router
client ── request{op, channelId, content} ──▶ router
router: decode; a bad frame, unknown op, missing field or content over 64 KiB → error{code} and close
router: run the op through the code the HTTP handlers call:
        channels     → result{channel list}
        wait_channel → wait for the registry's registration signal → result{list entry}
        status       → the status flow below → result{status}
        notify       → the notify flow above (record, then the inline link write)
                       → event{Notification}, wait for the record's settle signal → result{Notification}
router: log op, channel_id, outcome, duration, then close
```

One goroutine per connection runs the request. A second goroutine reads the connection again: the client closing its end, or sending anything more, cancels the request, which then ends without a final frame. The waits use signals, not polling: the registry closes and replaces a channel on every registration, and a record closes its `settled` channel when it leaves `sent`. A notification whose client left still settles as usual.

### Start and resume (P-3a)

```
session start ──channels──▶ router            unreachable → exit 1; ID listed → exit 1; nothing launched
session start ──osascript──▶ Terminal window: cd <cwd> && exec claude --mcp-config '<inline JSON>' --dangerously-load-development-channels …
                             operator confirms the warning → Claude Code spawns the shim → the registration flow above
session start ──wait_channel──▶ router        returns on the registry's registration signal, or the command's timeout → exit 1
session start ──status──▶ router              printed, exit 0

session resume ──channels──▶ router           as start
session resume ──claude agents --json         its sessionId listed with a pid → exit 1; lookup failed → exit 1; nothing launched
session resume ──osascript──▶ Terminal window: as start, plus --resume <session-id>
session resume ──wait_channel──▶ router       as start
session resume ──status──▶ router, every 250 ms until it reports a session ID
                                              that ID → exit 0; another ID (a copy) → exit 1; none by the timeout → exit 1; the last status printed
```

The client command owns the launch; the router only sees a shim register, as for a session a person launched. The window and the session belong to the operator once `osascript` returns, whatever the command's outcome. The command writes no files: the MCP config is passed inline.

### Session lookup: one call, many readers (P-2)

`claude agents --json` is expensive (a process, about 0.15 s) and lists every session on the machine. So the router runs it in one place and shares each result:

```
              Resolver: at most one call per second, only while someone is subscribed
                  │ the same list, put into each subscriber's mailbox
     ┌────────────┼────────────────┐
 /status X     /status Y        /events X             each request = one subscriber
 wait for it   wait for it      wait, then again for every new list
 X's line      Y's line         X's line, sent only if it changed
```

| Who | Is responsible for |
|---|---|
| `session.CLI` (cli.go) | one run of `claude agents --json`: the timeout, and the failure reason |
| `session.Resolver` (resolver.go) | when to call, sharing one result, reuse within 1 s, one mailbox per subscriber, releasing everyone on shutdown |
| `nextObservation` (observation.go) | one request's wait: the next list, the channel's disconnect (404), or the request's end (no response) |
| `observationOf` (observation.go) | picking the channel's line by the shim's parent PID (D-14), or the reason there is none |
| `/status` (api.go), `/events` (events.go) | one subscriber each: answer once, or keep answering on change |

A mailbox holds one list. A newer list replaces an unread older one, so a slow reader never holds up the others. A subscriber gets only lists from calls that started after its channel registered.

### Status with the session (P-2)

```
coordinator ── GET /v1/channels/X/status ──▶ router
router: look up X (404 if absent)
router ── Subscribe(after: X's connectedAt) ──▶ session resolver
          a result under 1 s old, else the next call (claude agents --json)
router: wait for the first snapshot, X's removal (404), or the client leaving or shutdown (no response)
router: entry with pid == X's ppid → session; no entry → no_matching_session; failed call → its reason
router: read X's counters, cancel the subscription
router ── 200 {channel, notifications, session, sessionResolution} ──▶ coordinator
```

Only status and events wait for the resolver. Notify, the channel list and `/healthz` never do, so delivery keeps working while `claude` hangs or is missing.

### Event stream (P-2)

```
coordinator ── GET /v1/channels/X/events ──▶ router
router: look up X (404 if absent), subscribe as for status, wait for the first snapshot
        (X removed meanwhile → 404 JSON; client gone or shutdown → no response)
router ── 200 text/event-stream, data: {session, sessionResolution} ──▶ coordinator
loop:   next snapshot → match X's ppid → send only if session, resolvedBy or error changed
        X removed, client gone, resolver stopped or write error → end the response, no final event
```

The handler holds the `channel` it looked up, never the ID, so a newer registration of X never appears on an old stream. While a stream is open, its subscription keeps the resolver polling once a second.

### Disconnect

When the session ends, Claude Code closes the shim's stdin and the shim exits. The router's reader sees EOF on the link, removes X from the registry, and marks X's notifications still in `sent` as `failed{channel_lost}`. The same happens for any link error. Removal also closes the channel's `done` signal, so a status request still waiting for X gets 404.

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

Stop the session resolver, which releases its subscribers at once, the HTTP server (`http.Server.Shutdown`, at most 5 s), and the control listener, which closes its open connections without a final frame. `Shutdown` doesn't end event streams by itself; the closed subscriptions do, so open streams end silently well within the limit. Wait for all three. Close the link listener and all links; shims then follow D-7. Remove both socket files and exit 0. Notification records are discarded (D-5).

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
- **Session resolver:** one goroutine makes the `claude agents --json` calls: one at a time, starts at least 1 s apart, and only while a subscription exists (after a call slower than 1 s, one more may start before a reader's cancellation is seen). Each subscription is one slot holding the newest snapshot whose call started after the time the subscriber passed (the channel's registration). The resolver replaces that value without blocking, so one reader never delays another. A result is reused if it's less than 1 s old when a reader arrives; a waiting reader takes the next usable one whatever its age. Its mutex is never held during a call or while taking another lock. Cancelling it closes every subscription at once, closes later ones immediately, and publishes nothing from the cancelled call.
- **Shim:** the MCP SDK runs its own loop over stdio. The link client runs in one goroutine and writes notifications through the SDK connection (`Connection.Write` is documented as safe for concurrent calls).
- **Shutdown:** every goroutine ends when the root `context.Context` is cancelled or its connection closes.
- **Testing timing:** the ack timeout, the 5 s retry delay and the session list interval, timeout and wait delay are parameters, so tests run them in milliseconds without a clock abstraction.

## Limits

| Limit | Value |
|---|---|
| HTTP request body (so the content too) | 64 KiB |
| Content of a control socket request | 64 KiB |
| Link frame | 1 MiB |
| Notification records kept | 1000 (the oldest is dropped) |
| Ack timeout | 5 s (`--ack-timeout`) |
| One link write | the ack timeout; past it the link is closed |
| Session list calls | one at a time, starts at least 1 s apart |
| One session list call | 5 s, plus 1 s for output pipes to close |
| Session list reuse | 1 s from the call's start |

## Code map

Each hop has a server and a client. The shim is a client towards the router and a server towards Claude Code:

```
coordinator ──HTTP──▶ router ──Unix socket──▶ shim ──stdout──▶ Claude Code
   client      server   link server   link client  MCP server    MCP client
```

### Binary (`cmd/yasdef-channel-router`)

One binary; the subcommand picks the mode (D-1). `main` only wires: it reads the configuration, turns SIGINT and SIGTERM into a cancelled context, calls the package, and returns its exit code. Logs always go to stderr: JSON for `serve` and `channel`, text for the client commands.

| Subcommand | Calls | Configuration |
|---|---|---|
| `channel` | `shim.Run`, then `shim.ExitCode` | Environment (`channelConfig`) |
| `serve` | `router.Listen` (twice: `router.sock` and `link.ControlSocketPath`), `ServeLinks`, `ServeControl`, `ServeAPI`, `session.Resolver.Run` | Flags |
| `notify` | `client.New`, `Client.Notify`, then `reportClient` | Flags and two arguments (`parseNotifyFlags`) |
| `session start` | `client.New`, `Client.Start`, then `reportClient` | Flags and extra claude args after `--` (`parseStartFlags`), which also resolve `--cwd`, `--claude-bin` and this binary to absolute paths and draw the random channel ID |
| `session resume` | `session.NewCLI` (its `List` goes into `client.Config`), `client.New`, `Client.Resume`, then `reportClient` | The session ID first, then `start`'s flags without `--name` (`parseResumeFlags`, through `parseLaunchFlags`, which both share). The session ID must be a lowercase UUID |
| `version` | — | — |

`reportClient` (main.go) is the one place a client command ends: it prints the API object the client returned, even on failure, and maps any error the action reports to exit 1. Usage errors are exit 2 before anything is sent; flags are parsed as for `serve`, and `-h` prints the usage. Notification content never appears in the command's own messages; the flag parser's messages may repeat the command line.

`defaultSocketPath` lives here because both modes use it, and the two packages never import each other. Their only shared code is `internal/link`: the frame types, the NDJSON codec, `ValidChannelID`, and `ControlSocketPath`, the one rule for where `control.sock` lives.

### Router (`internal/router`), one process

| Object | File | Role |
|---|---|---|
| `Router` | router.go | Holds the state both listeners share: the registry, the records, the ack timeout, and the `SessionSource` (the session resolver, a fake in tests). |
| HTTP API | http.go, api.go, observation.go | http.go: the server, the guards (`Host` check, panic recovery, request log), and the one table from error code to HTTP status. api.go: the five JSON handlers, and the functions behind them that the control listener calls too. events.go: the event stream; `statusRecorder.Unwrap` lets it flush through the request log. observation.go: `observationOf`, from a snapshot and a parent PID to the `session` and `sessionResolution` fields (shared by both endpoints), and `nextObservation`, the wait for a snapshot. A request that ends without a response aborts with `http.ErrAbortHandler` and is logged with status 0. |
| Control listener | control.go | `ServeControl` accepts; `serveControl` reads one request, starts the client-leave watcher, runs the op through `channelList`, `waitRegistered`, `channelStatus` or `sendNotification` (the functions behind the HTTP handlers in api.go), sends the frames, logs and closes. A `notify` with `ifFirst` is sent only if `channel.claimFirst` succeeds, and otherwise answered with `body: null`. |
| `registry` | registry.go | Channel ID → `channel`, connected channels only. A `channel` is one registration: its `linkConn`, the PIDs of the shim and of its parent (D-14), its counters, and `done`, which `remove` closes. `claimFirst` checks and claims, under the channel's mutex, that it has had no notification. `waitRegistered` waits on the `registered` signal. |
| `records` | records.go | Notification states, one ack-timeout timer each, at most 1000. They outlive their channel. A record's `settled` closes when it leaves `sent`. |
| Link listener | link.go | `Listen` creates the socket; `ServeLinks` accepts. Each connection gets one goroutine, `serveLink`: `register`, then `readAcks` until the link closes, then cleanup. `linkConn` serializes writes to one link. |

### Client (`internal/client`), one process per command

It knows nothing about channels, records or the shim: it sends one request and reads the frames the router pushes ([P-3a design](feature_design/p-3a-session-lifecycle.md)).

| Object | File | Role |
|---|---|---|
| `Client`, `Config` | client.go | `New` validates the link socket path and the command's timeout; requests go to `link.ControlSocketPath`. `Config.List` is the session listing `Resume` checks, and `Config.StatusInterval` its pause between status reads (250 ms by default). Its errors are sentinels and the type `routerError` (an `error` frame); `cmd` maps any error to exit 1. Only `ErrRouterUnreachable` is exported, for `cmd`'s hint to start `serve`. |
| `call` | control.go | Dials the control socket (a failure is `ErrRouterUnreachable`), sends one `request`, hands each `event` body to the caller, and returns the `result` body or a `routerError`. The timeout or a signal closes the connection, so the router stops the request too. |
| `Start`, `StartOptions` | start.go | `channels` (refuses an ID already listed), `Config.Open` with the Terminal command, `wait_channel`, then `status`, whose body it returns. Reaching the timeout while waiting for the channel is `errNotRegistered`, pointing to operations.md's troubleshooting for the likely causes. |
| `Resume` | start.go | `Start`'s steps with the session ID: after `channels`, `Config.List` must succeed and list no entry with that `sessionId` and a `pid` (`errLookupFailed`, `errSessionOpen`); the Terminal command adds `--resume`; then `status` until it reports a session ID. Another ID is `errCopied`, none by the timeout `errUnverified`; both return the last status. |
| `terminalCommand`, `openTerminal` | terminal.go | The shell command a Terminal window runs: every value single-quoted for the login shell, the MCP config as inline JSON. `openTerminal`, the default `Config.Open`, runs `/usr/bin/osascript`; tests inject their own. |
| `Notify` | notify.go | First the tools hint (`toolsHint`) as a `notify` request with `ifFirst`: a hint that is sent must end `written`, or `Notify` fails without sending the content. Then one `notify` request with the content. A `written` result is success and `failed` is `errDeliveryFailed`. A connection that ends before the result, or the timeout, is `errNotConfirmed` with the event's record, unless that record already shows the outcome. Nothing is resent. |

### Session list (`internal/session`), in the router's process and in `session resume`

It knows nothing about channels or HTTP ([P-2 design](feature_design/p-2-session-state.md)).

| Object | File | Role |
|---|---|---|
| `Snapshot` | snapshot.go | The result of one listing call: the entries or the reason it failed. `Find` matches by PID only (D-14); an entry without `pid` never matches. An entry's `cwd` is read only by `session resume`; `/status` copies the other fields one by one. |
| `CLI` | cli.go | `List` runs `<claude> agents --json` without a shell, in its own process group, with no stdin and a timeout. It keeps neither stderr nor, on failure, stdout. |
| `Resolver` | resolver.go | `Run` makes the calls; `Subscribe` hands out the shared snapshots (Concurrency). It logs a failure's reason when it changes. |

### Shim (`internal/shim`), one process per session

| Object | File | Role |
|---|---|---|
| `Run` | server.go | Validates the channel ID (exit 2), builds the three objects below, starts the link client once the handshake is done, and maps how the run ended to an exit code. |
| `server` (`*mcp.Server`, SDK) | server.go, `newServer` | Faces Claude Code: answers `initialize` with the capability, `instructions` and an allowed protocol version, and calls back on `notifications/initialized`. |
| `transport` (`channelTransport`) | emitter.go | Wraps the SDK's stdio connection. Its `emit(content)` writes one `notifications/claude/channel`, which the SDK has no API for. |
| `client` (`linkClient`) | client.go | Faces the router. One per process. `run` loops over attempts under D-7; each `session` is one connection: `hello`, `ok`, then `notify` → `emit` → `ack`. |

The link client knows nothing about MCP: `Run` hands it `transport.emit` as a function.

How the shim ends:

| Event | Path | Exit |
|---|---|---|
| Invalid channel ID | `Run` returns before serving | 2 |
| Session ends (stdin EOF) | `server.Run` returns; `Run` cancels the link client, which closes the link | 0 |
| SIGINT or SIGTERM | `cmd` cancels the context; same path | 0 |
| Router unreachable after the retry | `linkClient.run` returns an error and cancels the MCP session | 1 |

### Registration through the code

1. Claude Code finishes the handshake; the SDK calls back, and `Run` starts `linkClient.run`.
2. `session` (shim) dials and sends `hello`, with the parent PID that `Run` read at startup.
3. `register` (router, link.go) validates the ID and, holding the link's write lock, inserts it with `registry.register` and writes `ok`, or writes `error` and closes.
4. `session` reads `ok` and starts relaying. An `error` or a failed dial goes back to `run`, which applies D-7.

### One notification through the code

1. `notifyChannelByChannelID` (router, api.go) creates the record in `sent`, then writes `notify` to the channel's link.
2. `session` (shim, client.go) reads the frame and calls `relay`, which calls `emit` (emitter.go), which writes the line to stdout.
3. `relay` returns the `ack`, and `session` writes it to the link.
4. `readAcks` (router, link.go) applies it through `records.ack` (records.go): `written`, or `failed{shim_error}` for an ack with an error. With no ack, the timer makes it `failed{timeout}`.
5. The coordinator reads the state with `getNotificationById`.

### Status through the code

1. `requestStatusByChannelID` (router, api.go) looks the channel up and subscribes with its `connectedAt`.
2. `nextObservation` (observation.go) waits for the snapshot, the channel's `done`, or the request's end.
3. `observationOf` matches the channel's `ppid` with `Snapshot.Find` (session, snapshot.go). The handler then reads the counters and writes the response; returning cancels the subscription.

### A client `notify` through the code

1. `runNotify` (cmd, notify.go) parses the flags and the two arguments, then calls `Client.Notify` under the `--timeout` limit.
2. `call` (client, control.go) dials `control.sock` and sends `request{op:"notify","ifFirst":true}` with the tools hint. On a channel's first notification it goes through steps 3 and 4; otherwise the router answers `body: null`. Then `call` dials again and sends `request{op:"notify"}` with the content.
3. `controlNotify` (router, control.go) checks the request, claims the channel's first notification for `ifFirst`, and calls `sendNotification`, the code behind the HTTP POST: the record, then the inline link write. It sends the record as an `event`, waits for the record's `settled` signal, and sends it again as the `result`.
4. `Notify` turns the result into success or `errDeliveryFailed`, and `reportClient` prints it and returns the exit code.

### Disconnect through the code

1. The shim exits, which closes its end of the link.
2. `readAcks` sees EOF, and `serveLink` cleans up: `registry.remove` (only if the ID still maps to this registration, which also closes `done`), close the link, then `records.failPending`, which turns the channel's records still in `sent` into `failed{channel_lost}`.

## Package layout (planned)

```
cmd/yasdef-channel-router/  main: subcommands serve | channel | notify | session | version, flags, signals, exit codes, version variables
internal/router/            HTTP API and guards, control listener, channel registry, notification records, link listener
internal/shim/              MCP server (go-sdk), notification emitter, link client, retry rule
internal/link/              frame types (link and control socket) and the NDJSON codec, shared by router, shim and client
internal/client/            client commands: one request on the control socket each
internal/session/           Claude's session list, for the router and session resume
test/integration/           //go:build integration
```

Dependency rule: `internal/shim` and `internal/router` never import each other. They share only `internal/link`. `internal/session` imports neither, and the shim never imports it. `internal/client` imports only `internal/link` and `internal/session`, and nothing imports it but `cmd`.
