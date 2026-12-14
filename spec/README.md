# yasdef_channel_router — specification

- **Status:** draft v0.2, 2026-10-04. Specification and the MVP code; M0 spike results (2026-10-05) and the M5 smoke test (2026-11-05) are below. v0.2 simplifies v0.1 for the MVP (see "Changes from v0.1" at the end).
- **Target:** a small but solid MVP: minimal scope, complete error handling, tests, and linting.
- **First consumer:** experiment E1b in the `review42_experiments` repository. There, a coordinator pushes a prompt into a running interactive Claude Code session.

## Document map

| Document | Contents |
|---|---|
| [README.md](README.md) | Purpose, scope, glossary, requirements, decisions, open questions (this file) |
| [architecture.md](architecture.md) | Components, flows, notification lifecycle, concurrency, package layout |
| [control-api.md](control-api.md) | HTTP control API: operations, semantics, errors, examples |
| [channel-shim.md](channel-shim.md) | The MCP contract with Claude Code, and the shim ↔ router link protocol |
| [operations.md](operations.md) | Configuration, files, security, logging, running, preflight checklist, troubleshooting |
| [quality.md](quality.md) | Test strategy, quality gates, linting, definition of done |
| [proposals.md](proposals.md) | Proposals beyond the MVP, selected PoC requirements and open design questions |
| [Feature design template](feature_design/TEMPLATE.md) | One design per proposal taken forward, with its behavior, technical choices and acceptance scenarios |
| [implementation_plan.md](implementation_plan.md) | Shared implementation checklist, dependencies and milestone exit criteria |

The machine-readable API contract (OpenAPI 3.1) is a project artifact rather than part of the spec. It lives at the repository root: [../openapi.yaml](../openapi.yaml).

## Purpose

yasdef_channel_router lets programs push prompts into **already running Claude Code sessions** through [Claude Code Channels](https://code.claude.com/docs/en/channels). Programs address each session by a **channel ID**.

A program (a coordinator or a script) talks to one local router over HTTP. The router forwards each request to the right session through a small per-session process, the shim. Claude Code starts the shim as a stdio MCP server.

```
coordinator ──HTTP──▶ router (serve) ──unix socket──▶ shim (channel) ──stdio MCP──▶ Claude Code session
```

### Background: what a Claude Code channel is

- Claude Code sessions can message each other, but a program outside Claude Code (an external harness or coordinator) can't push a prompt into a running session directly. A channel gives it a way in: an MCP server that **Claude Code itself spawns** as a child process and talks to over stdin and stdout. The Channels reference requires the stdio transport.
- That server declares the capability `experimental["claude/channel"]`. It then writes `notifications/claude/channel` events, each carrying `content`, to its stdout.
- Claude sees each event as `<channel source="<server name>">content</channel>`. An idle session starts a turn by itself. Events that arrive during a busy turn are delivered together on the next turn.
- Claude Code sends **no acknowledgement**. It silently drops events from a server it didn't register as a channel.
- Channels are a research preview. A custom channel isn't on Anthropic's allowlist, so it loads only with `--dangerously-load-development-channels server:<name>`, which asks for confirmation on every launch.

### Router and shim

- The **router** is a long-running program the operator starts. It holds the one HTTP API and knows which channels are connected.
- The **shim** is the MCP channel server that Claude Code spawns. It's the same binary in another mode, and it is our code. After the MCP handshake it connects out to the router, says which channel it is, and relays notifications to its stdout.
- This split gives callers one address for every session, instead of one port per session to discover.

## Scope

**In scope for the MVP:**
- One router per OS user per machine.
- Many concurrent channels, one per Claude Code session.
- One-way delivery: router → session.
- The control API operations `getHealth`, `getAllChannels`, `requestStatusByChannelId`, `subscribeToEventsByChannelId`, `notifyChannelByChannelId`, and `getNotificationById`.
- The state Claude Code reports for each channel's session, from `claude agents --json`, matched by the shim's parent process (P-2, D-14), read once or followed as a server-sent event stream.
- Runs on macOS and Linux.

**Selected for the coordinator PoC after the MVP:** client subcommands for managing Claude Code sessions (D-12). The PoC must be able to resume a completed conversation by its Claude Code session ID and to launch a new session with a caller-selected model.

**Out of scope for now (later candidates):**
- Two-way channels (a reply tool) and permission relay.
- Keeping state across router restarts.
- Access from other machines, TLS, multiple users, an auth token.
- A metrics endpoint.
- Windows (named pipes).
- Claude Code's allowlisted `--channels` mode.
- **Shim reconnects with exponential backoff.** The MVP retries once, see D-7.
- Heartbeats to detect hung shims.
- Idempotency keys.
- Caller-supplied `meta`.
- Holding notifications until the session is idle.

## Glossary

| Term | Meaning |
|---|---|
| Router | `yasdef-channel-router serve`, the long-running local daemon with the HTTP API. |
| Shim | `yasdef-channel-router channel`, the per-session stdio MCP server that Claude Code spawns. |
| Channel | A router record for one connected shim, which means one Claude Code session. Identified by its channel ID. It exists only while the shim is connected. |
| Channel ID | Set in the session's MCP config (`YASDEF_CHANNEL_ID`). Recommended value: the Claude session name, for example `implementer_<uuid>`. |
| Server name | The MCP server key in Claude Code's config (`yasdef_channel`). Claude Code shows it as `source` in the `<channel>` tag and requires it in `server:<name>`. |
| Link | The Unix-socket connection between a shim and the router. |
| Control socket | `control.sock`, the router's Unix socket for client commands, next to the link socket. Each connection carries one request, answered with the HTTP API's objects ([control-api.md](control-api.md#control-socket)). |
| Notification | One request to deliver content to one channel, tracked from `sent` to `written` or `failed`. |
| Coordinator | Any program that calls the control API or runs the client commands. |
| Client command | A short-lived subcommand of the binary (`notify`, `session start` and `session resume`) that does one action through the control socket, prints the last API object it observed on stdout, and exits 0 on success, 1 when the action failed or was refused, and 2 on invalid arguments (D-15). |
| Visible session | An interactive Claude Code session in its own macOS Terminal window, launched by `session start` with this binary as its channel shim. The operator confirms the development-channels warning in it and closes it with `/exit` ([P-3a](feature_design/p-3a-session-lifecycle.md)). |
| Session | The Claude Code session behind a channel: the `claude agents --json` entry whose `pid` is the shim's parent process (D-14). Its session ID and name can change while the channel stays. |

## Requirements

### Functional

| ID | Requirement |
|---|---|
| FR-1 | After its MCP handshake, a shim registers with the router under its channel ID. The router rejects an ID already held by a connected shim. |
| FR-2 | `getAllChannels` lists the connected channels. |
| FR-3 | `requestStatusByChannelId` returns one channel's status: when it connected, the shim's PID, its notification counters, and the state Claude Code reports for its session, or why that can't be reported. It waits for a `claude agents --json` result taken after the channel registered ([P-2](feature_design/p-2-session-state.md)). |
| FR-4 | `notifyChannelByChannelId` is asynchronous. It sends the content to the channel's shim and returns 202 with a notification ID. The notification then becomes `written` when the shim acknowledges it, or `failed`. Sequential calls are delivered in order. Delivery is at most once, with no retries. |
| FR-5 | `getNotificationById` returns the current state of a notification. |
| FR-6 | `getHealth` reports that the router is running, so a preflight check can confirm it. |
| FR-7 | Shim connection rule (D-7): if the router can't be reached or the connection drops, the shim waits 5 s and tries once more; if that fails, the shim exits. |
| FR-8 | When a shim's connection closes, its channel is removed at once, and its notifications still in `sent` become `failed: channel_lost`. A status request or event subscription still waiting for that channel gets `channel_not_found`, and an open event stream for it ends. |
| FR-9 | `subscribeToEventsByChannelId` streams a channel's session observation as server-sent events: the current one first, then each change. It doesn't replay, and it ends without a final event when the channel disconnects or the router stops ([P-2](feature_design/p-2-session-state.md)). |
| FR-10 | The router answers client commands on its control socket: the channel list, waiting for a channel to register, a channel's status, and a notification with its outcome pushed when it settles. Each connection carries one request, the bodies are the HTTP API's objects, and the router stops working on a request when its client leaves. A notification can be sent only if it is the channel's first (`ifFirst`), decided atomically ([control-api.md](control-api.md#control-socket)). |
| FR-11 | Client commands. `notify <channel-id> <content>` sends one notification through the control socket and waits for the outcome the router pushes: it prints the `Notification` and exits 0 when it is `written`, or 1 when it is `failed`, the channel isn't connected, the router isn't reachable, or the outcome wasn't observed (`not confirmed; not resent`). It never resends, and the content never reaches a log or the command's own messages. Before a channel's first notification it sends a tools hint of its own and sends the content only once the hint is `written` ([Results (M8)](#results-m8)). `session start` launches a visible session with a channel once the router is reachable and the channel ID is free, waits for the channel to register, and prints its status. `session resume <session-id>` does the same with `claude --resume`, after refusing while that conversation is open anywhere or the lookup fails, and exits 0 only when the channel's session reports that session ID ([P-3a](feature_design/p-3a-session-lifecycle.md)). |

### Non-functional

| ID | Requirement |
|---|---|
| NFR-1 Security | The HTTP API binds a loopback address only. It checks the `Host` header against DNS rebinding and requires `Content-Type: application/json` on POST; together these stop web pages from injecting prompts. The link socket and the control socket are mode 0600 inside a 0700 directory. Notification content is never logged. This assumes a single-user machine (D-2). |
| NFR-2 Robustness | The request body, and the content of a control socket request, is at most 64 KiB, and a link or control socket frame at most 1 MiB. At most 1000 notification records are kept. At most one `claude agents --json` call runs at a time, at most one starts per second, and each is limited to 5 s plus 1 s to close its output (P-2). Shutdown on SIGINT and SIGTERM is graceful. |
| NFR-3 Compatibility | Targets Claude Code 2.1.287; M0 ran on 2.1.289, the M5 smoke test on 2.1.318, and the M8 acceptance on 2.1.346. The shim must never negotiate MCP protocol revision `2026-07-28`; the SDK's `SupportedProtocolVersions` option enforces this (D-4, channel-shim.md). |
| NFR-4 Observability | Structured logs carrying `channel_id` and `notification_id`. Every request is logged, with status 0 when it ended without a response. Every API error has a stable machine-readable code. |
| NFR-5 Quality | The gates in [quality.md](quality.md) pass. |

## Decisions

| ID | Decision | Rationale |
|---|---|---|
| D-1 | One binary with the subcommands `serve`, `channel`, and `version`. | One artifact; the shim and router always match. |
| D-2 | HTTP/JSON on loopback TCP (default `127.0.0.1:8790`) with no auth token. A `Host` check and requiring JSON on POST block browser-based attacks. | On a single-user machine, a token adds little: any process of that user can already change Claude Code's configuration. The realistic remote threat is a web page, and the two checks stop it. A token is a later candidate. |
| D-3 | The link is a Unix socket carrying newline-delimited JSON with five frame types. It has no version field. | Easy to debug. Both ends are the same binary (D-1). |
| D-4 | MCP uses the official Go SDK (`github.com/modelcontextprotocol/go-sdk`) **v1.8.0**, with `ServerOptions.SupportedProtocolVersions` restricted to `2025-11-25`, `2025-06-18`, `2025-03-26`, and `2024-11-05`. The channel capability is set through `ServerOptions.Capabilities.Experimental`. `notifications/claude/channel` is sent by a transport wrapper that writes a JSON-RPC notification on the SDK connection; `Connection.Write` is documented as safe for concurrent calls. | The SDK handles the MCP lifecycle and version negotiation. v1.8.0 supports `2026-07-28`, which Claude Code won't register as a channel, but it can be told to exclude that version, so NFR-3 becomes a setting rather than luck. v1.6.0 can't be restricted, and its newest version is a draft (`2026-06-30`). Decided 2026-10-04. Fallback: a minimal JSON-RPC stdio layer. |
| D-5 | All state is in memory. | A restart loses only in-flight work; shims follow D-7. |
| D-6 | Asynchronous notify without queues. The handler writes the frame to the link inline and returns 202. The shim's `ack` moves the notification to `written`; a link loss or an ack timeout (5 s) moves it to `failed`. No retries, no idempotency. Notifications are forwarded at once even while the session is busy; Claude Code then delivers them on its next turn. | Natural in Go, and the order of sequential calls is kept without a queue. The router never holds notifications back; timing is the caller's choice. |
| D-7 | The shim retries once: when the router can't be reached or the link drops, it waits 5 s and tries again, and exits if that fails. Each incident gets one retry. | Simplest behaviour that fails visibly: Claude Code shows the server as failed in `/mcp`. Exponential backoff is a later candidate. |
| D-8 | Duplicate channel IDs: the connected shim keeps the ID. The newcomer gets `error{channel_id_in_use}` and the connection is closed; it then follows D-7. A shim reconnecting after its own link closed isn't a duplicate: the router frees the ID as soon as that connection closes (FR-8), well before the 5 s retry (architecture.md, Disconnect). | It costs one map lookup and never disturbs a working channel. |
| D-9 | Libraries: standard `flag` with subcommands, `log/slog`, and testify for tests. `go.uber.org/goleak` is allowed in tests but not required. | Few dependencies. |
| D-10 | Module path `github.com/yasdef/yasdef_channel_router`, the yasdef GitHub organization (like `yasdef-cli`). | Confirmed by the user on 2026-10-04. The repository is https://github.com/yasdef/yasdef_channel_router, under the MIT license. |
| D-11 | Go 1.26 with toolchain go1.26.12. golangci-lint v2.11.4 and govulncheck v1.8.0 are pinned and built with that toolchain. | Go 1.25 is out of support since Go 1.27. golangci-lint must be built with a Go version at least as new as the module's. go1.26.12 is the first patch release with the net/http fixes govulncheck requires: [GO-2026-7049](https://pkg.go.dev/vuln/GO-2026-7049), [GO-2026-7051](https://pkg.go.dev/vuln/GO-2026-7051), [GO-2026-7052](https://pkg.go.dev/vuln/GO-2026-7052). |
| D-12 | The coordinator PoC uses client subcommands of the existing binary (P-3, since split into P-3a and P-3b). For each participant the coordinator can resume a completed session by ID or start a new session with its own model. Reading and executing scenario files is a separate proposal (P-5). | A finished implementer can continue with its earlier context alongside a fresh reviewer. The caller can compose the commands directly. |
| D-13 | The PoC includes all three router lifecycle commands from P-4. `serve --detach` confirms startup, `status` reports the running instance, and `stop` waits for graceful shutdown. File logging is opt-in via `--log-file <path>`. | An operator can close the launching terminal and manage that router from another terminal. An ordinary run leaves no log file to maintain. |
| D-14 | A channel's Claude session is matched by the shim's parent PID only: the shim reports it as `ppid`, and it is compared with `pid` in `claude agents --json`. There is no fallback to session ID or name. | Claude Code starts the shim directly, and the parent PID stays right through `/clear`, `/rename` and `/resume`. The session ID goes stale on `/clear` and `/resume`, and a name can change or belong to another session ([P-2 design](feature_design/p-2-session-state.md)). Decided 2026-11-22. |
| D-15 | Session lifecycle commands (P-3a). The client commands `session start`, `session resume` and `notify` build the launch themselves and open a visible Terminal window; the router daemon sees only a shim register. They reach the daemon through `control.sock`, with the link codec's frames, one request per connection; the HTTP API stays for other callers. `start` and `resume` take no prompt: the first prompt goes through `notify`, which takes the content as an argument. An unknown resume ID is reported by the registration timeout, after an immediate UUID check. One `--socket` flag, the router's link socket, picks the router: client commands use `control.sock` next to it, and a launched shim gets it as `YASDEF_ROUTER_SOCKET`. Background launches and `session stop` belong to P-3b ([P-3a design](feature_design/p-3a-session-lifecycle.md)). | The daemon stays infrastructure and owns no processes or launch policy. A socket reachable only by the operator's user reuses the fuzzed codec and `router.Listen`, lets the router push a notification's outcome, and sees a client leave when its connection closes. One delivery path keeps prompt text out of the Terminal command line. |

## Open questions to verify

Settle these in the first implementation spike and the manual smoke test (quality.md). They are mirrored in the E1b preparation notes in `review42_experiments/TODO.md`.

| ID | Question | Affects |
|---|---|---|
| Q-1 | Does `--dangerously-load-development-channels server:yasdef_channel` resolve a server defined by `--mcp-config`, and does that show a consent dialog? | Launch recipe (channel-shim.md) |
| Q-2 | Does Claude Code tell the server when it accepts it as a channel? Without that, `written` can't tell a registered channel apart from a plain MCP server whose events Claude Code drops. | Meaning of `written`; troubleshooting |
| Q-3 | What is the largest `content` Claude Code accepts for one channel event? | The 64 KiB request limit |

### Results (M0)

Spike run on 2026-10-05 against **Claude Code 2.1.289** (the spec targets 2.1.287), with the shim on go-sdk v1.8.0. Launch as in channel-shim.md §1.1, with a per-session `--mcp-config` file.

- **Q-1, answered: yes, and no consent dialog.** `--dangerously-load-development-channels server:yasdef_channel` resolves a server defined by `--mcp-config`. The only dialog is the full-screen development-channels warning, which lists `Channels: server:yasdef_channel`; there is no separate MCP consent dialog. The prompt after `--` is submitted. `/mcp` lists the server as `✔ yasdef_channel`. The fallback with a project `.mcp.json` isn't needed. The startup notice is often collapsed behind "1 more notice hidden". When it was visible (E-4b), it showed `Channels (experimental) messages from server:yasdef_channel inject directly in this session` followed by a second line, `server:yasdef_channel · no MCP server configured with that name`, although the name was right and the server had loaded. E-4b is the run with the D-4 restriction lifted, where delivery was broken; in the other runs the notice stayed collapsed. So the line has been seen once, in a broken run, and what it means isn't known. The M5 smoke test checks for it in a normal run: it appears there too (Results (M5)).
- **E-2 (D-4), confirmed twice.** An idle session shows `← yasdef_channel: <content>` and starts a turn by itself.
- **Q-2, answered: no.** Without the development-channels flag (E-3), the MCP traffic is byte-for-byte the same as in E-1, our notification included; Claude Code drops the event silently, shows no notice, and `/mcp` still shows the server as connected. The server can't tell whether it was accepted as a channel, so `written` means only "written to Claude Code's stdin pipe". The startup notice is the only check, and it's the operator's (operations.md).
- **E-4, protocol versions.** Claude Code 2.1.289 first sends a `server/discover` probe proposing `2026-07-28`. The shim answers `-32022 unsupported protocol version` with its four allowed versions, and Claude Code falls back to `initialize` proposing `2025-11-25`. **Negotiated: `2025-11-25`.**
- **E-4b, D-4 confirmed with evidence.** With the restriction lifted, the discover probe negotiates `2026-07-28`, no `initialize` follows, and Claude Code shows `Channel messages from "yasdef_channel" are unavailable: this connection's protocol version has no channel delivery path`. `/mcp` still shows the server as connected, and the shim still writes the event to stdout. The restriction in D-4 is what keeps `written` from describing an event that is always dropped.
- **Q-3, partly answered.** 60,158 bytes of content (1200 numbered lines and an end marker) arrived intact (E-5). The upper limit wasn't probed. The 64 KiB request body allows content up to about 65,500 bytes of plain ASCII, so the last ~5 KB the router accepts are untested; the 64 KiB limit stays as is.
- **E-6, event during a busy turn: held, then delivered as its own turn.** The event was written 20 s after the handshake, about 45 s before a 67 s turn (a long essay, no tools) ended. Claude Code didn't interrupt or interleave the turn: `← yasdef_channel: …` appeared after it finished, and a new turn started by itself and answered. This matches D-6: the router forwards at once, and Claude Code delivers on the next turn.
- **E-7, headless `-p` mode: the event is dropped.** Two runs, both with the development flag. In E-7a, `-p` was launched from a terminal with a long first prompt. In E-7b, `-p --input-format stream-json` ran with stdin held open by a pipe and no terminal. In both, no development-channels warning appeared, the init message listed `yasdef_channel` as `connected`, and the channel's `instructions` reached Claude. The event was written in both (E-7a during the turn, E-7b while idle), but Claude Code never queued it and started no turn for it; E-7a exited after its single turn (`num_turns: 1`). Interactive sessions queue an event the moment it arrives, even mid-turn (E-6), so this isn't timing: in `-p` mode, a server loaded with `--dangerously-load-development-channels` isn't registered as a channel. Whether an allowlisted `--channels` plugin works in `-p`, as the Channels docs suggest, wasn't tested, because our server isn't on the allowlist. **A session the router serves must be interactive.** For a `-p` session, the router would report `written` for an event that was dropped.
- **A diagnostic found along the way.** Claude Code's session transcript (`~/.claude/projects/<cwd>/<session-id>.jsonl`) records an accepted channel event as a `queue-operation` entry with `"operation":"enqueue"` and content `<channel source="yasdef_channel">…`. In M0 that entry was present in all four sessions that delivered and absent in all four that dropped the event (E-3, E-4b, E-7a, E-7b). It's an internal, undocumented format, so it's only a troubleshooting aid: the router doesn't read it, and `written` keeps its meaning.

### Results (M5)

Manual smoke test (quality.md) run on 2026-11-05 against **Claude Code 2.1.318**, with the router and shim built from `e16a75d` (go1.26.10). The router ran with its defaults (`127.0.0.1:8790`, `~/.yasdef/channel_router/router.sock`). The session was launched as in channel-shim.md §1.1, with `--name smoke_<uuid>`, a per-session `--mcp-config`, and "Say hi" after `--`.

- **Passed end to end.** The status check returned 200 with the shim's PID. The POST returned 202 and the notification was `written` within the same millisecond. The idle session showed `← yasdef_channel: …` and answered "pong" by itself. The transcript has the `enqueue` entry 1 ms after `writtenAt`. The router log has IDs and byte counts only, no content.
- **Q-1 holds on 2.1.318.** The only dialog was the development-channels warning. The prompt after `--` was submitted. `/mcp` lists `✔ yasdef_channel`, grouped under "Built-in MCPs (always available)".
- **Startup notice, both lines visible and not collapsed:** `Channels (experimental) messages from server:yasdef_channel inject directly in this session · restart without --dangerously-load-development-channels to stop`, then `server:yasdef_channel · no MCP server configured with that name`. **The second line appears in a working run**, so it doesn't indicate a fault (operations.md, preflight step 5).
- **Disconnect.** Quitting the first session logged `channel removed` on the router. A second session with the same channel ID registered without problems.

### Results (M8)

- **Channel prompts carry no tool or skill lists until the session's first tool call** (Claude Code 2.1.346, experiment E6a in `review42_experiments`). Claude Code adds its startup attachments (`deferred_tools_delta`, the tools ToolSearch can load with SendMessage among them, `skill_listing`, `environment`, `model`) to a typed prompt, but not to a prompt that arrives through the channel. They arrive in the request after the session's first tool call. In a probe session started with `session start --model haiku`, questions sent with `notify` got no attachments, and the same questions typed in the window got `deferred_tools_delta` and `skill_listing`. In E6a run 1, an implementer started with `session start` and `notify` answered that it had no send tool, and the scenario stalled. In run 4, its first prompt opened with a request to call ToolSearch: the lists arrived in the next request, and it replied with SendMessage throughout (9/9 checks). So `notify` sends a tools hint before a channel's first notification ([operations.md](operations.md#notify-a-client-command)). With the hint as a separate notification (router `e73dbea`, E6a runs 5 and 6), a Haiku implementer with no hint in its own prompt called ToolSearch, got the lists in its next request, and replied with SendMessage throughout.
- **P-3a's acceptance passed** on 2026-12-14 with Claude Code 2.1.346 (E6a runs 2, 3, 5 and 6; [design results](feature_design/p-3a-session-lifecycle.md#unverified-with-a-manual-check)). AC-25: `session resume` exited 0 with the original session ID, the resumed implementer recalled the numbers it had picked before, and each session ran on the model given with `--model`. AC-26: `resume` refused within 0.1 s while the conversation was open, with a channel and without, and an unknown session ID ended at the timeout. C-4: the window shows `No conversation found with session ID: <id>`.

## Changes from v0.1

v0.1 is in commit `117b0a0`. v0.2 removes:
- the bearer token, the peer-UID check, and the permission checks;
- heartbeats;
- the registered/ready/disconnected channel states and their retention;
- session status from `claude agents --json`;
- idempotency keys, pending queues, and per-request waiting;
- caller `meta`;
- `router.json`, most limits and flags, and the latency targets.

Notifications remain asynchronous with a simple in-memory lifecycle. The shim's reconnect policy became one retry. The v0.1 answer to Q-5 is now decision D-6: don't hold notifications until the session is idle.
