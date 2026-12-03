# P-3a — Session lifecycle commands

**Proposal** · [P-3a in the proposal register](../proposals.md#p-3a-session-lifecycle-commands)

**Status:** reviewed by the user on 2026-11-30, planned as [M8](../implementation_plan.md#m8--p-3a-session-lifecycle-commands). On 2026-11-29 the user chose:

1. **Visible launches only.** Background launches are a separate scope and stay in [P-3b](../proposals.md#p-3b-the-coordinators-flow-building-blocks) for now. `session stop` was kept here at first, as one lifecycle action; see choice 5.
2. **The first prompt goes through the channel.** `start` and `resume` take no prompt; the caller sends it with `notify`.
3. **An unknown resume ID is reported by the registration timeout**, after an immediate format check. The command doesn't read Claude Code's transcript files.

On 2026-11-30, while planning M8, the user also chose:

4. **`notify` takes the content as an argument only.** The stdin form (`-`, formerly AC-20) is dropped: today's only caller is the operator with short prompts, and coordinators call the API directly. It can be added when a real caller needs it.
5. **`session stop` moves to P-3b.** These commands launch no background session, and nobody in their flow calls it: in the experiments the reviewer stopped its own forks, and an operator can run `claude stop <id>` directly. It belongs next to background launches and P-3b's "stop the remaining forks".
6. **No `--socket` flag.** The launched shim uses the default socket, so `start` and `resume` work with a router on its default socket. Only the integration tests run `serve` with `--socket`, and they never open a Terminal window.

On 2026-12-03, while reviewing the `notify` task, the user confirmed:

7. **The client command launches, not the daemon.** See [Architecture: who does what, and why](#architecture-who-does-what-and-why). The question is settled; don't reopen it without a new reason.

## Product outcome and scope

**Who uses it:** a coordinator (a shell script, yasdef-cli, later the P-5 runner) that needs Claude Code sessions under the router, and the operator who runs it.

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

**Entry.** Shim registration stays the only way a session enters the router. A session launched by these commands and one a person launched with [channel-shim.md §1.1](../channel-shim.md#11-registering-the-shim-with-a-session) are followed the same way. The daemon keeps no record of who launched a session and doesn't change for this feature.

**Outside this feature:**

| Topic | Where it belongs |
|---|---|
| Background launches, stopping background sessions (`session stop`), waits, fork watching, timeline, preflight | [P-3b](../proposals.md#p-3b-the-coordinators-flow-building-blocks) |
| Background sessions with a channel, launching without the warning | [P-1](../proposals.md#p-1-ship-the-shim-as-an-approved-plugin-channel-no-development-channels-warning) |
| Running a sequence of steps from a file | [P-5](../proposals.md#p-5-read-and-run-coordinator-scenarios-from-a-file) |
| Closing an interactive window | The operator (`/exit`): Claude Code has no stop command for it |
| Sessions without a channel, Linux terminals | Not planned here |

## Architecture: who does what, and why

Confirmed by the user on 2026-12-03 (choice 7).

**The problem.** The router can follow a session only after its shim registers, and the shim starts only when Claude Code is launched in a special mode: a channel ID, an MCP config, and the development-channels flag. So the coordinator had to create the session with the router's own recipe and then hand it over: "I created a session; now attach to it and work with it." The flow is split in the wrong place, and every caller repeats the router's launch recipe.

**The split: mechanism here, policy with the caller.** This binary knows *how* to bring a session under the router. The caller decides *when* and *why*. No workflow or business context enters the router.

| This binary: how | The caller (coordinator, operator, an agent with a skill): when and why |
|---|---|
| Choose or accept the channel ID, build the MCP config, run `claude` with the channel flags in a Terminal window, wait for the shim to register, check the session ID on resume | Which sessions to start, on which model, in what order, what to send them, when a step is done, when to stop |

**Two processes, one binary.** The pattern matches `claude` and its background service, or `docker` and `dockerd`.

| Process | Lifetime | Started by | Role |
|---|---|---|---|
| `serve` (the router daemon) | Hours, in the background | The operator, once | Holds the shim connections, channels and notification records; relays prompts. Unchanged by this feature |
| Client commands (`session start`, `session resume`, `notify`) | Seconds, one per action | The caller | Do one action, print the observed API object, exit |

```
operator, once:   yasdef-channel-router serve
caller, per step: yasdef-channel-router session start …      → launches, waits, prints, exits
                  yasdef-channel-router notify reviewer "…"  → sends once, waits, prints, exits
```

**The client command launches.** `session start` and `session resume` choose the channel ID, build the MCP config, and run `claude` through `osascript`. The daemon only sees a shim register, the same as for a session a person launched by hand (see Entry).

**HTTP between the two.** They're separate processes, and the shim connections and records live only in `serve`'s memory, which a command that lasts seconds can't hold. The control API is the existing, tested, guarded way in, and the earlier Python coordinator used the same one. Callers see only the CLI; HTTP stays internal. A caller may still call the API directly for `notify` and status.

**Why the daemon doesn't launch** (a `POST /v1/sessions`, rejected):
- The daemon stays as tested in M5 and M7.
- A launch can wait up to 2 minutes for a person to confirm the warning. That wait stays out of an HTTP request and needs no launch-job state in the daemon.
- A launch bug can't affect channels that are already connected.
- Through the tokenless API (D-2), a caller can push prompts but can't start processes.

**No IPC at all, rejected.** A caller that keeps the router open over stdin/stdout would be the only one able to use it, and the router would die with that caller. A coordinator inside the router process is P-5.

**`serve` isn't started automatically.** If it isn't running, client commands exit 1 with `router not reachable`. Auto-start isn't planned.

## Observable behavior

### Requirement — common rules for the client commands

```
yasdef-channel-router session start  [flags] [-- <extra claude args>…]
yasdef-channel-router session resume <session-id> [flags] [-- <extra claude args>…]
yasdef-channel-router notify <channel-id> <content>
```

| Flag | Commands | Default | Notes |
|---|---|---|---|
| `--router` | start, resume, notify | `127.0.0.1:8790` | The router's HTTP address; a loopback IP literal, checked as `serve --listen` is |
| `--timeout` | all | `2m` for `start` and `resume`, `30s` for `notify` | The whole command's limit: it never runs longer. A request still running at the limit is cancelled |
| `--cwd` | start, resume | the current directory | The session's workspace: the folder Claude Code works in. `claude --resume <uuid>` finds the conversation from any folder (C-3's run), so for `resume` it decides where the session continues its work |
| `--channel-id` | start, resume | `session_<16 hex>`, random | Must match `^[A-Za-z0-9_-]{1,128}$` |
| `--model` | start, resume | Claude Code's default | Passed to `claude --model` (an alias or a full model ID) |
| `--name` | start | none | Passed to `claude --name` |
| `--env K=V` | start, resume | none | Repeatable. Set for that session only, for example `CLAUDE_CODE_ENABLE_TODO_TOOLS=1` |
| `--claude-bin` | start, resume | `claude` | A path, or a name on `PATH`. Resolved to an absolute path before launching |

- **Output.** stdout carries one JSON object, the last API object the command observed, whenever there is one: the channel's [`/status`](../control-api.md) response for `start` and `resume` once the channel has registered, and the [`Notification`](../control-api.md) for `notify` once the POST was accepted. It is printed even on exit 1, so a caller can see what is running. stderr carries the reasons, as `log/slog` text lines.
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

   `/usr/bin/env` is left out without `--env`. `<abs self>` is this binary's own path. The shim gets no `YASDEF_ROUTER_SOCKET`, so it uses the default socket (choice 6). Every value is single-quoted for the login shell. If `osascript` fails or is missing (Linux), exit 1 with its message: visible sessions need macOS.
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
   - **Open,** with a channel or without: a second process would open the same session ID, and both would append to one transcript, so their turns interleave (C-3). `resume`'s verify step can't see this, because both report the same session ID. Exit 1 without launching, and name it: kind, pid, name, cwd, and how to close it (`/exit` in its window, or `claude stop <id>` for a background entry). The command never closes it.
   - **A failed call** means it can't tell. Exit 1 with the reason (`claude_cli_not_found`, `claude_cli_failed`, `claude_cli_timeout`, `unparseable_output`). A second process on one conversation is worse than a reported failure.
3. Open the window as in `start` step 4, with `--resume <session-id>` added.
4. Wait for the channel as in `start` step 5. The timeout message also names an unknown session ID as a likely cause.
5. **Verify.** Poll the channel's `/status` until `session` isn't `null`, or the timeout. Print the last status.
   - `session.sessionId` equals `<session-id>`: exit 0.
   - Another ID: Claude Code started a copy. Exit 1, `continued in session <other>, not <session-id>`. The window is left open.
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

`notify <channel-id> <content>` POSTs `{"content": …}` once. On 202 it polls the notification every 100 ms until its state isn't `sent`, then prints it. The router turns `sent` into `failed: timeout` after its ack timeout, so the wait normally ends within about 5 s; `--timeout` is a safety limit. Nothing is ever resent.

| Scenario | Given | When | Then |
|---|---|---|---|
| **AC-16 Written** | A connected channel whose shim acks | `notify ch "text"` | One POST. The `written` notification printed, exit 0 |
| AC-17 Failed | The notification ends `failed` (`timeout`, `channel_lost` or `shim_error`) | `notify ch "text"` | One POST. The record printed, exit 1 with `failureReason` |
| AC-18 Not connected | No such channel | `notify ch "text"` | Exit 1 with the API's `channel_not_found`. Nothing printed on stdout |
| AC-19 Still sent | The record stays `sent` past `--timeout` | `notify --timeout 1s ch "text"` | The record printed, exit 1, `not confirmed; not resent` |
| AC-21 Content stays private | Any of AC-16 to AC-19 | Inspect stderr | The content never appears |

### PoC acceptance (D-12, manual, real Claude Code)

| Scenario | Steps | Then |
|---|---|---|
| **AC-25 Implementer and reviewer** | Record a marker in an implementer session, note its session ID, `/exit`. `session resume <id>`, then `session start --model <m>` for a reviewer. `notify` the implementer to recall the marker | `resume` exits 0 with the original session ID; the implementer recalls the marker. The reviewer's model shows in Claude Code's session UI |
| AC-26 Open sessions and refusals | `session resume <id>` while that session is open without a channel; again while it is open with one (for example right after AC-25); `session resume <unknown uuid>` | The first two are refused before launching. The third fails at the timeout |

## Technical design and alternatives

### Where the code goes

```
cmd/yasdef-channel-router/   session.go (start, resume, stop flags), notify.go; main.go dispatches
internal/client/             new: the client side
  router.go                  HTTP client for the five JSON operations used
  terminal.go                the Terminal command and running osascript
  start.go                   Start and Resume: checks, launch, wait, verify
  notify.go                  Notify: one POST, poll until settled
internal/session/            reused: CLI.List for the open-session check
internal/link/               reused: ValidChannelID
```

- **One new package**, `internal/client`, because launching and calling the API is a separate responsibility from both the router and the shim. It imports `internal/session` and `internal/link` only, never `internal/router` or `internal/shim`. It decodes the API's JSON into its own small structs and prints the response bodies it received unchanged.
- **`main` stays thin** ([main.go](../../cmd/yasdef-channel-router/main.go)): parse and check flags (exit 2), build `client.Config`, call the package, print stdout, map errors to exit codes. Usage errors are checked in `cmd`, as `serve` does; `checkLoopback` is reused for `--router`.
- **Injected edges, so unit tests stay in-process:** `client.Config` takes `Open func(ctx context.Context, command string) error` (the real one runs `/usr/bin/osascript` with the script from `review42_experiments`), `List func(ctx context.Context) session.Snapshot` (the real one is `session.CLI.List`), the router address, and the poll interval and timeout.
- **Errors callers branch on are sentinels or typed:** `ErrRouterUnreachable`, `ErrChannelInUse`, `ErrNotRegistered`, `*SessionOpenError` (the listed entry's fields), `ErrSessionCopy`, `ErrUnverified`, `ErrNotConfirmed`, `*APIError` (code and message), `ErrDeliveryFailed`. `cmd` maps them all to exit 1 in one place.
- **`session.Entry` gains `cwd`**, used only in the open-session message. The API is unaffected: [`sessionJSONOf`](../../internal/router/observation.go) copies its eight fields explicitly.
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
| Refuse when the open-session lookup fails | Launch anyway | A second process on one conversation interleaves its history (C-3); a reported failure costs only a retry |
| Refuse every open session, followed or not | Print the following channel's status when a channel already follows it | One rule, and no `/status` read per channel. The only reason to resume a session the router follows is a rerun, which isn't a workflow (user, 2026-11-30) |
| First prompt through `notify` (user's choice) | The prompt after `--` | One delivery path, no prompt text in the Terminal command or `ps`, and `--` stays free for extra claude args |
| Unknown ID found by the timeout (user's choice) | Looking for `<id>.jsonl` under `~/.claude/projects` | No dependence on an undocumented file layout. The cost is a slow error |
| Single quotes for the login shell | AppleScript-level escaping | One rule (`'` → `'\''`) covers sh, bash and zsh. A fish login shell isn't supported |

**Complexity added:** one package, three subcommands, and one new `session.Entry` field. **Invariants touched:** 1 (stdout use in `cmd/` grows, and the shim is unchanged), 3 (the commands print only observed API objects; `start` exit 0 means "the channel registered", not "Claude accepted it as a channel", Q-2), 4 (content stays out of the command line and logs), 8 (the new package imports neither side).

### Unverified, with a manual check

Run with real Claude Code, together with AC-25 and AC-26, and record the results in this design:

| Check | Question | If the answer is no |
|---|---|---|
| C-1 | Does `--dangerously-load-development-channels server:yasdef_channel` find the server from an inline JSON `--mcp-config` (Q-1 was answered with a file)? | Write a 0600 file under `~/.yasdef/channel_router/` per launch instead |
| C-2 | Does an interactive `claude --resume S1` keep `S1`, and does `/status` report it as soon as the channel registers? | Interactive resume can't be verified; revisit the verify step |
| C-3 | What does an interactive `claude --resume S1` do while `S1` is open elsewhere? | Only the wording of AC-9's message, since the check refuses first |
| C-4 | What does `claude --resume <unknown uuid>` show in the window? | Only the wording of AC-15's timeout message |

Results, 2026-11-30:

- **C-1: yes**, on Claude Code 2.1.333. A session launched with the inline JSON `--mcp-config` from `start` step 4 registered channel `c1`. A `notify` became `written`, and the transcript has the event's `enqueue` and `dequeue` entries, the event as `<channel source="yasdef_channel">`, and Claude's reply. No config file is needed.
- **C-2: yes**, checked by the user on Claude Code 2.1.333: an interactive `claude --resume S1` keeps `S1`.
- **C-3,** observed by the user on Claude Code 2.1.333: while `S1` was open in a window started in `~`, `claude --resume S1` from `~/repo/review42_experiments` opened a second process on the same session ID. It made no copy, and both processes appended to one transcript (16 entries from one cwd, 8 from the other), so turns would interleave. It also shows that `--resume <uuid>` finds a conversation from any folder. Hence AC-9 refuses every open session.

## Verification and spec updates

| Scenarios | Test |
|---|---|
| AC-1 to AC-6, AC-8 to AC-14, AC-16 to AC-21 | Unit tests in `internal/client`, table-driven: an `httptest` fake router (scripted `/healthz`, channel list, status and notification answers), a fake `Open` that records the command, and a fake `List` returning scripted snapshots. Each asserts the exit-relevant error, the stdout object, the number of `Open` calls and POSTs, and that content never reaches the log buffer |
| AC-4, AC-12 and the exit-code mapping | Unit tests in `cmd/yasdef-channel-router` for flag parsing |
| AC-7 | Integration test: build the command with `internal/client`, run it with `/bin/sh -c` and a fake `claude` that writes its arguments and environment to a file |
| AC-16 | Integration test: the real binary's `notify` against a real `serve` and a shim driven by the existing fake MCP client (`startShim`, `handshake` in [helpers_test.go](../../test/integration/helpers_test.go)). AC-17 stays unit-only: a real shim always acks, so it can't produce `failed` deterministically |
| AC-25, AC-26, C-1 to C-4 | Manual, real Claude Code, run as an experiment in `review42_experiments` like M7's checks |

Spec updates in the same change as the code:

- [README.md](../README.md): a functional requirement for the client commands, glossary entries ("client command", "visible session"), the scope line for the PoC, and a decision D-n recording the user's choices above.
- [architecture.md](../architecture.md): the `internal/client` package in the component table, code map and dependency rule; a "Start and resume" flow.
- [operations.md](../operations.md): the three subcommands, flags, output and exit codes; macOS's Automation permission for Terminal; `claude agents --json` running in the caller's environment (the same `CLAUDE_CONFIG_DIR` caveat as `serve`); troubleshooting rows for each exit-1 message.
- [channel-shim.md §1.1](../channel-shim.md#11-registering-the-shim-with-a-session): the inline `--mcp-config` form, once C-1 confirms it.
- [quality.md](../quality.md): the tests above.
- AGENTS.md: the layout (`internal/client`), invariant 1's wording, and invariant 8's dependency rule. `.golangci.yml`: the `cmd/` comment.
- [proposals.md](../proposals.md): P-3a links here; background launches and `session stop` move to P-3b.
- No change to [control-api.md](../control-api.md) or [openapi.yaml](../../openapi.yaml): the commands use the existing API.

## Dependencies and open questions

- Builds on [P-2](p-2-session-state.md) (M7, done): `/status` with the session matched by the shim's parent PID, used by `resume`'s verify step.
- No new Go dependency. The UUID check is a compiled regexp.
- Open: C-4 above. It changes wording only; C-1 to C-3 were answered on 2026-11-30.

## Implementation plan

[M8 in the implementation plan](../implementation_plan.md#m8--p-3a-session-lifecycle-commands).
