# P-3a — Session lifecycle commands

**Proposal** · [P-3a in the proposal register](../proposals.md#p-3a-session-lifecycle-commands)

**Status:** reviewed by the user on 2026-11-30, planned as [M8](../implementation_plan.md#m8--p-3a-session-lifecycle-commands). On 2026-11-29 the user chose:

1. **Visible launches only.** Background launches are a separate scope and stay in [P-3b](../proposals.md#p-3b-the-coordinators-flow-building-blocks) for now. `session stop` belongs here: it is one lifecycle action.
2. **The first prompt goes through the channel.** `start` and `resume` take no prompt; the caller sends it with `notify`.
3. **An unknown resume ID is reported by the registration timeout**, after an immediate format check. The command doesn't read Claude Code's transcript files.

## Product outcome and scope

**Who uses it:** a coordinator (a shell script, yasdef-cli, later the P-5 runner) that needs Claude Code sessions under the router, and the operator who runs it.

**Today:** the router follows a session only after its shim registers, and getting there is glue each caller writes: a channel ID, a per-session MCP config, the `claude` flags, a Terminal window, then waiting for the channel. A finished conversation has no process, so the router can't follow it until something relaunches it with a channel.

**After this change:** four client subcommands of the existing binary do those steps and report what they observed. Each one is one action; the caller decides what to do and when.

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

If the implementer's conversation is still open in a window the router already follows, `resume` launches nothing and prints that channel's status. If it's open in a window without the channel, `resume` refuses before launching anything and says which window it is.

**The boundary.** The router stays infrastructure. These commands launch, verify and deliver. Waiting for a session to become idle, watching forks, the timeline and the order of steps stay with the caller or P-3b.

**Entry.** Shim registration stays the only way a session enters the router. A session launched by these commands and one a person launched with [channel-shim.md §1.1](../channel-shim.md#11-registering-the-shim-with-a-session) are followed the same way. The daemon keeps no record of who launched a session and doesn't change for this feature.

**Outside this feature:**

| Topic | Where it belongs |
|---|---|
| Background launches, waits, fork watching, timeline, preflight | [P-3b](../proposals.md#p-3b-the-coordinators-flow-building-blocks) |
| Background sessions with a channel, launching without the warning | [P-1](../proposals.md#p-1-ship-the-shim-as-an-approved-plugin-channel-no-development-channels-warning) |
| Running a sequence of steps from a file | [P-5](../proposals.md#p-5-read-and-run-coordinator-scenarios-from-a-file) |
| Closing an interactive window | The operator (`/exit`): Claude Code has no stop command for it |
| Sessions without a channel, Linux terminals | Not planned here |

## Observable behavior

### Requirement — common rules for the client commands

```
yasdef-channel-router session start  [flags] [-- <extra claude args>…]
yasdef-channel-router session resume <session-id> [flags] [-- <extra claude args>…]
yasdef-channel-router session stop <id>
yasdef-channel-router notify <channel-id> <content | ->
```

| Flag | Commands | Default | Notes |
|---|---|---|---|
| `--router` | start, resume, notify | `127.0.0.1:8790` | The router's HTTP address; a loopback IP literal, checked as `serve --listen` is |
| `--timeout` | all | `2m` for `start` and `resume`, `30s` for `notify` and `stop` | How long the command waits for what it observed to settle |
| `--cwd` | start, resume | the current directory | The session's workspace. Claude Code looks a conversation up per workspace, so `resume` must use the original one |
| `--channel-id` | start, resume | `session_<16 hex>`, random | Must match `^[A-Za-z0-9_-]{1,128}$` |
| `--model` | start, resume | Claude Code's default | Passed to `claude --model` (an alias or a full model ID) |
| `--name` | start | none | Passed to `claude --name` |
| `--env K=V` | start, resume | none | Repeatable. Set for that session only, for example `CLAUDE_CODE_ENABLE_TODO_TOOLS=1` |
| `--claude-bin` | start, resume, stop | `claude` | A path, or a name on `PATH`. Resolved to an absolute path before launching |
| `--socket` | start, resume | the router's default socket | Passed to the shim as `YASDEF_ROUTER_SOCKET` only when set, so it must match `serve --socket` |

- **Output.** stdout carries one JSON object, the last API object the command observed, whenever there is one: the channel's [`/status`](../control-api.md) response for `start` and `resume` once the channel has registered, and the [`Notification`](../control-api.md) for `notify` once the POST was accepted. It is printed even on exit 1, so a caller can see what is running. `stop` prints nothing on stdout. stderr carries the reasons, as `log/slog` text lines.
- **Exit codes.** 0 success, 1 the action failed or was refused, 2 invalid flags or arguments. Exit 2 never launches anything or sends anything.
- **Extra claude args** after `--` are passed to `claude` unchanged, for example `--permission-mode auto`. They aren't checked: flags such as `-p` or `--bg` keep the channel from registering, which ends in the registration timeout.
- **Notification content** is never written to stderr, logs or the Terminal command line.

### Requirement — `session start` launches a visible session with a channel

1. Check the flags (exit 2 on a problem).
2. `GET /healthz` must answer `ok`. Otherwise exit 1, `router not reachable at <addr>`, with the hint to start `serve`. Nothing is launched: a shim without a router exits after its retry (D-7).
3. `GET /v1/channels` must not list the channel ID. Otherwise exit 1, `channel <id> is already connected`.
4. Open a Terminal window (`osascript`, `do script`) that runs:

   ```sh
   cd -- '<cwd>' && exec /usr/bin/env K=V… '<abs claude>' \
     --mcp-config '{"mcpServers":{"yasdef_channel":{"command":"<abs self>","args":["channel"],"env":{"YASDEF_CHANNEL_ID":"<id>"}}}}' \
     --dangerously-load-development-channels server:yasdef_channel \
     [--model <m>] [--name <n>] [<extra claude args>…]
   ```

   `/usr/bin/env` is left out without `--env`. `<abs self>` is this binary's own path. Every value is single-quoted for the login shell. If `osascript` fails or is missing (Linux), exit 1 with its message: visible sessions need macOS.
5. Poll `GET /v1/channels` every 250 ms until the channel ID is listed. At the timeout, exit 1 with the likely causes: the warning isn't confirmed yet, the shim couldn't reach the router, or extra args stopped the channel. The window is left open.
6. Read `GET /v1/channels/{id}/status` once, print it, exit 0. `session` may be `null` here (for example with `claude_cli_not_found`); the channel is registered, which is what `start` promises.

| Scenario | Given | When | Then |
|---|---|---|---|
| **AC-1 Typical start** | The router is up, and the ID is free | `session start --model opus --name reviewer --channel-id reviewer -- --permission-mode auto` | One Terminal command as in step 4, with `--permission-mode auto` last. Once the channel is listed, its status is printed. Exit 0 |
| AC-2 Router down | `/healthz` doesn't answer | `session start` | Exit 1, `router not reachable`. `osascript` isn't run |
| AC-3 ID in use | The channel ID is connected | `session start --channel-id x` | Exit 1, `already connected`. Nothing launched |
| AC-4 Invalid flags | An invalid channel ID, a missing `--cwd`, `--env` without `=`, or a non-loopback `--router` | `session start` | Exit 2. Nothing launched and nothing sent |
| AC-5 Terminal fails | `osascript` exits non-zero (no Automation permission) or is missing | `session start` | Exit 1 with its message |
| AC-6 Never registers | The channel isn't listed before the timeout | `session start --timeout 1s` | Exit 1 with the likely causes. Nothing is closed |
| AC-7 Quoting | `--cwd`, `--env` values and extra args contain spaces, `'`, `"` and `$` | Run the generated command with a fake `claude` | The fake sees each value unchanged |

### Requirement — `session resume` continues a conversation with a channel

`<session-id>` must be a UUID; a name is refused (exit 2), because a name can belong to another session (D-14).

1. Steps 1–3 of `start`.
2. **Open-session check.** Run `claude agents --json` and look for an entry with that `sessionId` and a `pid`.
   - **None:** the conversation isn't open. Go on to step 3. An entry with that `sessionId` but no `pid` (a background session whose process ended) doesn't count.
   - **Open, and already followed by the router:** a connected channel's `/status` reports `session.pid` equal to that entry's `pid` (the D-14 match). Launch nothing. Print that channel's status and exit 0, noting on stderr that the session is already connected as channel `<id>`. The caller's `--channel-id`, `--model` and extra args are ignored, because nothing is launched.
   - **Open without a channel:** the router can't follow it, and launching a second process on an open conversation risks a copy. This includes a session whose shim gave up (D-7): a shim that can't register exits, so the router's channel list is the only source of truth. Within a shim's 5 s retry window `resume` refuses too; running it again after that window works. Exit 1 without launching, and name it: kind, pid, name, cwd, and how to close it (`/exit` in its window, or `session stop <id>` for a background entry). The command never closes it.
   - **A failed call** means it can't tell. Exit 1 with the reason (`claude_cli_not_found`, `claude_cli_failed`, `claude_cli_timeout`, `unparseable_output`). A second process on one conversation is worse than a reported failure.
3. Open the window as in `start` step 4, with `--resume <session-id>` added.
4. Wait for the channel as in `start` step 5. The timeout message also names an unknown session ID or the wrong `--cwd` as likely causes.
5. **Verify.** Poll the channel's `/status` until `session` isn't `null`, or the timeout. Print the last status.
   - `session.sessionId` equals `<session-id>`: exit 0.
   - Another ID: Claude Code started a copy. Exit 1, `continued in session <other>, not <session-id>`. The window is left open.
   - Still `null` at the timeout: exit 1 with `sessionResolution.error`, because the resume couldn't be verified.

| Scenario | Given | When | Then |
|---|---|---|---|
| **AC-8 Typical resume** | `S1` isn't listed. After launch, status reports `sessionId: S1` | `session resume S1` | The Terminal command has `--resume S1`. Status printed, exit 0 |
| AC-9 Open without a channel | An interactive entry with `sessionId: S1` and a `pid` (or a background one), and no connected channel's session has that `pid` | `session resume S1` | Exit 1, naming its kind, pid, name and cwd, with `/exit` (or `session stop <id>`) as the hint. Nothing launched |
| AC-9b Already followed | `S1` is open with `pid` P, and channel `impl`'s status reports `session.pid: P` | `session resume S1 --channel-id other` | `impl`'s status printed, exit 0, `already connected as channel impl` on stderr. Nothing launched |
| AC-10 Not open | `S1` is listed without a `pid`, or the window that had it was cleared and is listed as `S2` | `session resume S1` | It launches |
| AC-11 Lookup fails | `claude agents --json` fails, hangs or prints broken JSON | `session resume S1` | Exit 1 with the reason. Nothing launched |
| AC-12 Not a UUID | The argument is a name | `session resume implementer` | Exit 2 |
| AC-13 Copy | After launch, status reports `sessionId: S9` | `session resume S1` | Status printed, exit 1, `continued in session S9, not S1` |
| AC-14 Unverified | Status keeps `session: null` until the timeout | `session resume S1` | Status printed, exit 1 with the lookup reason |
| AC-15 Unknown ID | No conversation `S1` exists in `--cwd` | `session resume S1` | Exit 1 at the timeout, as AC-6 (manual check C-4) |

### Requirement — `notify` sends once and reports the observed result

`notify <channel-id> <content>` POSTs `{"content": …}` once. `-` reads the content from stdin. On 202 it polls the notification every 100 ms until its state isn't `sent`, then prints it. The router turns `sent` into `failed: timeout` after its ack timeout, so the wait normally ends within about 5 s; `--timeout` is a safety limit. Nothing is ever resent.

| Scenario | Given | When | Then |
|---|---|---|---|
| **AC-16 Written** | A connected channel whose shim acks | `notify ch "text"` | One POST. The `written` notification printed, exit 0 |
| AC-17 Failed | The notification ends `failed` (`timeout`, `channel_lost` or `shim_error`) | `notify ch "text"` | One POST. The record printed, exit 1 with `failureReason` |
| AC-18 Not connected | No such channel | `notify ch "text"` | Exit 1 with the API's `channel_not_found`. Nothing printed on stdout |
| AC-19 Still sent | The record stays `sent` past `--timeout` | `notify --timeout 1s ch "text"` | The record printed, exit 1, `not confirmed; not resent` |
| AC-20 From stdin | Content on stdin | `notify ch -` | The same as AC-16 with that content |
| AC-21 Content stays private | Any of AC-16 to AC-20 | Inspect stderr | The content never appears |

### Requirement — `session stop` stops a background session

`session stop <id>` runs `claude stop <id>` once and reports how it ended. Claude Code keeps the conversation, so `session resume` can continue it afterwards. `claude stop`'s own stderr goes to the command's stderr unchanged, so the operator sees Claude Code's reason; nothing of it is logged. The command doesn't talk to the router. If the session had a channel, its shim exits with the process and the router removes the channel as on any disconnect.

Claude Code has no stop command for interactive windows. A failed stop says so in its hint: close a window with `/exit`.

| Scenario | Given | When | Then |
|---|---|---|---|
| **AC-22 Typical stop** | `claude stop <id>` exits 0 | `session stop <id>` | One `claude stop <id>` run. Exit 0 |
| AC-23 Stop fails | `claude stop` exits non-zero (an unknown ID, an interactive session), or `--claude-bin` is missing | `session stop <id>` | Exit 1 with the exit status or `claude_cli_not_found`, and the `/exit` hint |
| AC-24 Hangs | `claude stop` runs past `--timeout` | `session stop --timeout 1s <id>` | The process group is killed. Exit 1, `claude_cli_timeout` |

### PoC acceptance (D-12, manual, real Claude Code)

| Scenario | Steps | Then |
|---|---|---|
| **AC-25 Implementer and reviewer** | Record a marker in an implementer session, note its session ID, `/exit`. `session resume <id>`, then `session start --model <m>` for a reviewer. `notify` the implementer to recall the marker | `resume` exits 0 with the original session ID; the implementer recalls the marker. The reviewer's model shows in Claude Code's session UI |
| AC-26 Open sessions and refusals | `session resume <id>` while that session is open without a channel; again while it is open with one (for example right after AC-25); `session resume <unknown uuid>` | The first is refused before launching. The second prints the existing channel's status and launches nothing. The third fails at the timeout |

## Technical design and alternatives

### Where the code goes

```
cmd/yasdef-channel-router/   session.go (start, resume, stop flags), notify.go; main.go dispatches
internal/client/             new: the client side
  router.go                  HTTP client for the five JSON operations used
  terminal.go                the Terminal command and running osascript
  start.go                   Start and Resume: checks, launch, wait, verify
  notify.go                  Notify: one POST, poll until settled
  stop.go                    Stop: one `claude stop <id>` run
internal/session/            reused: CLI.List for the open-session check
internal/link/               reused: ValidChannelID
```

- **One new package**, `internal/client`, because launching and calling the API is a separate responsibility from both the router and the shim. It imports `internal/session` and `internal/link` only, never `internal/router` or `internal/shim`. It decodes the API's JSON into its own small structs and prints the response bodies it received unchanged.
- **`main` stays thin** ([main.go](../../cmd/yasdef-channel-router/main.go)): parse and check flags (exit 2), build `client.Config`, call the package, print stdout, map errors to exit codes. Usage errors are checked in `cmd`, as `serve` does; `checkLoopback` is reused for `--router`.
- **Injected edges, so unit tests stay in-process:** `client.Config` takes `Open func(ctx context.Context, command string) error` (the real one runs `/usr/bin/osascript` with the script from `review42_experiments`), `List func(ctx context.Context) session.Snapshot` (the real one is `session.CLI.List`), the router address, and the poll interval and timeout.
- **Errors callers branch on are sentinels or typed:** `ErrRouterUnreachable`, `ErrChannelInUse`, `ErrNotRegistered`, `*SessionOpenError` (the listed entry's fields), `ErrSessionCopy`, `ErrUnverified`, `ErrNotConfirmed`, `*APIError` (code and message), `ErrDeliveryFailed`, `ErrStopFailed`. `cmd` maps them all to exit 1 in one place.
- **`session.Entry` gains `cwd` and `id`** (the background ID), used only in the open-session message. The API is unaffected: [`sessionJSONOf`](../../internal/router/observation.go) copies its eight fields explicitly.
- **HTTP client:** proxies off (`Transport.Proxy: nil`), as the Python `router_call` did. A request timeout above the status latency in [control-api.md](../control-api.md) (about 12 s worst case), so 15 s. The Go client sends the right `Host` header by itself.
- **Logging:** a text `slog` handler on stderr with snake_case keys (`channel_id`, `session_id`, `notification_id`). [`.golangci.yml`](../../.golangci.yml) already lets `cmd/` touch `os.Stdout`; its comment and AGENTS.md invariant 1 change from "version output" to "version output and client command results". In `channel` mode nothing changes.

### State and lifetime

The commands keep no state. Nothing is written to disk: the MCP config is passed inline. The Terminal window and the Claude Code process belong to the operator from the moment `osascript` returns. A command that fails or is interrupted never closes a window or stops a process.

### Choices and alternatives

| Choice | Alternative | Why |
|---|---|---|
| Client subcommands; the daemon unchanged | `POST /v1/sessions` in the router | D-12. The router would own processes and launch policy, which breaks the boundary. The daemon stays as tested in M5 and M7 |
| MCP config passed as a JSON string to `--mcp-config` | A per-session file, as in E1b | Claude Code 2.1.332's help says `--mcp-config` takes "JSON files or strings". No files to place, protect or clean up. Check C-1 confirms that `server:` finds it |
| Wait by polling `GET /v1/channels` | Polling `/status`, or an event | The channel list never waits for `claude agents --json`, so registration is seen within 250 ms. There's no registration event in the API, and adding one would change the daemon |
| `notify` polls the notification every 100 ms | An SSE stream of notification states, or a POST that waits for the final state | A notification settles once, within about 5 s (the ack timeout), and a read is an in-memory lookup, so polling costs a few dozen local requests at worst. A stream of every delivery on a channel may suit a monitor or timeline; that belongs to P-3b |
| Verify `resume` by the channel's session ID (D-14 match) | Trust the launch | The only observable sign of a copy. It reuses P-2 as it is |
| Refuse when the open-session lookup fails | Launch anyway | A second process on one conversation may make a copy or split the history; a reported failure costs only a retry |
| First prompt through `notify` (user's choice) | The prompt after `--` | One delivery path, no prompt text in the Terminal command or `ps`, and `--` stays free for extra claude args |
| Unknown ID found by the timeout (user's choice) | Looking for `<id>.jsonl` under `~/.claude/projects` | No dependence on an undocumented file layout. The cost is a slow error |
| Single quotes for the login shell | AppleScript-level escaping | One rule (`'` → `'\''`) covers sh, bash and zsh. A fish login shell isn't supported |

**Complexity added:** one package, four subcommands, and two new `session.Entry` fields. **Invariants touched:** 1 (stdout use in `cmd/` grows, and the shim is unchanged), 3 (the commands print only observed API objects; `start` exit 0 means "the channel registered", not "Claude accepted it as a channel", Q-2), 4 (content stays out of the command line and logs), 8 (the new package imports neither side).

### Unverified, with a manual check

Run with real Claude Code, together with AC-25 and AC-26, and record the results in this design:

| Check | Question | If the answer is no |
|---|---|---|
| C-1 | Does `--dangerously-load-development-channels server:yasdef_channel` find the server from an inline JSON `--mcp-config` (Q-1 was answered with a file)? | Write a 0600 file under `~/.yasdef/channel_router/` per launch instead |
| C-2 | Does an interactive `claude --resume S1` keep `S1`, and does `/status` report it as soon as the channel registers? | Interactive resume can't be verified; revisit the verify step |
| C-3 | What does an interactive `claude --resume S1` do while `S1` is open elsewhere? | Only the wording of AC-9's message, since the check refuses first |
| C-4 | What does `claude --resume <unknown uuid>` show in the window? | Only the wording of AC-15's timeout message |
| C-5 | Does `claude stop` accept the session ID as well as the short background ID, and does it return only after the process has ended? | Document which ID it takes; if it returns early, say so in AC-22's promise |

## Verification and spec updates

| Scenarios | Test |
|---|---|
| AC-1 to AC-6, AC-8 to AC-14 (with AC-9b), AC-16 to AC-21 | Unit tests in `internal/client`, table-driven: an `httptest` fake router (scripted `/healthz`, channel list, status and notification answers), a fake `Open` that records the command, and a fake `List` returning scripted snapshots. Each asserts the exit-relevant error, the stdout object, the number of `Open` calls and POSTs, and that content never reaches the log buffer |
| AC-4, AC-12 and the exit-code mapping | Unit tests in `cmd/yasdef-channel-router` for flag parsing |
| AC-22 to AC-24 | Integration test: the real binary's `session stop` with the fake `claude` script, extended to answer `stop <id>` with a scripted exit status, delay and stderr |
| AC-7 | Integration test: build the command with `internal/client`, run it with `/bin/sh -c` and a fake `claude` that writes its arguments and environment to a file |
| AC-16, AC-17 | Integration test: the real binary's `notify` against a real `serve` and a shim driven by the existing fake MCP client (`startShim`, `handshake` in [helpers_test.go](../../test/integration/helpers_test.go)) |
| AC-25, AC-26, C-1 to C-5 | Manual, real Claude Code, run as an experiment in `review42_experiments` like M7's checks |

Spec updates in the same change as the code:

- [README.md](../README.md): a functional requirement for the client commands, glossary entries ("client command", "visible session"), the scope line for the PoC, and a decision D-n recording the user's three choices above.
- [architecture.md](../architecture.md): the `internal/client` package in the component table, code map and dependency rule; a "Start and resume" flow.
- [operations.md](../operations.md): the four subcommands, flags, output and exit codes; macOS's Automation permission for Terminal; `claude agents --json` running in the caller's environment (the same `CLAUDE_CONFIG_DIR` caveat as `serve`); troubleshooting rows for each exit-1 message.
- [channel-shim.md §1.1](../channel-shim.md#11-registering-the-shim-with-a-session): the inline `--mcp-config` form, once C-1 confirms it.
- [quality.md](../quality.md): the tests above.
- AGENTS.md: the layout (`internal/client`), invariant 1's wording, and invariant 8's dependency rule. `.golangci.yml`: the `cmd/` comment.
- [proposals.md](../proposals.md): P-3a links here; background launches move to P-3b, and `session stop` stays in P-3a.
- No change to [control-api.md](../control-api.md) or [openapi.yaml](../../openapi.yaml): the commands use the existing API.

## Dependencies and open questions

- Builds on [P-2](p-2-session-state.md) (M7, done): `/status` with the session matched by the shim's parent PID, used by `resume`'s verify step.
- No new Go dependency. The UUID check is a compiled regexp.
- Open: C-1 to C-5 above. Only C-1 and C-2 can change the design; C-3 to C-5 change wording.

## Implementation plan

[M8 in the implementation plan](../implementation_plan.md#m8--p-3a-session-lifecycle-commands).
