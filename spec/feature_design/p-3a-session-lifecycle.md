# P-3a — Session lifecycle commands

**Proposal** · [P-3a in the proposal register](../proposals.md#p-3a-session-lifecycle-commands)

**Status:** agreed with the user, built in [M8](../implementation_plan.md#m8--p-3a-session-lifecycle-commands) and accepted with real Claude Code 2.1.346 on 2026-12-14 ([Acceptance](#unverified-with-a-manual-check)).

**Decisions:**

1. **Client commands launch sessions.** `session start` and `session resume` build the launch and open the Terminal window. The router daemon sees only a shim register ([Architecture](#architecture-who-does-what-and-why)).
2. **Client commands reach the daemon through its control socket**, with the link codec's NDJSON frames. The HTTP API stays as it is, for other callers.
3. **Visible launches only.** Background launches and `session stop` belong to [P-3b](../proposals.md#p-3b-the-coordinators-flow-building-blocks).
4. **The first prompt goes through the channel.** `start` and `resume` take no prompt; the caller sends it with `notify`. Before a channel's first notification, `notify` sends a tools hint of its own, because a channel prompt carries no tool or skill lists until the session's first tool call ([README.md, Results (M8)](../README.md#results-m8)).
5. **`notify` takes the content as an argument.**
6. **An unknown resume ID is reported by the registration timeout**, after an immediate format check.
7. **One `--socket` flag picks the router.** It names the router's link socket, as `serve --socket` does. Client commands use the control socket next to it, and a launched shim gets it as `YASDEF_ROUTER_SOCKET`.

## Product outcome and scope

**Who uses it:** a coordinator (a shell script, yasdef-cli, an agent with a skill, later the P-5 runner) that needs Claude Code sessions under the router, and the operator who runs it.

**Today:** the router follows a session only after its shim registers, and getting there is glue each caller writes: a channel ID, a per-session MCP config, the `claude` flags, a Terminal window, then waiting for the channel. A finished conversation has no process, so the router can't follow it until something relaunches it with a channel.

**After this change:** three client subcommands of the existing binary do those steps and report what they observed. Each one is one action; the caller decides what to do and when.

**Use case: reopen yesterday's implementer next to a fresh reviewer.**

```sh
R=bin/yasdef-channel-router
$R session resume e4c130d6-0b1a-4c55-9d0e-2f6a8b7c9d10 --cwd ~/repo/x --channel-id implementer
# A Terminal window opens. The operator confirms the development-channels warning.
# stdout: the channel's /status, with session.sessionId = e4c130d6-…, exit 0
$R session start --cwd ~/repo/x --model opus --name reviewer --channel-id reviewer
$R notify implementer "Recall the marker you recorded yesterday."
$R notify reviewer "Review the diff on branch fix-42."
```

If the implementer's conversation is still open anywhere, with a channel or without, `resume` refuses before launching anything and says which window it is: a second process would share the conversation (C-3).

**The boundary.** The router stays infrastructure. These commands launch, verify and deliver. Waiting for a session to become idle, watching forks, the timeline and the order of steps stay with the caller or P-3b.

**Entry.** Shim registration is the only way a session enters the router. A session launched by these commands and one a person launched with [channel-shim.md §1.1](../channel-shim.md#11-registering-the-shim-with-a-session) are followed the same way. The daemon keeps no record of who launched a session.

**Outside this feature:**

| Topic | Where it belongs |
|---|---|
| Background launches, stopping background sessions (`session stop`), waits, fork watching, timeline, preflight | [P-3b](../proposals.md#p-3b-the-coordinators-flow-building-blocks) |
| Background sessions with a channel, launching without the warning | [P-1](../proposals.md#p-1-ship-the-shim-as-an-approved-plugin-channel-no-development-channels-warning) |
| Running a sequence of steps from a file | [P-5](../proposals.md#p-5-read-and-run-coordinator-scenarios-from-a-file) |
| Closing an interactive window | The operator (`/exit`): Claude Code has no stop command for it |
| Starting `serve` | The operator. Client commands report `router not reachable` when it isn't running |
| Sessions without a channel, Linux terminals | Not planned here |

## Architecture: who does what, and why

**The problem.** The router can follow a session only after its shim registers, and the shim starts only when Claude Code is launched in a special mode: a channel ID, an MCP config, and the development-channels flag. A coordinator that creates the session itself has to know the router's launch recipe, then hand the session over: "I created a session; now attach to it and work with it." Every caller repeats that recipe.

**The split: mechanism here, policy with the caller.** This binary knows *how* to bring a session under the router. The caller decides *when* and *why*. No workflow or business context enters the router.

| This binary: how | The caller (coordinator, operator, an agent with a skill): when and why |
|---|---|
| Choose or accept the channel ID, build the MCP config, run `claude` with the channel flags in a Terminal window, wait for the shim to register, check the session ID on resume | Which sessions to start, on which model, in what order, what to send them, when a step is done, when to stop |

**Two processes, one binary.** The pattern matches `claude` and its background service, or `docker` and `dockerd`.

| Process | Lifetime | Started by | Role |
|---|---|---|---|
| `serve` (the router daemon) | Hours, in the background | The operator, once | Holds the shim connections, channels and notification records; relays prompts; answers the control socket and the HTTP API |
| Client commands (`session start`, `session resume`, `notify`) | Seconds, one per action | The caller | Do one action over the control socket, print the observed API object, exit. `start` and `resume` also run the launch |

```
operator, once:   yasdef-channel-router serve
caller, per step: yasdef-channel-router session start …      → launches, waits, prints, exits
                  yasdef-channel-router notify reviewer "…"  → sends once, waits, prints, exits
```

**Two doors into the daemon, one implementation.**

```
client commands ──control.sock (NDJSON frames)──▶ ┐
other callers   ──HTTP API (control-api.md)─────▶ ├─ serve: the same registry, records and link writes
shims           ──router.sock (link protocol)───▶ ┘
```

The control socket and the HTTP API are thin adapters over the same router code. The control socket is reachable only by the operator's user (mode 0600), the router pushes results on it, and it sees a client leave when its connection closes.

## Observable behavior

### Requirement — common rules for the client commands

```
yasdef-channel-router session start  [flags] [-- <extra claude args>…]
yasdef-channel-router session resume <session-id> [flags] [-- <extra claude args>…]
yasdef-channel-router notify [flags] <channel-id> <content>
```

| Flag | Commands | Default | Notes |
|---|---|---|---|
| `--socket` | start, resume, notify | `~/.yasdef/channel_router/router.sock` | The router's link socket, as `serve --socket`. The command connects to `control.sock` in the same directory. When set, `start` and `resume` pass it to the shim as `YASDEF_ROUTER_SOCKET` |
| `--timeout` | all | `2m` for `start` and `resume`, `30s` for `notify` | The whole command's limit. At the limit the command closes its connection and stops |
| `--cwd` | start, resume | the current directory | The session's workspace: the folder Claude Code works in. `claude --resume <uuid>` finds the conversation from any folder (C-3), so for `resume` it sets where the session continues its work |
| `--channel-id` | start, resume | `session_<16 hex>`, random | Must match `^[A-Za-z0-9_-]{1,128}$` |
| `--model` | start, resume | Claude Code's default | Passed to `claude --model` (an alias or a full model ID) |
| `--name` | start | none | Passed to `claude --name` |
| `--env K=V` | start, resume | none | Repeatable. Set for that session only, for example `CLAUDE_CODE_ENABLE_TODO_TOOLS=1` |
| `--claude-bin` | start, resume | `claude` | A path, or a name on `PATH`. Resolved to an absolute path before launching |

- **Output.** stdout carries one JSON object, the last API object the command observed, whenever there is one: the channel's `/status` for `start` and `resume` once the channel has registered, and the `Notification` for `notify` once the router accepted it. The objects are those of [control-api.md](../control-api.md). It is printed even on exit 1, so a caller can see what is running. stderr carries the reasons, as `log/slog` text lines.
- **Exit codes.** 0 success, 1 the action failed or was refused, 2 invalid flags or arguments. Exit 2 launches and sends nothing.
- **Extra claude args** after `--` are passed to `claude` unchanged, for example `--permission-mode auto`. Flags such as `-p` or `--bg` keep the channel from registering, which ends in the registration timeout.
- **Notification content** stays out of logs, the commands' own messages and the Terminal command line. The flag parser's messages about a malformed command line may repeat the arguments.

### Requirement — the control socket

`serve` listens on `control.sock` in the link socket's directory, mode 0600 inside the 0700 directory. It is created at startup and removed on clean shutdown by the same rules as the link socket. Each connection carries one request:

```
client → {"type":"request","op":"notify","channelId":"reviewer","content":"Review the diff."}
router → {"type":"event","body":{"notificationId":"n_7","channelId":"reviewer","state":"sent",…}}
router → {"type":"result","body":{"notificationId":"n_7","channelId":"reviewer","state":"written",…}}
router closes the connection
```

- The client sends one `request` frame. The router answers zero or more `event` frames, then one `result` or `error` frame, and closes the connection. A connection that ends before the `result` or `error` frame leaves the outcome unknown.
- `body` is the JSON object the HTTP API returns for the same data, except for `notify` with `ifFirst` on a channel that has already had a notification: `body: null`, and nothing is sent.
- Frames are at most 1 MiB (the link codec's limit), and `content` at most 64 KiB.
- An `error` frame carries a code from [control-api.md](../control-api.md): `{"type":"error","code":"channel_not_found","message":"…"}`.
- The router stops working on a request when the client closes the connection or `serve` shuts down. A notification still settles as usual.
- Each request is logged with its op, `channel_id`, outcome and duration. Content is never logged.

| Op | Fields | Frames | Errors |
|---|---|---|---|
| `channels` | — | `result`: the channel list, as `GET /v1/channels` | — |
| `wait_channel` | `channelId` | `result`: the channel's list entry, once it is registered | `invalid_request` |
| `status` | `channelId` | `result`: the channel's status, as `GET /v1/channels/{id}/status`, with the same wait for the session observation | `channel_not_found` |
| `notify` | `channelId`, `content`, optionally `ifFirst` | `event`: the `Notification` once the frame is written to the shim, as the 202 body (it may already be `written` or `failed`). `result`: the `Notification` in `written` or `failed`. With `ifFirst`, only the channel's first notification is sent, claimed atomically; any other answers `result` with `body: null` | `channel_not_found`, `content_too_large`, `channel_lost`, `invalid_request` |

A malformed frame, an unknown op, a missing field or empty content is `invalid_request`.

| Scenario | Given | When | Then |
|---|---|---|---|
| AC-21 Socket file | `serve` starts with `--socket <dir>/router.sock` | Inspect `<dir>` | `control.sock` exists with mode 0600. A clean shutdown removes it |
| AC-22 Bad request | A malformed frame, an unknown op, a missing `channelId`, empty content, or content over 64 KiB | Send it | An `error` frame with its code, then the connection closes. Nothing reaches any shim |
| AC-23 Client leaves | A client waits in `wait_channel` or for a `notify` result | It closes the connection | The router releases the request. The notification settles as usual and stays readable through the HTTP API |
| AC-24 Same objects | One router state | Run `channels`, `status` and `notify` over the socket and the matching HTTP calls | The bodies match the HTTP responses |

### Requirement — `session start` launches a visible session with a channel

1. Check the flags (exit 2 on a problem).
2. Connect to the control socket and send `channels`. Without a connection, exit 1, `router not reachable at <socket>`, with the hint to start `serve`, and launch nothing: a shim without a router exits after its retry (D-7).
3. The list must not contain the channel ID. Otherwise exit 1, `channel <id> is already connected`.
4. Open a Terminal window (`osascript`, `do script`) that runs:

   ```sh
   cd -- '<cwd>' && exec /usr/bin/env K=V… '<abs claude>' \
     --mcp-config '{"mcpServers":{"yasdef_channel":{"command":"<abs self>","args":["channel"],"env":{"YASDEF_CHANNEL_ID":"<id>"}}}}' \
     --dangerously-load-development-channels server:yasdef_channel \
     [--model <m>] [--name <n>] [<extra claude args>…]
   ```

   `/usr/bin/env K=V…` appears only with `--env`. `<abs self>` is this binary's own path. With `--socket`, the MCP config's `env` also has `"YASDEF_ROUTER_SOCKET":"<socket>"`. Every value is single-quoted for the login shell. If `osascript` fails or is missing (Linux), exit 1 with its message: visible sessions need macOS.
5. Send `wait_channel` for the ID. At the timeout, exit 1 with a short message that points to the troubleshooting row in [operations.md](../operations.md#troubleshooting), which lists the likely causes: the warning isn't confirmed yet, the shim couldn't reach the router, or extra args stopped the channel. The window stays open.
6. Send `status` once, print it, exit 0. `session` may be `null` here (for example with `claude_cli_not_found`); the channel is registered, which is what `start` promises.

| Scenario | Given | When | Then |
|---|---|---|---|
| **AC-1 Typical start** | The router is up, and the ID is free | `session start --model opus --name reviewer --channel-id reviewer -- --permission-mode auto` | One Terminal command as in step 4, with `--permission-mode auto` last. Once the channel registers, its status is printed. Exit 0 |
| AC-2 Router down | The control socket accepts no connection | `session start` | Exit 1, `router not reachable`. `osascript` isn't run |
| AC-3 ID in use | The channel ID is connected | `session start --channel-id x` | Exit 1, `already connected`. Nothing launched |
| AC-4 Invalid flags | An invalid channel ID, a missing `--cwd`, `--env` without `=`, or an empty `--socket` | `session start` | Exit 2. Nothing launched and nothing sent |
| AC-5 Terminal fails | `osascript` exits non-zero (no Automation permission) or is missing | `session start` | Exit 1 with its message |
| AC-6 Never registers | The channel doesn't register before the timeout | `session start --timeout 1s` | Exit 1, pointing to operations.md's troubleshooting. The window stays open |
| AC-7 Quoting | `--cwd`, `--env` values and extra args contain spaces, `'`, `"` and `$` | Run the generated command with a fake `claude` | The fake sees each value unchanged |

### Requirement — `session resume` continues a conversation with a channel

`<session-id>` must be a UUID; a name is refused (exit 2), because a name can belong to another session (D-14).

1. Steps 1–3 of `start`.
2. **Open-session check.** Run `claude agents --json` and look for an entry with that `sessionId` and a `pid`.
   - **None:** the conversation isn't open. Go on to step 3. An entry with that `sessionId` but no `pid` (a background session whose process ended) counts as none.
   - **Open,** with a channel or without: a second process would open the same session ID, and both would append to one transcript, so their turns interleave (C-3). `resume`'s verify step can't see this, because both report the same session ID. Exit 1 without launching, and name it: kind, pid, name, cwd, and how to close it (`/exit` in its window, or `claude stop <id>` for a background entry). The command leaves it open.
   - **A failed call** means it can't tell. Exit 1 with the reason (`claude_cli_not_found`, `claude_cli_failed`, `claude_cli_timeout`, `unparseable_output`). A second process on one conversation is worse than a reported failure.
3. Open the window as in `start` step 4, with `--resume <session-id>` added.
4. Wait for the channel as in `start` step 5. operations.md's troubleshooting row also lists an unknown session ID as a likely cause.
5. **Verify.** Send `status` every 250 ms until `session` isn't `null`, or the timeout. Print the last status.
   - `session.sessionId` equals `<session-id>`: exit 0.
   - Another ID: Claude Code started a copy. Exit 1, `continued in session <other>, not <session-id>`. The window stays open.
   - Still `null` at the timeout: exit 1 with `sessionResolution.error`, because the resume couldn't be verified.

| Scenario | Given | When | Then |
|---|---|---|---|
| **AC-8 Typical resume** | `S1` isn't listed. After launch, status reports `sessionId: S1` | `session resume S1` | The Terminal command has `--resume S1`. Status printed, exit 0 |
| AC-9 Open | An interactive entry with `sessionId: S1` and a `pid` (or a background one), whether or not a channel follows it | `session resume S1` | Exit 1, naming its kind, pid, name and cwd, with `/exit` (or `claude stop <id>`) as the hint. Nothing launched |
| AC-10 Not open | `S1` is listed without a `pid`, or the window that had it was cleared and is listed as `S2` | `session resume S1` | It launches |
| AC-11 Lookup fails | `claude agents --json` fails, hangs or prints broken JSON | `session resume S1` | Exit 1 with the reason. Nothing launched |
| AC-12 Not a UUID | The argument is a name | `session resume implementer` | Exit 2 |
| AC-13 Copy | After launch, status reports `sessionId: S9` | `session resume S1` | Status printed, exit 1, `continued in session S9, not S1` |
| AC-14 Unverified | Status keeps `session: null` until the timeout | `session resume S1` | Status printed, exit 1 with the lookup reason |
| AC-15 Unknown ID | No conversation `S1` exists | `session resume S1` | Exit 1 at the timeout, as AC-6 (manual check C-4) |

### Requirement — `notify` sends once and reports the observed result

`notify <channel-id> <content>` first sends the tools hint as a `notify` request with `ifFirst`: `Before anything else, call ToolSearch with the query "select:SendMessage"; this loads your full tool and skill lists.` If it is the channel's first notification, the router sends it and `notify` waits for it to settle; otherwise the router sends nothing and answers `body: null` at once. A hint that ends `failed` or isn't confirmed ends the command with exit 1 and nothing on stdout, without sending `<content>`. Then `notify` sends `<content>` in one `notify` request. The router answers with the record as of the write once the frame is written to the shim, then with the final record when the notification settles. If the connection ends after a first record that already shows `written` or `failed` (a fast ack), that record is the outcome. The router settles every notification within its ack timeout (5 s), so the command normally ends within about 5 s; `--timeout` is a safety limit. The command sends `<content>` once per run.

| Scenario | Given | When | Then |
|---|---|---|---|
| **AC-16 Written** | A connected channel whose shim acks, which has had a notification | `notify ch "text"` | The hint request sends nothing; one request with the content. The `written` record printed, exit 0 |
| AC-17 Failed | The notification ends `failed` (`timeout`, `channel_lost` or `shim_error`) | `notify ch "text"` | The content sent once. The record printed, exit 1 with `failureReason` |
| AC-18 Not connected | No such channel | `notify ch "text"` | Exit 1 with `channel_not_found`. Nothing printed on stdout |
| AC-19 Outcome not observed | The final record doesn't arrive before `--timeout`, or the connection ends after `sent` (for example, `serve` stopped) | `notify --timeout 1s ch "text"` | The record as of the write printed, exit 1, `not confirmed; not resent` |
| **AC-27 First notification** | A channel that has had no notification | `notify ch "text"` | The hint, then the content, as two notifications in that order; the content is sent once the hint is `written`. The content's record printed, exit 0 |
| AC-28 Hint fails | The hint ends `failed` or isn't confirmed | `notify ch "text"` | Exit 1, `tools hint: … content not sent`. Nothing on stdout; the content isn't sent |
| AC-29 One hint per channel | The channel has had a notification (through either door), or several `notify` runs start on a fresh channel at once | `notify ch "text"` | No further hint: of concurrent runs, exactly one sends it |
| AC-20 Content stays private | Any of AC-16 to AC-19 | Inspect the logs of `serve` and the shim, and `notify`'s own messages | The content never appears. The flag parser's messages about a malformed command line may repeat the arguments |

### PoC acceptance (D-12, manual, real Claude Code)

| Scenario | Steps | Then |
|---|---|---|
| **AC-25 Implementer and reviewer** | Record a marker in an implementer session, note its session ID, `/exit`. `session resume <id>`, then `session start --model <m>` for a reviewer. `notify` the implementer to recall the marker | `resume` exits 0 with the original session ID; the implementer recalls the marker. The reviewer's model shows in Claude Code's session UI |
| AC-26 Open sessions and refusals | `session resume <id>` while that session is open without a channel; again while it is open with one (for example right after AC-25); `session resume <unknown uuid>` | The first two are refused before launching. The third fails at the timeout |

## Technical design and alternatives

### Where the code goes

```
cmd/yasdef-channel-router/   session.go (start, resume flags), notify.go; main.go dispatches; serve.go serves the control socket
internal/link/               control frames: Request, Event, Result (Error is shared with the link protocol)
internal/router/             control.go: the control listener and its four operations
internal/client/             new: the client side
  control.go                 dial the control socket, send one request, read frames up to the final one
  terminal.go                the Terminal command and running osascript
  start.go                   Start and Resume: checks, launch, wait, verify
  notify.go                  Notify: one request, the pushed outcome
internal/session/            reused: CLI.List for the open-session check
```

- **One new package**, `internal/client`, because launching and calling the router is a separate responsibility from both the router and the shim. It imports `internal/link` and `internal/session` only. It decodes the bodies into its own small structs and prints the bodies it received unchanged.
- **The control listener** (`internal/router/control.go`) gets its socket from `router.Listen`, so permissions and stale-socket handling match the link socket. One goroutine per connection reads the request and runs it; a second read on the connection notices the client leaving and cancels the request's context. The operations call the code the HTTP handlers call: the channel lookup, `records.create` and the inline link write (invariant 2's order), and the status observation. Records signal when they settle and the registry signals registrations, so `notify` and `wait_channel` wait without polling. On shutdown `serve` closes the listener and the open control connections.
- **`main` stays thin** ([main.go](../../cmd/yasdef-channel-router/main.go)): parse and check flags (exit 2), build `client.Config`, call the package, print stdout, map errors to exit codes. Usage errors are checked in `cmd`, and flags are parsed as `serve` parses them; `-h` prints the usage.
- **Injected edges, so unit tests stay in-process:** `client.Config` takes `Open func(ctx context.Context, command string) error` (the real one runs `/usr/bin/osascript` with the script from `review42_experiments`), `List func(ctx context.Context) session.Snapshot` (the real one is `session.CLI.List`), the socket path, the status interval and the timeout.
- **The client's errors are sentinels or typed,** checked in its own tests: no connection, an `error` frame (its code and message), the ID in use, not registered, an open session (the listed entry's fields), a copy, unverified, not confirmed (sent, outcome not observed), and delivery failed. `cmd` maps any error to exit 1 in one place. Only `ErrRouterUnreachable` is exported, because `cmd` adds the hint to start `serve` for it.
- **`session.Entry` gains `cwd`**, used only in the open-session message. The API is unaffected: [`sessionJSONOf`](../../internal/router/observation.go) copies its eight fields explicitly.
- **Logging:** client commands use a text `slog` handler on stderr with snake_case keys (`channel_id`, `session_id`, `notification_id`). [`.golangci.yml`](../../.golangci.yml) lets `cmd/` touch `os.Stdout`; its comment and AGENTS.md invariant 1 cover "version output and client command results". Channel mode is unchanged.

### State and lifetime

The client commands keep no state, and the MCP config is passed inline, so they write nothing to disk. A control connection lives for one request. The Terminal window and the Claude Code process belong to the operator from the moment `osascript` returns; a command that fails or is interrupted leaves them running.

### Choices and alternatives

| Choice | Alternative | Why |
|---|---|---|
| Client commands launch | `POST /v1/sessions` in the daemon | The daemon stays infrastructure and owns no processes or launch policy. The wait for the human to confirm the warning lives in a short-lived command |
| A control socket with the link codec's frames | HTTP over loopback; Go's `net/rpc` | Reachable only by the operator's user, with no network. It reuses the fuzzed codec and `router.Listen`. The router pushes results and notices a client leaving, which `net/rpc` can't |
| A socket of its own for client commands | Clients on the link socket | Client connections never reach the shim registration code |
| One request per connection | Several requests on one connection | No request IDs, and closing the connection ends the request |
| `notify` gets its outcome pushed | Polling the notification | The command ends the moment the ack arrives |
| `wait_channel` | Polling the channel list | Registration is seen at once, with no polling interval |
| MCP config passed as a JSON string to `--mcp-config` | A per-session file | Claude Code's help says `--mcp-config` takes "JSON files or strings", so there are no files to place, protect or clean up. Check C-1 confirms that `server:` finds it |
| Verify `resume` by the channel's session ID (D-14 match) | Trust the launch | The only observable sign of a copy. It reuses P-2 as it is |
| Refuse when the open-session lookup fails | Launch anyway | A second process on one conversation interleaves its history (C-3); a reported failure costs only a retry |
| Refuse every open session, followed or not | Print the following channel's status when a channel already follows it | One rule, with no status read per channel |
| The tools hint sent by `notify`, as its own notification, on a channel's first notification decided by the router | `start` and `resume` priming the session; a convention for callers; the client checking `status` | Every caller of `notify` gets it, and the caller's content is unchanged. The router's atomic claim sends one hint even for concurrent runs, while `status` waits for the session lookup and races. HTTP callers get no hint |
| First prompt through `notify` | The prompt after `--` | One delivery path, no prompt text in the Terminal command or `ps`, and `--` stays free for extra claude args |
| Unknown ID found by the timeout | Looking for `<id>.jsonl` under `~/.claude/projects` | No dependence on an undocumented file layout. The cost is a slow error |
| Single quotes for the login shell | AppleScript-level escaping | One rule (`'` → `'\''`) covers sh, bash and zsh. A fish login shell isn't supported |

**Complexity added:** one client package, three subcommands, a control listener with four operations, three link frame types, settle and registration signals in the router, and one `session.Entry` field. **Invariants touched:** 1 (stdout use in `cmd/` grows; the shim is unchanged), 2 (`notify` over the socket uses the same inline link write), 3 (the commands print only observed API objects; `start` exit 0 means "the channel registered", not "Claude accepted it as a channel", Q-2), 4 (the control socket is 0600 in the 0700 directory; content stays out of logs on both paths), 6 (1 MiB frames and 64 KiB content on the control socket), 8 (`internal/client` imports only `internal/link` and `internal/session`).

### Unverified, with a manual check

Run with real Claude Code, together with AC-25 and AC-26, and record the results in this design:

| Check | Question | If the answer is no |
|---|---|---|
| C-1 | Does `--dangerously-load-development-channels server:yasdef_channel` find the server from an inline JSON `--mcp-config`? | Write a 0600 file under `~/.yasdef/channel_router/` per launch instead |
| C-2 | Does an interactive `claude --resume S1` keep `S1`, and does `/status` report it as soon as the channel registers? | Interactive resume can't be verified; revisit the verify step |
| C-3 | What does an interactive `claude --resume S1` do while `S1` is open elsewhere? | Only the wording of AC-9's message, since the check refuses first |
| C-4 | What does `claude --resume <unknown uuid>` show in the window? | Only the wording of AC-15's timeout message |

Results, 2026-11-30:

- **C-1: yes**, on Claude Code 2.1.333. A session launched with the inline JSON `--mcp-config` from `start` step 4 registered channel `c1`. A notification became `written`, and the transcript has the event's `enqueue` and `dequeue` entries, the event as `<channel source="yasdef_channel">`, and Claude's reply.
- **C-2: yes**, checked by the user on Claude Code 2.1.333: an interactive `claude --resume S1` keeps `S1`.
- **C-3,** observed by the user on Claude Code 2.1.333: while `S1` was open in a window started in `~`, `claude --resume S1` from `~/repo/review42_experiments` opened a second process on the same session ID. It made no copy, and both processes appended to one transcript (16 entries from one cwd, 8 from the other), so turns would interleave. `--resume <uuid>` finds a conversation from any folder. Hence AC-9 refuses every open session.

Results, 2026-12-14, experiment E6a in `review42_experiments` (Claude Code 2.1.346; router `d9b69d5` for runs 2 and 3, `e73dbea` with the tools hint for runs 5 and 6). Each run drove E2c's scenario with these commands: an implementer with 5 numbers, and a reviewer that adds them in 4 chained steps, one fork per step.

- **C-4,** run 6: for an unknown session ID the window shows `No conversation found with session ID: <id>`. No transcript is created and the channel never registers, so `resume` ends at the timeout with "not registered" (AC-15). Whether the development-channels warning came first wasn't noted.
- **AC-25 passed** (runs 3 and 6). `session resume` exited 0 with the original session ID after 4.9 s and 3.9 s, mostly the operator confirming the warning. The resumed implementer sent the reviewer exactly the numbers it had picked before the resume, and all four sums were correct. A reviewer started with `session start --model …` ran every turn on that model, while the account's default is Opus. The session's name survives `--resume`, and `--model` on `resume` switches the model of a conversation that ran on another one before.
- **AC-26 passed** (runs 3 and 6). While the conversation was open without a channel, and again while it was open with one, `resume` exited 1 within 0.1 s, naming the kind, pid, name and cwd, and no channel registered. An unknown session ID ended at the timeout, as above.
- **The tools hint** (AC-27 to AC-29 with real Claude Code, runs 5 and 6): with an implementer on Haiku and no hint in its own prompt, `notify` sent the hint only before each channel's first message. The session called ToolSearch, the tool and skill lists arrived in its next request, and it replied with SendMessage throughout. 9 of 9 and 18 of 18 checks passed.
- **A first prompt through the channel** starts a turn as one given after `--` does (runs 2 and 3).
- **Untested:** the default permission mode. Every session ran in `auto`, the operator's setting, so the reviewer's `claude --bg` and `claude stop` needed no approvals.

## Verification and spec updates

| Scenarios | Test |
|---|---|
| AC-21 to AC-24, AC-29 | Unit tests in `internal/router` for the control listener on a temp socket: each op's frames, each error, a client closing mid-wait (with `goleak`), bodies compared with the HTTP handlers' for the same state, and `ifFirst` (first, not first, after an HTTP notification, concurrent requests). Codec tests and fuzz seeds in `internal/link` for the new frames |
| AC-1 to AC-6, AC-8 to AC-14, AC-16 to AC-20, AC-27, AC-28 | Unit tests in `internal/client`, table-driven: a fake control server on a temp socket that scripts frames and records requests, a fake `Open` that records the command, and a fake `List` returning scripted snapshots. Each asserts the exit-relevant error, the stdout object, the number of `Open` calls and requests, and that content never reaches the log buffer |
| AC-4, AC-12, and the exit-code mapping | Unit tests in `cmd/yasdef-channel-router` for flag parsing |
| AC-7 | Integration test: build the command with `internal/client`, run it with `/bin/sh -c` and a fake `claude` that writes its arguments and environment to a file |
| AC-16, AC-20, AC-21, AC-27, AC-29 | Integration test: the real binary's `notify` against a real `serve` and a shim driven by the existing fake MCP client (`startShim`, `handshake` in [helpers_test.go](../../test/integration/helpers_test.go)); `control.sock` appears with mode 0600 and goes on shutdown. AC-17 stays unit-only: a real shim always acks |
| AC-25, AC-26, C-1 to C-4 | Manual, real Claude Code, run as an experiment in `review42_experiments` like M7's checks |
| The tools hint's effect | Manual: E6a rerun without a hint of its own; the implementer replies with SendMessage |

Spec updates, each in the change that adds the behaviour:

- [README.md](../README.md): functional requirements for the control socket and the client commands; glossary entries ("control socket", "client command", "visible session"); the scope line for the PoC; D-15 recording the decisions at the top of this design.
- [control-api.md](../control-api.md): a "Control socket" section with the frames, the ops and their errors. [openapi.yaml](../../openapi.yaml) and the HTTP part are unchanged.
- [architecture.md](../architecture.md): the control listener in the router's components; the `internal/client` package in the component table, code map and dependency rule; the flows "Client request over the control socket" and "Start and resume".
- [operations.md](../operations.md): `control.sock` under Files; the three subcommands, flags, output and exit codes; macOS's Automation permission for Terminal; `claude agents --json` running in the caller's environment (the same `CLAUDE_CONFIG_DIR` caveat as `serve`); troubleshooting rows for each exit-1 message.
- [channel-shim.md §1.1](../channel-shim.md#11-registering-the-shim-with-a-session): the inline `--mcp-config` form.
- [quality.md](../quality.md): the tests above.
- AGENTS.md: the layout (`internal/client`, the control listener), invariant 1's wording, invariant 4 (the control socket's mode), invariant 8's dependency rule. `.golangci.yml`: the `cmd/` comment.
- [proposals.md](../proposals.md): P-3a links here; background launches and `session stop` sit in P-3b.

## Dependencies and open questions

- Builds on [P-2](p-2-session-state.md) (M7, done): `/status` with the session matched by the shim's parent PID, used by `resume`'s verify step.
- No new Go dependency. The UUID check is a compiled regexp.

## Implementation plan

[M8 in the implementation plan](../implementation_plan.md#m8--p-3a-session-lifecycle-commands).
