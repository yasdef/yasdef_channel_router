# yasdef_channel_router — specification

- **Status:** draft v0.1, 2026-10-03. Specification only, no code yet.
- **Target:** an MVP of pre-production quality: small scope, but complete error handling, tests, linting, and documented operations.
- **First consumer:** experiment E1b in the `review42_experiments` repository. There, a coordinator pushes a prompt into a running interactive Claude Code session.

## Document map

| Document | Contents |
|---|---|
| [README.md](README.md) | Purpose, scope, glossary, requirements, decisions, open questions (this file) |
| [architecture.md](architecture.md) | Components, processes, flows, state machines, concurrency, package layout |
| [control-api.md](control-api.md) | HTTP control API: operations, semantics, errors, examples |
| [channel-shim.md](channel-shim.md) | The MCP contract with Claude Code, and the shim ↔ router link protocol |
| [operations.md](operations.md) | Configuration, files, security, logging, running, preflight checklist, troubleshooting |
| [quality.md](quality.md) | Test strategy, quality gates, linting, definition of done |

The machine-readable API contract (OpenAPI 3.1) is a project artifact rather than part of the spec. It lives at the repository root: [../openapi.yaml](../openapi.yaml).

## Purpose

yasdef_channel_router lets programs push prompts and events into **already running Claude Code sessions** through [Claude Code Channels](https://code.claude.com/docs/en/channels). Programs address each session by a **channel ID** and can ask for the state of the channel and its session.

A program (a coordinator, script, or CI job) talks to one local router over HTTP. The router forwards each request to the right session through a small per-session process, the channel shim. Claude Code starts the shim as a stdio MCP server.

```
coordinator ──HTTP──▶ router (serve) ──unix socket──▶ shim (channel) ──stdio MCP──▶ Claude Code session
```

### Background: what a Claude Code channel is

- A channel is an MCP server that Claude Code spawns over stdio. It declares the capability `experimental["claude/channel"]`.
- The server pushes `notifications/claude/channel` events with `content` (a string) and optional `meta` (string → string).
- Claude sees each event as `<channel source="<server name>" key="value" …>content</channel>`. An idle session starts a turn by itself. Events that arrive during a busy turn are delivered together on the next turn.
- Claude Code sends **no acknowledgement**. It silently drops events from a server it didn't register as a channel.
- Channels are a research preview. A custom channel isn't on Anthropic's allowlist, so it loads only with `--dangerously-load-development-channels server:<name>`, which asks for confirmation on every launch.

### Why a router instead of one server per session

- **One address.** Coordinators call one well-known endpoint instead of discovering a port per session.
- **Inventory.** The router knows every live channel (`getAllChannels`) and can report its state (`requestStatusByChannelId`).
- **Security in one place.** Token handling and loopback-only exposure live in one process; shims expose no network port at all.
- **Small shims.** The process Claude Code spawns does one thing: relay frames from the router to MCP notifications.

## Scope

**In scope for the MVP:**
- One router per OS user per machine.
- Many concurrent channels, one per Claude Code session.
- One-way delivery: router → session.
- The control API operations `getHealth`, `getAllChannels`, `requestStatusByChannelId`, `notifyChannelByChannelId`, and `getNotificationById`.
- Best-effort Claude session status, read from `claude agents --json`.
- Runs on macOS and Linux.

**Out of scope for now:**
- Two-way channels (a reply tool) and permission relay.
- Keeping state across router restarts.
- Access from other machines, TLS, multiple users.
- A metrics endpoint and an event stream (SSE).
- A `ctl` client subcommand.
- Windows (named pipes).
- Claude Code's allowlisted `--channels` mode, which would need the plugin to be listed on an approved marketplace.

## Glossary

| Term | Meaning |
|---|---|
| Router | `yasdef-channel-router serve`, the long-running local daemon. |
| Shim | `yasdef-channel-router channel`, the per-session stdio MCP server that Claude Code spawns. |
| Channel | A router record for one shim connection, which means one Claude Code session. Identified by its channel ID. |
| Channel ID | A caller-chosen identifier that the session's MCP config passes to the shim. Recommended value: the Claude session name, for example `implementer_<uuid>`. |
| Server name | The MCP server key in Claude Code's config (`yasdef_channel`). Claude Code shows it as `source` in the `<channel>` tag and requires it in `server:<name>`. |
| Link | The Unix-socket connection between a shim and the router. |
| Notification | One delivery request: content plus meta for one channel. |
| Coordinator | Any program that calls the control API. |

## Requirements

### Functional

| ID | Requirement |
|---|---|
| FR-1 | A shim started by Claude Code registers with the router under a channel ID. The router rejects a channel ID already held by a live link. |
| FR-2 | `getAllChannels` lists channels with their state, optionally filtered by state, optionally with session status. |
| FR-3 | `requestStatusByChannelId` returns for one channel: link state, MCP handshake state, shim identity, notification counters, and the best-effort Claude session status (`busy`, `waiting`, `idle`). |
| FR-4 | `notifyChannelByChannelId` delivers `content` and `meta` to the session as one channel event. Delivery is in order per channel and at most once. The operation supports an idempotency key and can optionally wait until the event is written. |
| FR-5 | `getNotificationById` returns the delivery state of an earlier notification. |
| FR-6 | `getHealth` reports liveness without authentication, so a preflight check can confirm the router is running. |
| FR-7 | A shim never delays or breaks Claude Code's startup. It completes the MCP handshake even when the router is down, and connects or reconnects in the background. |
| FR-8 | The router detects a lost session within 15 s: stdin EOF ends the shim, link loss is immediate, and a missed heartbeat takes at most 15 s. |
| FR-9 | The router publishes how to reach it: `router.json` (address, PID, version) and a token file in its state directory. |

### Non-functional

| ID | Requirement |
|---|---|
| NFR-1 Security | The HTTP API listens on a loopback address only, requires a bearer token (compared in constant time), and checks the `Host` header against DNS rebinding. The link socket is mode 0600 inside a 0700 directory, and the router verifies the peer's UID. Notification content is never logged. |
| NFR-2 Robustness | Every queue and table has a size limit. No goroutines leak; tests verify this with goleak. Shutdown on SIGINT and SIGTERM is graceful. Only one router instance runs per state directory. |
| NFR-3 Latency (local, ≤ 32 channels) | From `notify` accepted to `written`: p99 under 50 ms. `requestStatusByChannelId` with a cached session lookup: p99 under 20 ms. |
| NFR-4 Compatibility | Tested against Claude Code 2.1.287. MCP protocol versions are negotiated by the official Go SDK, and the shim must never negotiate `2026-07-28` (see channel-shim.md). |
| NFR-5 Observability | Structured JSON logs carrying `request_id`, `channel_id`, and `notification_id`. Every error the API returns has a stable machine-readable code. |
| NFR-6 Quality | The gates in [quality.md](quality.md) pass: lint, unit tests with race detection, coverage of at least 80 %, integration tests, and govulncheck. |

## Decisions

| ID | Decision | Rationale |
|---|---|---|
| D-1 | One binary with the subcommands `serve`, `channel`, and `version`. | One artifact to build, version, and configure. The shim and router always match. |
| D-2 | The control API is HTTP/JSON on loopback TCP (default `127.0.0.1:8790`) with a bearer token. | Callable from Python's standard library (the E1b coordinator) and from curl. Port 8790 avoids 8787 and 8788, which the Channels docs' examples use. |
| D-3 | The link is a Unix domain socket carrying newline-delimited JSON frames (protocol v1). | Easy to debug and needs no code generation. File permissions and a peer-UID check confine it to the same user. |
| D-4 | MCP uses the official Go SDK (`github.com/modelcontextprotocol/go-sdk`, v1.6.0 as in `yasdef_knowledgebase_mcp`). The channel capability is set through `ServerOptions.Capabilities.Experimental`. `notifications/claude/channel` is sent by a transport wrapper that writes a JSON-RPC notification on the SDK connection; `Connection.Write` is documented as safe for concurrent calls. | The SDK handles the MCP lifecycle, version negotiation, and ping. Fallback: a minimal JSON-RPC stdio layer, if the wrapper turns out to be fragile. |
| D-5 | All state is in memory. After a router restart the shims re-register, and notification history is lost. | Persistence would add complexity the MVP doesn't need. |
| D-6 | Delivery is at most once, with no automatic retry once a notification is forwarded. | A duplicated prompt is worse than a reported failure, and the caller decides whether to retry. |
| D-7 | Libraries: standard `flag` with subcommands, `log/slog`, and `golang.org/x/sys/unix` for peer credentials. Tests use testify (`require`/`assert`) and `go.uber.org/goleak`. IDs are UUIDv7 from `github.com/google/uuid`. | Few dependencies. testify matches the `testifylint` configuration. |
| D-8 | Module path `github.com/yasdef/yasdef_channel_router`, the yasdef GitHub organization (like `yasdef-cli`). | **Needs confirmation.** `yasdef_knowledgebase_mcp` uses `github.com/aleksandrkalinin/…` instead. |
| D-9 | Go 1.26 with toolchain go1.26.8. golangci-lint v2.11.4 and govulncheck v1.8.0 are pinned and built with that toolchain. | Go 1.25 is out of support since Go 1.27 was released. golangci-lint must be built with a Go version at least as new as the module's. |

## Open questions to verify

Settle these in the first implementation spike. They are mirrored in the E1b preparation notes in `review42_experiments/TODO.md`.

| ID | Question | Affects |
|---|---|---|
| Q-1 | Does Claude Code spawn a stdio MCP server as its direct child (shim's parent PID = the Claude process PID)? | Matching sessions by PID (architecture.md, session resolver) |
| Q-2 | Does `--dangerously-load-development-channels server:yasdef_channel` resolve a server defined by `--mcp-config`, and does that show a consent dialog? | Launch recipe (channel-shim.md) |
| Q-3 | Does Claude Code send the server anything when it accepts it as a channel? Today the router can only see that the MCP handshake finished, not that the channel was registered. | Meaning of the `ready` state |
| Q-4 | What is the largest `content` Claude Code accepts for one channel event? | Default `--max-content-bytes` (64 KiB) |
| Q-5 | When the session is busy, should the router hold notifications until it's idle, or forward them right away? Claude Code then delivers them together on the next turn. MVP: forward right away; the caller decides when to send. | `notifyChannelByChannelId` semantics |
