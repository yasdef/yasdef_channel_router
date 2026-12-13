# Channel shim: the MCP contract with Claude Code and the link protocol

`yasdef-channel-router channel` is the MCP channel server that Claude Code spawns, one per session. It is our code: the same binary as the router, run in another mode. Claude Code only launches it and speaks MCP with it. Everything else (what it declares, when it connects to the router, how it relays, what it does on failure) is defined here.

## 1. Contract with Claude Code

### 1.1 Registering the shim with a session

Use a per-session MCP config file, not a project `.mcp.json`. A project file would give every session in that folder the same `YASDEF_CHANNEL_ID`, and only the first one could register (D-8).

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

`--mcp-config` also takes the same JSON inline, which needs no file; `session start` launches this way (C-1 in the [P-3a design](feature_design/p-3a-session-lifecycle.md), Claude Code 2.1.333):

```sh
claude --mcp-config '{"mcpServers":{"yasdef_channel":{"command":"/abs/path/to/yasdef-channel-router","args":["channel"],"env":{"YASDEF_CHANNEL_ID":"implementer_<uuid>"}}}}' \
  --dangerously-load-development-channels server:yasdef_channel
```

- **Server name.** `yasdef_channel` is the MCP server key. Claude Code uses it in `server:<name>` and as `source` in the `<channel>` tag. It's fixed; the channel ID differs per session.
- **Channel ID.** Must match `^[A-Za-z0-9_-]{1,128}$`. Recommended: the same value as `--name`.
- **Interactive sessions only.** In headless `-p` mode, with or without `--input-format stream-json`, Claude Code doesn't register a server loaded with `--dangerously-load-development-channels` as a channel and drops its events silently (M0, E-7).
- **Flags that take several values.** `--mcp-config` and `--dangerously-load-development-channels` both accept several values, so the prompt goes after `--`.
- **Manual confirmation.** Every launch shows a full-screen warning; choose **I am using this for local development**. Claude Code then shows: `Channels (experimental) messages from server:yasdef_channel inject directly in this session`.
- **Q-1, answered in M0 (Claude Code 2.1.289):** `server:` finds a server from `--mcp-config`, and no MCP consent dialog appears beyond the development-channels warning. The startup notice is often collapsed behind "1 more notice hidden". See "Results (M0)" in README.md.

### 1.2 MCP server identity and capabilities

| Item | Value |
|---|---|
| Transport | stdio. **stdout carries only MCP JSON-RPC**, written by the SDK. All logs go to stderr, which Claude Code keeps in its debug log. |
| `serverInfo` | `{"name": "yasdef_channel", "version": "<build version>"}` |
| Capabilities | `{"experimental": {"claude/channel": {}}}` only: no tools, resources, prompts, or permission relay. Permission prompts stay in the terminal. |
| Protocol version | Negotiated by the official Go SDK v1.8.0, with `ServerOptions.SupportedProtocolVersions` set to `2025-11-25`, `2025-06-18`, `2025-03-26`, and `2024-11-05` (D-4). It must **never** negotiate `2026-07-28`: Claude Code doesn't register a channel server on that revision, and the SDK supports it unless excluded. A client asking for an excluded version gets the newest allowed one, or an `unsupported protocol version` error. A unit test pins this. Observed in M0 (Claude Code 2.1.289): Claude Code first sends a `server/discover` probe for `2026-07-28`, gets `-32022 unsupported protocol version`, then falls back to `initialize` with `2025-11-25`, which is negotiated. With `2026-07-28` allowed, Claude Code reports "no channel delivery path" and drops every event, while `/mcp` still shows the server as connected. |
| `instructions` | Built-in text; see 1.3 |

### 1.3 `instructions`

Claude Code gives this text to Claude when the server connects:

> Events from this channel arrive as `<channel source="yasdef_channel">…</channel>`. Each one is a prompt from the operator who started this session and drives it through yasdef_channel_router. Carry it out as if the operator had typed it. This channel is one-way: there is no reply tool, so report results in the session as usual.

This text makes Claude treat channel content as operator prompts. That is acceptable only because the router accepts notifications from loopback callers alone, with guards against web pages (D-2).

### 1.4 The channel notification

For each `notify` frame, the shim writes exactly one JSON-RPC notification, with no `id`:

```json
{"jsonrpc":"2.0","method":"notifications/claude/channel","params":{"content":"<content>"}}
```

Implementation (D-4): wrap the SDK's `StdioTransport` to keep its `mcp.Connection`, and send a `jsonrpc.Request` without an ID through `Connection.Write`. The SDK serializes writes, and its interface documents `Write` as safe for concurrent calls.

### 1.5 Lifecycle

1. **Start.** Read the channel ID. If it's missing or invalid, log it and exit 2; Claude Code then shows the server as failed in `/mcp`.
2. **Serve MCP on stdio.** Once Claude Code sends `notifications/initialized`, connect to the router (section 2).
3. **Relay** `notify` frames until stdin closes or a signal arrives (SIGTERM or SIGINT). Then close the link and exit 0.

   **Broken stdout.** If Claude Code has already closed the read end of the shim's stdout, the shim's next write there ends the process with SIGPIPE, and so does a log write once stderr is closed too. That's Go's default for stdout and stderr, and the shim keeps it: a closed stdout means Claude Code has stopped reading from the server, so there's nothing left to deliver to. The shim sends no `ack` and logs nothing; a shell reports exit status 141. The router sees the link close, and the notification becomes `failed: channel_lost` (architecture.md, Disconnect). `ack` with an `error` covers every other failed write.
4. **Connection rule (D-7):** if the router can't be reached, sends an `error`, or the link drops, wait 5 s and try once more. If that attempt fails too, log it and exit 1; Claude Code shows the server as failed in `/mcp`. A successful retry resets the rule for the next incident. The retry reuses the same channel ID, which is free again by then: the router releases an ID as soon as its connection closes (architecture.md, Disconnect).

   Exponential backoff is a later candidate.

## 2. Link protocol (shim ↔ router)

- **Transport:** a Unix socket, by default `~/.yasdef/channel_router/router.sock`, mode 0600, in a directory with mode 0700.
- **Framing:** UTF-8 JSON objects, one per line, each at most 1 MiB.
- **Errors:** invalid JSON, an oversized frame, or an unknown `type` is a protocol error, and the receiver closes the connection.
- **No version field:** both ends are the same binary (D-1).
- **Order:** the router's first frame on a connection is always `ok` or `error`; `notify` frames come only after `ok` (architecture.md, Registration). A shim that receives anything else first treats it as a protocol error: it closes the connection and applies D-7. Likewise the router accepts only `hello` as the shim's first frame and only `ack` after it; anything else closes the connection.

| Direction | Frame | When |
|---|---|---|
| shim → router | `{"type":"hello","channelId":"implementer_…","pid":51234,"ppid":51200}` | First frame, after the MCP handshake |
| router → shim | `{"type":"ok"}` | Registered |
| router → shim | `{"type":"error","code":"channel_id_in_use"\|"invalid_channel_id","message":"…"}` | Refused; the router closes the connection |
| router → shim | `{"type":"notify","id":"5f3a…","content":"…"}` | For each notification |
| shim → router | `{"type":"ack","id":"5f3a…"}` | The MCP notification was written |
| shim → router | `{"type":"ack","id":"5f3a…","error":"…"}` | Writing it failed. A broken stdout ends the shim instead (§1.5) |

`ppid` is the shim's parent, the Claude Code process (D-14). The shim reads it once at startup and sends the same value on a retry.

## 3. Testing the contract

Integration tests drive the shim binary with a **fake MCP client**: raw JSON-RPC over the shim's stdin and stdout. It sends `initialize` and `notifications/initialized`, then reads every stdout line as JSON-RPC. Using raw messages rather than an SDK client means the test sees exactly the bytes Claude Code would see, and any stray output on stdout fails the test. See quality.md.
