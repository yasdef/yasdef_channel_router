# Operations

## Build and run

```sh
make build                                  # → bin/yasdef-channel-router
bin/yasdef-channel-router serve             # foreground; logs as JSON to stderr
bin/yasdef-channel-router serve --log-format text --log-level debug
bin/yasdef-channel-router version           # prints version, commit, Go version
```

The router runs in the foreground. Keep it in its own terminal for the length of an experiment. While it's stopped, running shims exit after their single retry (D-7), so start the router before the Claude sessions and keep it running.

## Configuration

Invalid values exit with code 2 and a message naming the flag.

### `serve`

| Flag | Default | Notes |
|---|---|---|
| `--listen` | `127.0.0.1:8790` | Must be a loopback address (`127.0.0.0/8` or `::1`). |
| `--socket` | `~/.yasdef/channel_router/router.sock` | Its directory is created with mode 0700 if missing. Socket paths are limited to about 104 bytes on macOS. |
| `--ack-timeout` | `5s` | How long a notification may stay `sent` before it becomes `failed: timeout`. |
| `--log-level` | `info` | `debug`, `info`, `warn`, or `error` |
| `--log-format` | `json` | `json` or `text` |

### `channel` (the shim)

| Flag | Environment variable | Default | Notes |
|---|---|---|---|
| `--id` | `YASDEF_CHANNEL_ID` | — (required) | `^[A-Za-z0-9_-]{1,128}$`. Missing or invalid: exit 2. |
| `--socket` | `YASDEF_ROUTER_SOCKET` | `~/.yasdef/channel_router/router.sock` | Must match the router. |
| `--log-level` | `YASDEF_LOG_LEVEL` | `info` | Logs always go to stderr in JSON. |

A flag takes precedence over its environment variable. The shim reads environment variables because the MCP config's `env` block is the natural place to set them.

## Files

There is only the socket, `~/.yasdef/channel_router/router.sock` (mode 0600). It's created at startup, after any stale file is removed, and deleted on clean shutdown. Nothing else is written.

## Security model

- **Trust boundary:** the machine is assumed to have a single user (D-2), with no token. Any local process of that user can drive every session that has the shim; it could equally change Claude Code's own configuration.
- **Web pages:** the realistic outside threat. It's blocked by the `Host` check (DNS rebinding) and by requiring `application/json` on POST (blind cross-site POSTs). No CORS headers are sent.
- **Network exposure:** HTTP binds a loopback address only.
- **HTTP server:** `ReadHeaderTimeout` 5 s and the 64 KiB body limit. Panics are recovered into 500 `internal`.
- **Link:** socket mode 0600 inside a 0700 directory. A shim can only receive notifications for its own channel.
- **Data handling:** notification content is never logged at any level, debug included; logs record `content_bytes`. This applies to the shim as well: Claude Code stores an MCP server's stderr in its own debug log, so shim logs end up under `~/.claude/debug`. Debug logs may record JSON-RPC method names, the negotiated protocol version, and client info, but never message parameters. The SDK's `LoggingTransport` is therefore not used (it logs whole messages).

## Logging

- `log/slog` to stderr in both modes; JSON by default.
- Common keys: `channel_id`, `notification_id`, `state`, `failure_reason`, `error`.
- Logged at `info`:
  - `router started` and `router stopping`
  - `channel registered`, `channel removed`, and `channel rejected`
  - `notification sent`, `notification written`, and `notification failed`
  - every API request, with method, path, status, and duration

## Exit codes

| Code | `serve` | `channel` |
|---|---|---|
| 0 | Clean shutdown | stdin closed or signal |
| 1 | Port or socket unavailable (for example, another router is running) | Router unreachable after the retry (D-7) |
| 2 | Invalid flags | Missing or invalid channel ID, invalid flags |

## Preflight checklist before an experiment (for example E1b)

1. **Build:** `cd ~/repo/yasdef_channel_router && make build`, after code exists.
2. **Start the router** in its own terminal: `bin/yasdef-channel-router serve --log-format text`. Leave it running.
3. **Check it's alive:** `curl -s http://127.0.0.1:8790/healthz` should return `{"status":"ok",…}`. The coordinator should do the same check and stop if it fails.
4. **After launching the session:** the channel appears in `GET /v1/channels`, and the router logs `channel registered`. If it doesn't appear within a few seconds, check `/mcp` in the session and the router log.
5. **Claude Code side:** the startup notice must name `server:yasdef_channel`. It's often collapsed behind "1 more notice hidden". "blocked by org policy" means channels are disabled for the account. A second line, `server:yasdef_channel · no MCP server configured with that name`, was seen next to a server that had loaded (M0), so it isn't a failure on its own.

## Troubleshooting

| Symptom | Likely cause | Check |
|---|---|---|
| `serve` exits with "address already in use" | Another router is running | `lsof -i :8790` |
| Channel never appears; `/mcp` shows the server as failed | The router wasn't running and the shim gave up after its retry, or the channel ID is invalid or already in use | Router log (`channel rejected`); restart the router, then the session |
| Notification `written`, but Claude does nothing | The server isn't registered as a channel: the development-channels flag is missing, or `server:` names something else. Claude Code drops the event silently, and `/mcp` still shows the server as connected (M0, Q-2) | The startup notice in the session window. The session transcript `~/.claude/projects/<cwd>/<session-id>.jsonl` has no `queue-operation` `enqueue` entry for the event (an internal format; see "Results (M0)" in README.md) |
| Notification `written`, but nothing happens in a `claude -p` session | Headless `-p` mode doesn't register a server loaded with the development flag as a channel, with or without a terminal (M0, E-7) | Run the session interactively; the router serves interactive sessions only |
| The session shows "Channel messages from "yasdef_channel" are unavailable: this connection's protocol version has no channel delivery path" | The shim negotiated MCP `2026-07-28`, which the D-4 restriction should prevent | The shim's `SupportedProtocolVersions` setting and its unit test (D-4); `claude --debug …` |
| Notification `failed: timeout` | The shim is alive but not answering | `claude --debug …`, then `~/.claude/debug/<session-id>.txt` |
