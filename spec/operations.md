# Operations

## Build and run

```sh
make build                                  # → bin/yasdef-channel-router
bin/yasdef-channel-router serve             # foreground; logs as JSON to stderr
bin/yasdef-channel-router serve --log-format text --log-level debug
bin/yasdef-channel-router version           # prints version, commit, Go version
```

The router runs in the foreground. Keep it in its own terminal for the length of an experiment. Running it as a launchd or systemd service is out of scope for the MVP.

## Configuration

Precedence: flag, then environment variable, then default. Invalid values exit with code 2 and a message naming the flag.

### `serve`

| Flag | Environment variable | Default | Notes |
|---|---|---|---|
| `--listen` | `YASDEF_ROUTER_LISTEN` | `127.0.0.1:8790` | Must be a loopback IP (`127.0.0.0/8` or `::1`). Port `0` lets the OS pick; the actual address goes into `router.json`. |
| `--state-dir` | `YASDEF_ROUTER_STATE_DIR` | `~/.yasdef/channel_router` | Created with mode 0700. The router refuses to start if the directory is owned by another user or is group- or world-accessible. |
| `--socket` | `YASDEF_ROUTER_SOCKET` | `<state-dir>/router.sock` | Unix-socket paths are limited to about 104 bytes on macOS; the router checks the length. |
| `--token-file` | `YASDEF_ROUTER_TOKEN_FILE` | `<state-dir>/token` | Created if missing: 32 random bytes as 64 hex characters, mode 0600. |
| `--claude-bin` | `YASDEF_ROUTER_CLAUDE_BIN` | `claude` (from `PATH`) | Used only by the session resolver. |
| `--session-status` | `YASDEF_ROUTER_SESSION_STATUS` | `true` | `false` turns the resolver off (resolution error `disabled`). |
| `--session-cache` | `YASDEF_ROUTER_SESSION_CACHE` | `1s` | How long a `claude agents --json` result is reused. |
| `--channel-retention` | `YASDEF_ROUTER_CHANNEL_RETENTION` | `15m` | How long a disconnected channel stays visible. |
| `--notification-retention` | `YASDEF_ROUTER_NOTIFICATION_RETENTION` | `1h` | Also the lifetime of idempotency keys. |
| `--max-notifications` | `YASDEF_ROUTER_MAX_NOTIFICATIONS` | `10000` | Records kept across all channels; the oldest go first. |
| `--max-content-bytes` | `YASDEF_ROUTER_MAX_CONTENT_BYTES` | `65536` | |
| `--max-pending-per-channel` | `YASDEF_ROUTER_MAX_PENDING` | `32` | |
| `--max-channels` | `YASDEF_ROUTER_MAX_CHANNELS` | `256` | |
| `--heartbeat` | `YASDEF_ROUTER_HEARTBEAT` | `5s` | Sent to shims in `welcome`. |
| `--shutdown-timeout` | `YASDEF_ROUTER_SHUTDOWN_TIMEOUT` | `10s` | |
| `--log-level` | `YASDEF_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, or `error` |
| `--log-format` | `YASDEF_LOG_FORMAT` | `json` | `json` or `text` |

### `channel` (the shim)

| Flag | Environment variable | Default | Notes |
|---|---|---|---|
| `--id` | `YASDEF_CHANNEL_ID` | — (required) | `^[A-Za-z0-9_-]{1,128}$`. A missing or invalid ID is logged to stderr and the shim **still serves MCP**, so the session doesn't break; it just never registers. |
| `--socket` | `YASDEF_ROUTER_SOCKET` | `~/.yasdef/channel_router/router.sock` | Must match the router. |
| `--instructions-file` | `YASDEF_CHANNEL_INSTRUCTIONS_FILE` | built-in text | Overrides the MCP `instructions` string. |
| `--log-level` | `YASDEF_LOG_LEVEL` | `info` | Logs always go to stderr in JSON. |

## Files in the state directory

| File | Mode | Written by | Purpose |
|---|---|---|---|
| `token` | 0600 | the router, if missing | Bearer token for the control API. Rotate it by stopping the router, deleting the file, and starting again. |
| `router.sock` | 0600 | the router | Link socket for shims. Removed on clean shutdown; a stale one is replaced at startup. |
| `router.json` | 0600 | the router, atomically | `{"listen","pid","version","startedAt","socket"}`, so coordinators can find the router. Removed on clean shutdown. |

## Security model

- **Trust boundary:** the OS user. Any process of that user that can read `token` can drive every session that has the shim. That is the same power as typing into those terminals, and the reason for the 0600 permissions.
- **Network exposure:** none. HTTP binds a loopback address only, `Host` is checked against loopback names to block DNS rebinding, and no CORS headers are sent.
- **HTTP hardening:** `ReadHeaderTimeout` 5 s, `ReadTimeout` 10 s, `WriteTimeout` 35 s (long enough for `waitFor=written` up to 30 s), `MaxHeaderBytes` 16 KiB, a request-body limit, and recovery from panics that returns a 500 error.
- **Link:** socket permissions plus a peer-UID check. A shim can only receive notifications for its own channel ID; it can't list other channels or send to them.
- **Data handling:** notification `content` is never logged at any level. Logs record `content_bytes` and `content_sha256`. Meta values are logged at debug level only.
- **Session resolver:** it runs `--claude-bin agents --json` with a fixed argument list (no shell), a 5 s timeout, and stdout limited to 4 MiB.

## Logging

- `log/slog`, JSON by default, to stderr in both modes.
- Common keys: `request_id`, `channel_id`, `notification_id`, `state`, `duration_ms`, `error`.
- Lifecycle events logged at `info`: `router started`, `router stopping`, `channel registered`, `channel ready`, `channel disconnected`, `notification written`, `notification failed`. Every API request is logged at `info` with method, path template, status, and duration, but without query values.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Clean shutdown (`serve`), or stdin EOF / signal (`channel`) |
| 1 | Runtime failure: the port or socket is in use, the router is already running, or the state directory is unsafe |
| 2 | Usage or configuration error |

## Preflight checklist before an experiment (for example E1b)

1. **Build:** `cd ~/repo/yasdef_channel_router && make build`, after code exists.
2. **Start the router** in its own terminal: `bin/yasdef-channel-router serve --log-format text`. Leave it running.
3. **Check it's alive:** `curl -s http://127.0.0.1:8790/healthz` should return `{"status":"ok",…}`. The coordinator should do the same check and stop if it fails.
4. **Coordinator inputs:** the base URL from `~/.yasdef/channel_router/router.json`, the token from `~/.yasdef/channel_router/token`, and the absolute path to `bin/yasdef-channel-router` for the per-session MCP config.
5. **After launching the session:** the channel shows up in `getAllChannels` as `registered`, then `ready`. If it stays `registered`, the MCP handshake never finished: check `/mcp` in the session. If it never shows up, the shim can't reach the router: check the socket path and the router log.
6. **Claude Code side:** the startup notice must name `server:yasdef_channel`. "blocked by org policy" means channels are disabled for the account.

## Troubleshooting

| Symptom | Likely cause | Check |
|---|---|---|
| `router already running` | Another `serve` owns the socket | `cat ~/.yasdef/channel_router/router.json`; stop that process |
| Channel stays `registered` | Claude Code never finished the MCP handshake | `/mcp` in the session; `claude --debug …`, then `~/.claude/debug/<session-id>.txt` |
| Channel is `ready` and the notification is `written`, but Claude does nothing | The server isn't registered as a channel: the dev flag is missing, or `server:` named something else | The startup notice in the session window (Q-3) |
| `channel_id_in_use` in the shim log | Two sessions configured with the same `YASDEF_CHANNEL_ID`, or a stale connection still within its heartbeat timeout | `getAllChannels`; the coordinator's config generation |
| `sessionResolution.resolvedBy: none` | `claude` isn't on the router's `PATH`, or the shim's parent PID isn't the Claude process (Q-1) and the name doesn't match | `--claude-bin`; launch with `--name` equal to the channel ID |
