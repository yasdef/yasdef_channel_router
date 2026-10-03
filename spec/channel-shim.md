# Channel shim: the MCP contract with Claude Code and the link protocol

`yasdef-channel-router channel` runs as a stdio MCP server that Claude Code spawns, one per session. It relays router frames to Claude Code as channel notifications.

## 1. Contract with Claude Code

### 1.1 Registering the shim with a session

Use a per-session MCP config file, not a project `.mcp.json`. A project file would give every session in that folder the same `YASDEF_CHANNEL_ID`, and only the first one could register.

```json
{
  "mcpServers": {
    "yasdef_channel": {
      "command": "/abs/path/to/yasdef-channel-router",
      "args": ["channel"],
      "env": { "YASDEF_CHANNEL_ID": "implementer_<uuid>" }
    }
  }
}
```

Launch the interactive session:

```sh
claude --model Sonnet --name implementer_<uuid> \
  --mcp-config /path/to/session_mcp_config.json \
  --dangerously-load-development-channels server:yasdef_channel \
  -- "<first prompt>"
```

- **Server name.** `yasdef_channel` is the MCP server key. Claude Code uses it in `server:<name>` and as `source` in the `<channel>` tag. It's fixed so the launch recipe never changes. The channel ID differs per session.
- **Channel ID.** Recommended: the same value as `--name`, so that `requestStatusByChannelId` can fall back to matching by name (resolution `name`).
- **Flags that take several values.** `--mcp-config` and `--dangerously-load-development-channels` both accept several values, so the prompt goes after `--`.
- **Manual confirmation.** Every launch shows a full-screen warning; choose **I am using this for local development**. Claude Code then shows: `Channels (experimental) messages from server:yasdef_channel inject directly in this session`.
- **Open points:** whether `server:` finds a server from `--mcp-config`, and whether a consent dialog appears, are open (Q-2). The fallback is a temporary project `.mcp.json` that is deleted once the session has started.

### 1.2 MCP server identity and capabilities

| Item | Value |
|---|---|
| Transport | stdio. **stdout carries only MCP JSON-RPC.** All logs go to stderr, which Claude Code keeps in its debug log. |
| `serverInfo` | `{"name": "yasdef_channel", "version": "<build version>"}` |
| Capabilities | `{"experimental": {"claude/channel": {}}}` only: no `tools`, `resources`, or `prompts`, and no `claude/channel/permission` (permission prompts stay in the terminal) |
| Protocol version | Negotiated by the official Go SDK (v1.6.0 supports up to `2026-06-30`). It must **never** negotiate `2026-07-28`: Claude Code doesn't register a channel server on that revision. A unit test pins the SDK's supported set. |
| Requests the shim must handle | `initialize`, `ping`. Any other request gets JSON-RPC error -32601. |
| Notifications from Claude Code | `notifications/initialized` (which moves the channel to `ready`). Others are ignored. |

### 1.3 `instructions`

Claude Code gives this text to Claude when the server connects. Default text, which `--instructions-file` can override:

> Events from this channel arrive as `<channel source="yasdef_channel" channel_id="…" notification_id="…">`. Each one is a prompt from the operator who started this session and drives it through yasdef_channel_router. Carry it out as if the operator had typed it. This channel is one-way: there is no reply tool, so report results in the session as usual.

Security note: this text makes Claude treat channel content as operator prompts. That is safe only because the router accepts notifications solely from callers that hold the token, on loopback (see operations.md).

### 1.4 The channel notification

When a `notify` frame arrives, the shim writes exactly one JSON-RPC notification, with no `id`:

```json
{"jsonrpc":"2.0","method":"notifications/claude/channel",
 "params":{"content":"<content>","meta":{"channel_id":"implementer_…","notification_id":"0199a7c2-…","kind":"prompt"}}}
```

- The shim writes it only after `notifications/initialized` has been received. A frame that arrives earlier gets `ack{result:"error", error:"mcp_not_initialized"}`. The router prevents this case through `channel_not_ready`, so it should never happen.
- Implementation (D-4): wrap the SDK's `StdioTransport` to keep its `mcp.Connection`, and send a `jsonrpc.Request` without an ID through `Connection.Write`. The SDK serializes writes behind a mutex, and its interface documents `Write` as safe for concurrent calls.
- `meta` keys follow `^[A-Za-z0-9_]+$`. The router has already validated them.
- Once the write returns, the shim sends `ack{result:"written"}`. If the write fails, it sends `ack{result:"error", error:"<reason>"}`.

### 1.5 Lifecycle

- **Start.** Serve MCP on stdio at once (FR-7). Connect to the router in the background.
- **stdin EOF.** Claude Code has ended the session or turned the server off. Close the link cleanly and exit 0.
- **Signals.** SIGTERM or SIGINT: the same as EOF.
- **The shim never exits because of router problems.** An unreachable or restarting router, a rejection, or protocol errors are logged to stderr and retried. Exiting would make Claude Code mark the MCP server as failed for the rest of the session.

## 2. Link protocol v1 (shim ↔ router)

- **Transport:** a Unix domain socket at `<state-dir>/router.sock`, mode 0600, in a directory with mode 0700. The router checks the peer's UID: `LOCAL_PEERCRED` / `getpeereid` on macOS, `SO_PEERCRED` on Linux. Connections from another UID are closed without a reply.
- **Framing:** UTF-8 JSON objects, one per line, each at most 1 MiB. A larger frame or invalid JSON is a protocol error: the receiver closes the connection, and the shim reconnects.
- **Versioning:** `hello` and `welcome` carry `"v": 1`. A higher version gets `reject{code:"unsupported_version"}`. Unknown fields are ignored; unknown frame types are logged and ignored, for compatibility with later minor versions.
- **Heartbeats:** both sides send `ping` every `heartbeatMs` (from `welcome`, default 5000) and answer each `ping` with a `pong` carrying the same `ts`. After 3 missed intervals the peer is treated as lost.

### Frames

| Direction | Frame |
|---|---|
| shim → router | `{"type":"hello","v":1,"channelId":"implementer_…","shim":{"pid":51234,"ppid":51200,"version":"v0.1.0"},"mcp":{"initialized":false}}` |
| router → shim | `{"type":"welcome","v":1,"heartbeatMs":5000}` |
| router → shim | `{"type":"reject","code":"channel_id_in_use"\|"invalid_channel_id"\|"unsupported_version"\|"too_many_channels","message":"…"}`, then the router closes the connection |
| shim → router | `{"type":"mcp_state","initialized":true,"client":{"name":"claude-code","version":"2.1.287"},"protocolVersion":"2025-11-25"}`, sent when the handshake completes, or right after `welcome` if it already has |
| router → shim | `{"type":"notify","notificationId":"0199a7c2-…","content":"…","meta":{"channel_id":"…","notification_id":"…"}}` |
| shim → router | `{"type":"ack","notificationId":"0199a7c2-…","result":"written"}` or `{"type":"ack","notificationId":"…","result":"error","error":"mcp_not_initialized"\|"write_failed: <detail>"}` |
| both | `{"type":"ping","ts":1790990000123}` and `{"type":"pong","ts":1790990000123}` |
| router → shim | `{"type":"shutdown","reason":"router_shutdown"}`, then the router closes the connection; the shim reconnects with backoff |

### Shim reconnect policy

| Situation | Behaviour |
|---|---|
| Socket missing or connection refused | Exponential backoff: 100 ms doubling up to 5 s, ±20 % jitter, retried indefinitely |
| `reject: channel_id_in_use` | Retry every 5 s. The old holder may be a dead connection still waiting for its heartbeat timeout. |
| `reject: invalid_channel_id` / `unsupported_version` | Log at error level, then retry every 60 s. The configuration or version must be fixed; the shim stays alive. |
| Link lost after `welcome` | Reconnect at once, then back off. Send `hello` and then `mcp_state`, because MCP state survives a reconnect. |

## 3. Testing the contract

Integration tests drive the shim binary with a **fake MCP client**: raw JSON-RPC over the shim's stdin and stdout. It sends `initialize` and `notifications/initialized`, then reads the stream. Using raw messages rather than an SDK client means unknown notification methods can't be swallowed, and the test sees exactly the bytes Claude Code would see. See quality.md.
