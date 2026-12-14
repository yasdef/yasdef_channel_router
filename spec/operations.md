# Operations

## Build and run

```sh
make build                                  # → bin/yasdef-channel-router
bin/yasdef-channel-router serve             # foreground; logs as JSON to stderr
bin/yasdef-channel-router serve --log-format text --log-level debug
bin/yasdef-channel-router version           # prints version, commit, Go version
bin/yasdef-channel-router notify <channel-id> "<content>"   # one notification, needs a running serve
bin/yasdef-channel-router session start --model opus --channel-id reviewer   # a visible session with a channel, macOS
bin/yasdef-channel-router session resume <session-id> --channel-id implementer   # a finished conversation, continued with a channel, macOS
```

The router runs in the foreground. Keep it in its own terminal for the length of an experiment. While it's stopped, running shims exit after their single retry (D-7), so start the router before the Claude sessions and keep it running.

## Configuration

Invalid values exit with code 2 and a message naming the setting.

### `serve`

| Flag | Default | Notes |
|---|---|---|
| `--listen` | `127.0.0.1:8790` | Must be a loopback IP literal (`127.0.0.0/8` or `::1`) with a port; a host name such as `localhost` is refused, since it could resolve elsewhere. The `Host` guard accepts any loopback IP, so every allowed address is reachable (control-api.md). |
| `--socket` | `~/.yasdef/channel_router/router.sock` | The link socket. Its directory is created with mode 0700 if missing, and the control socket, `control.sock`, goes next to it. Socket paths are limited to about 104 bytes on macOS. |
| `--claude-bin` | `claude` | The Claude Code executable that session lookups run, as `<claude-bin> agents --json`: a path, or a name on the router's `PATH`. Empty exits 2. A missing executable doesn't stop the router from starting, because delivery doesn't need it; lookups fail with `claude_cli_not_found`. |
| `--ack-timeout` | `5s` | How long a notification may stay `sent` before it becomes `failed: timeout`. It also limits each write to a shim's link: a write that takes longer closes the link (502 `channel_lost`). |
| `--log-level` | `info` | `debug`, `info`, `warn`, or `error` |
| `--log-format` | `json` | `json` or `text` |

`claude agents --json` runs with the router's environment, so the router must see the same Claude Code configuration directory (`CLAUDE_CONFIG_DIR`) as the sessions it serves. With another one, the listing doesn't contain them.

### `channel` (the shim)

Set through environment variables, in the `env` block of the session's MCP config (channel-shim.md §1.1).

| Environment variable | Default | Notes |
|---|---|---|
| `YASDEF_CHANNEL_ID` | — (required) | `^[A-Za-z0-9_-]{1,128}$`. Missing or invalid: exit 2. |
| `YASDEF_ROUTER_SOCKET` | `~/.yasdef/channel_router/router.sock` | Must match the router's `--socket`. |
| `YASDEF_LOG_LEVEL` | `info` | Logs always go to stderr in JSON. |

### `notify` (a client command)

```
yasdef-channel-router notify [flags] <channel-id> <content>
```

Sends `<content>` to the channel once, through the router's control socket, and waits for the outcome the router pushes. Flags come before the two arguments; `--` ends the flags. A typical run takes about as long as the shim needs to acknowledge, and at most the router's ack timeout (5 s).

| Flag | Default | Notes |
|---|---|---|
| `--socket` | `~/.yasdef/channel_router/router.sock` | The router's link socket, as `serve --socket`. The command connects to `control.sock` in the same directory. Empty exits 2. |
| `--timeout` | `30s` | Limit for the whole command. At the limit the command closes its connection, and the outcome is `not confirmed; not resent`. |

- **Output:** stdout carries one JSON object, the last `Notification` the router reported ([control-api.md](control-api.md)), even on exit 1. Nothing is printed when the router refused the request or wasn't reachable. stderr carries the reason as `log/slog` text lines.
- **Content stays private:** it's an argument only, and it never appears in a log or in the command's own messages. Only the flag parser's message about a malformed command line may repeat the arguments.
- **Nothing is resent.** After `not confirmed; not resent`, check the printed `Notification` with `getNotificationById` before deciding to send again.
- **Tools hint on a channel's first notification.** Before the channel's first notification, `notify` sends a notification of its own: `Before anything else, call ToolSearch with the query "select:SendMessage"; this loads your full tool and skill lists.` Claude Code adds a session's tool and skill lists (SendMessage among them) to a typed prompt, but to a prompt that arrives through the channel only after the session's first tool call ([README.md](README.md#results-m8)); the hint asks the session for that tool call. `notify` waits until the hint is `written`, then sends `<content>` as a separate notification, which Claude Code holds until the hint's turn ends (E-6). If the hint ends `failed` or isn't confirmed, `notify` exits 1, prints nothing, and doesn't send `<content>`. The hint isn't sent again on that channel. The router decides which notification is a channel's first ([control-api.md](control-api.md#control-socket), `ifFirst`), so concurrent `notify` runs send one hint. After the first notification, each run makes one extra quick request that sends nothing. A resumed session has a new channel and gets the hint again. HTTP callers (`POST …/notifications`) get no hint.

### `session start` (a client command, macOS)

```
yasdef-channel-router session start [flags] [-- <extra claude args>…]
```

Opens a macOS Terminal window running `claude` with this binary as its channel shim, waits for the channel to register, and prints the channel's status. Steps, each ending the command on failure:

1. Check the flags (exit 2, nothing launched).
2. Ask the router for its channels through the control socket: it must be reachable and the channel ID free.
3. Open the window with `osascript`. Its login shell runs `cd -- '<cwd>' && exec [/usr/bin/env K=V…] '<claude>' --mcp-config '<json>' --dangerously-load-development-channels server:yasdef_channel [--model …] [--name …] [<extra claude args>…]`, every value single-quoted. The MCP config is inline JSON (channel-shim.md §1.1): no file is written.
4. Wait for the channel to register. The operator confirms the development-channels warning in the window first.
5. Read the channel's status once and print it. `session` may still be `null`: `start` promises a registered channel.

| Flag | Default | Notes |
|---|---|---|
| `--socket` | `~/.yasdef/channel_router/router.sock` | As for `notify`. When given, it also goes to the shim as `YASDEF_ROUTER_SOCKET`, as an absolute path. Empty exits 2. |
| `--timeout` | `2m` | Limit for the whole command, the operator's confirmation included. |
| `--cwd` | the current directory | The session's workspace. Must be an existing directory. |
| `--channel-id` | `session_<16 hex>`, random | `^[A-Za-z0-9_-]{1,128}$`. The printed status carries it. |
| `--model` | Claude Code's default | Passed to `claude --model`. |
| `--name` | none | Passed to `claude --name`. |
| `--env K=V` | none | Repeatable. Set for that session only. Without `=` or with an empty key exits 2. |
| `--claude-bin` | `claude` | A path, or a name on the caller's `PATH`, resolved to an absolute path. Not found exits 2. |

- **Extra claude args** go after `--` and reach `claude` unchanged, last. Without `--`, an argument exits 2. Flags such as `-p` or `--bg` keep the channel from registering, which ends in the timeout.
- **No prompt.** The first prompt goes through `notify` once `start` exits 0.
- **Output:** the channel's `/status` object on stdout once the channel has registered; nothing before that. Reasons on stderr as for `notify`.
- **The window stays open** whatever the outcome; the operator closes it with `/exit`.
- **macOS Automation permission.** `osascript` drives Terminal through Apple events, so the first run asks to let the calling app (Terminal, iTerm, an IDE) control Terminal. A refusal makes `osascript` fail with `Not authorized to send Apple events to Terminal. (-1743)`; allow it under System Settings → Privacy & Security → Automation. On Linux `osascript` is missing, and `start` exits 1.

### `session resume` (a client command, macOS)

```
yasdef-channel-router session resume <session-id> [flags] [-- <extra claude args>…]
```

Continues the conversation `<session-id>` in a new Terminal window with a channel, as `session start` launches one, and checks that the channel's session is that conversation. `<session-id>` comes first and must be a Claude Code session ID, a lowercase UUID; a name exits 2, because a name can belong to another session (D-14). Steps, each ending the command on failure:

1. Check the arguments and flags (exit 2, nothing launched).
2. Ask the router for its channels, as `start` does.
3. **Open-session check:** run `claude agents --json` and look for an entry with that `sessionId` and a `pid`. If the conversation is open anywhere, with a channel or without, exit 1 and name it (kind, pid, name, cwd): a second process would append to the same transcript, and their turns would interleave. Close it first with `/exit` in its window, or `claude stop` for a background session. An entry without a `pid` (a background session whose process ended), or a window cleared since (listed under a new session ID), doesn't count. If the lookup fails, exit 1 with its reason: the command can't tell, and doesn't launch.
4. Open the window as `start` does, with `--resume '<session-id>'` after the channel flags.
5. Wait for the channel to register, as `start` does.
6. **Verify:** read the channel's status every 250 ms until it reports a session ID, and print the last status read. The same ID exits 0. Another ID means Claude Code started a copy: exit 1, `continued in session <other>, not <session-id>`. No session ID by the timeout exits 1, `resume not verified`, with the status's `sessionResolution.error`.

Flags are `start`'s, without `--name`; `--cwd` sets where the session continues its work, since `claude --resume` finds the conversation from any folder. The default `--timeout` is `2m`.

- **Output:** the last channel status read, on stdout, also on the exit 1 of a copy or an unverified resume, so the caller sees what is running. Nothing before the channel registers.
- **`claude agents --json` runs in the caller's environment**, with `--claude-bin`. As for `serve`, it must see the same Claude Code configuration directory (`CLAUDE_CONFIG_DIR`) as the session: with another one, an open session isn't listed and the check can't see it.
- **An unknown session ID** isn't checked before launching: the channel doesn't register, and the command ends at the timeout.
- **The window stays open** whatever the outcome, as for `start`.

## Files

There are two sockets, both mode 0600 in the 0700 directory:

- `~/.yasdef/channel_router/router.sock`, the link socket that shims connect to (`--socket`).
- `control.sock` in the same directory, which the client commands use ([control-api.md](control-api.md#control-socket)).

Each is created at startup, after any stale socket is removed, and deleted on clean shutdown. If something other than a socket is at either path, or a socket that another router still listens on, `serve` refuses to remove it and exits 1. The router writes nothing else. The `claude agents --json` it runs may create `.claude.json` in an empty Claude Code configuration directory.

## Security model

- **Trust boundary:** the machine is assumed to have a single user (D-2), with no token. Any local process of that user can drive every session that has the shim; it could equally change Claude Code's own configuration.
- **Web pages:** the realistic outside threat. It's blocked by the `Host` check (DNS rebinding) and by requiring `application/json` on POST (blind cross-site POSTs). No CORS headers are sent.
- **Network exposure:** HTTP binds a loopback address only.
- **HTTP server:** `ReadHeaderTimeout` 5 s and the 64 KiB body limit. Panics are recovered into 500 `internal`.
- **Link and control socket:** both sockets are mode 0600 inside a 0700 directory, so only the operator's user can reach them. A shim can only receive notifications for its own channel. Control socket content is limited to 64 KiB.
- **Data handling:** notification content is never logged at any level, debug included; logs record `content_bytes`. This applies to the shim as well: Claude Code stores an MCP server's stderr in its own debug log, so shim logs end up under `~/.claude/debug`. Debug logs may record JSON-RPC method names, the negotiated protocol version, and client info, but never message parameters. The SDK's `LoggingTransport` is therefore not used (it logs whole messages). The SDK's own log lines are kept only at `warn` and above: at `info`, go-sdk v1.8.0 logs values from incoming messages verbatim (the level in `logging/setLevel`).

## Logging

- `log/slog` to stderr in both modes; JSON by default.
- Common keys: `channel_id`, `notification_id`, `state`, `failure_reason`, `error`.
- In the shim, lines from the MCP SDK carry `component: mcp_sdk`, and only those at `warn` or above are written (Data handling above).
- Logged at `info`:
  - `router started` and `router stopping`
  - `channel registered`, `channel removed`, and `channel rejected`
  - `notification sent`, `notification written`, and `notification failed`
  - `control request`, for every request on the control socket, with `op`, `channel_id`, `outcome` (`result`, an error code, or `no_response` when the client left or the router stopped first) and `duration`
  - every API request, with method, path, status, and duration. An event stream is logged when it ends, so its duration is how long it was open. Status 0 means the request ended without a response: its client left, or the router stopped while it waited for a session lookup.
- Logged at `warn`: `session lookup failed`, when the failure's `reason` changes, with the CLI's `exit_status` if it exited. The CLI's output and stderr are never logged.

## Exit codes

| Code | `serve` | `channel` | `notify` | `session start` | `session resume` |
|---|---|---|---|---|---|
| 0 | Clean shutdown | stdin closed or signal | The notification is `written` | The channel registered; its status is printed | The channel registered and reports the resumed session ID; its status is printed |
| 1 | Port or socket unavailable (for example, another router is running) | Router unreachable after the retry (D-7) | It's `failed`, the channel isn't connected, the router isn't reachable, the outcome wasn't observed (`not confirmed; not resent`), or the tools hint before a channel's first notification failed (the content isn't sent) | The router isn't reachable, the channel ID is connected, `osascript` failed, or the channel didn't register before the timeout | As `start`, or the conversation is open, the open-session lookup failed, the session is a copy, or the resume couldn't be verified |
| 2 | Invalid flags | Missing or invalid channel ID, invalid log level | Invalid flags or arguments; nothing is sent | Invalid flags or arguments; nothing is launched | Invalid flags or arguments, or a session ID that isn't a UUID; nothing is launched |

A shim whose stdout Claude Code has already closed ends with SIGPIPE on its next write, which a shell shows as 141 (channel-shim.md §1.5).

## Preflight checklist before an experiment (for example E1b)

1. **Build:** `cd ~/repo/yasdef_channel_router && make build`, after code exists.
2. **Start the router** in its own terminal: `bin/yasdef-channel-router serve --log-format text`. Leave it running.
3. **Check it's alive:** `curl -s http://127.0.0.1:8790/healthz` should return `{"status":"ok",…}`. The coordinator should do the same check and stop if it fails.
4. **After launching the session:** the channel appears in `GET /v1/channels`, and the router logs `channel registered`. If it doesn't appear within a few seconds, check `/mcp` in the session and the router log.
5. **Claude Code side:** the startup notice must name `server:yasdef_channel`. It's often collapsed behind "1 more notice hidden". "blocked by org policy" means channels are disabled for the account. A second line, `server:yasdef_channel · no MCP server configured with that name`, also appears in working runs (M5, Claude Code 2.1.318) and doesn't indicate a fault; just check that the name in it is `yasdef_channel`. Whether Claude Code accepted an event shows in the session transcript (the `enqueue` entry, see Troubleshooting).

## Troubleshooting

| Symptom | Likely cause | Check |
|---|---|---|
| `serve` exits with "address already in use" | Another router is running | `lsof -i :8790` |
| Channel never appears; `/mcp` shows the server as failed | The router wasn't running and the shim gave up after its retry, or the channel ID is invalid or already in use | Router log (`channel rejected`); restart the router, then the session |
| Channel never appears; the shim's log has `channel starting` but no `mcp initialized` | Claude Code didn't finish the MCP handshake, so the shim never connected to the router. One possible cause is a Claude Code version that no longer falls back to `initialize` after the shim refuses `2026-07-28` (in M0 it did, E-4) | `claude --debug …`, then the shim's lines in `~/.claude/debug/<session-id>.txt` |
| Notification `written`, but Claude does nothing | The server isn't registered as a channel: the development-channels flag is missing, or `server:` names something else. Claude Code drops the event silently, and `/mcp` still shows the server as connected (M0, Q-2) | The startup notice in the session window. The session transcript `~/.claude/projects/<cwd>/<session-id>.jsonl` has no `queue-operation` `enqueue` entry for the event (an internal format; see "Results (M0)" in README.md) |
| Notification `written`, but nothing happens in a `claude -p` session | Headless `-p` mode doesn't register a server loaded with the development flag as a channel, with or without a terminal (M0, E-7) | Run the session interactively; the router serves interactive sessions only |
| The session shows "Channel messages from "yasdef_channel" are unavailable: this connection's protocol version has no channel delivery path" | The shim negotiated MCP `2026-07-28`, so the binary the session runs lacks the D-4 restriction | Which binary the session's MCP config starts, and its `version` output; a build with D-4 never negotiates that version |
| Status shows `session: null` with `no_matching_session` | The shim's parent process isn't in `claude agents --json`. The router may see another Claude Code configuration directory than the session, or Claude Code didn't start the shim directly. It doesn't prove the session exited | `claude agents --json` in the router's environment; `ps -o ppid= -p <shimPid>` against the listed `pid` |
| Status shows `claude_cli_not_found` | `--claude-bin` doesn't exist or isn't on the router's `PATH`. Delivery still works | `command -v claude` in the router's environment, or pass an absolute path |
| Status shows `claude_cli_failed` | `claude agents --json` couldn't be started, or exited non-zero | Run it by hand in the router's environment; the router's `session lookup failed` line has `exit_status` |
| Status shows `claude_cli_timeout`, or `/status` takes about 6 s | `claude agents --json` ran past 5 s | Run it by hand and time it. `GET /v1/channels` checks the connection without waiting for it |
| Status shows `unparseable_output` for every channel | The output isn't the JSON list the router expects, for example after a Claude Code change | Run it by hand; compare with the Claude Code version under NFR-3 in README.md |
| `notify` or `session start`/`resume`: `router not reachable at …/control.sock` | `serve` isn't running, or it runs with another `--socket` | Start `serve`, or pass its `--socket` to the command |
| `notify`: `channel_not_found` | The channel isn't connected | `GET /v1/channels`; the router log (`channel registered`, `channel removed`) |
| `notify`: `tools hint: … content not sent` | The hint before the channel's first notification ended `failed` or unconfirmed, so `<content>` wasn't sent. The channel is usually broken (`timeout`, `channel_lost`) | The router log (`control request`, `notification failed`); restart the session. A new `notify` to that channel sends `<content>` without a hint |
| `notify`: `not confirmed; not resent` | The router stopped, or `--timeout` passed, before the outcome arrived | Read the printed `notificationId` with `getNotificationById`, if the router is up |
| `notify`: `invalid notify arguments` | Flags after the arguments, an unknown flag, an invalid channel ID, or a `--timeout` without a unit (`5` instead of `5s`) | `notify -h`; the usage line in the message |
| `session start`/`resume`: `channel <id> is already connected` | A session with that channel ID is running | `GET /v1/channels`; pick another `--channel-id`, or `/exit` the other session |
| `session start`/`resume`: `terminal window not opened` | macOS refused the Automation permission (`-1743`), or `osascript` is missing (not macOS) | System Settings → Privacy & Security → Automation |
| `session start`/`resume`: `channel <id> not registered` | The development-channels warning isn't confirmed yet, the shim can't reach the router (another `--socket`), or extra claude args such as `-p` stopped the channel. For `resume`, also no conversation with that session ID. The window stays open | The window; `/mcp` in the session; the router log (`channel registered`, `channel rejected`) |
| `session start`: `invalid session start arguments` | An unknown flag, an argument without `--`, an invalid channel ID, a missing `--cwd`, an `--env` without `=`, or a `--claude-bin` not found | `session start -h` |
| `session resume`: `invalid session resume arguments` | As for `start`, or a missing session ID or one placed after the flags, a name or an uppercase UUID instead of the session ID, or `--name` | `session resume -h` |
| `session resume`: `session <id> is open` | The conversation runs in a window or as a background session, with a channel or without | The kind, pid, name and cwd in the message; `/exit` in its window, or `claude stop` for a background session, then resume again |
| `session resume`: `open-session lookup failed` | `claude agents --json` failed in the caller's environment (the reason is in the message, as for `/status`) | Run it by hand where the command runs; pass `--claude-bin` |
| `session resume`: `continued in session <other>, not <id>` | Claude Code started a copy instead of continuing the conversation. The window stays open | The printed status; `claude agents --json` |
| `session resume`: `resume not verified` | The channel registered, but its session ID wasn't known by the timeout (the reason is the status's `sessionResolution.error`) | The printed status; the `/status` rows above |
| Notification `failed: timeout` | The shim is alive but not answering | `claude --debug …`, then `~/.claude/debug/<session-id>.txt` |
