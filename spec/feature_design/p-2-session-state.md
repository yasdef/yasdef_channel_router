# P-2 — Session state with the channel

**Proposal** · [P-2 in the proposal register](../proposals.md#p-2-report-the-claude-sessions-state-with-the-channel)

**Status:** reviewed by the user on 2026-11-22, planned as [M7](../implementation_plan.md#m7--p-2-session-state-with-the-channel). The user decided the matching rule (parent PID only) and the five design choices listed at the end that day, and approved five clarifications (6 to 10 there) with the implementation plan.

## Product outcome and scope

**Who uses it:** a coordinator that drives Claude Code sessions through the router and has to time its prompts.

**Today:** the coordinator runs `claude agents --json` about once a second and works out which entry is its session. Every coordinator repeats that work, and the matching is easy to get wrong.

**After this change:** the coordinator needs only the channel ID. The router says which state Claude Code reports for the process behind that channel, or why it can't say. It can be read once (`/status`) or followed as a stream (`/events`).

**Use case: push prompt 2 after turn 1 ends.**

1. The coordinator launches a session with channel `reviewer_7c1e`, and the operator confirms the warning.
2. The shim registers and tells the router which process started it.
3. The coordinator opens `GET /v1/channels/reviewer_7c1e/events`. The first event is the current state, for example `busy`.
4. It waits for the first `idle` after a `busy`, the rule today's coordinators use. An `idle` before that doesn't count: in E2c and E2d a new session was `idle` for about a second before its first turn. It then POSTs prompt 2 and waits for `written`, as today.
5. For prompt 2's turn it again waits for `busy`, then `idle`, because the session can still read `idle` just after `written`. A short turn can fall between two samples, so both waits need a timeout.

The router reports state. The caller decides what it means: `idle` doesn't mean the work is done, and a matched session doesn't prove that Claude Code accepted the server as a channel ([Q-2](../README.md#results-m0)).

**Outside this feature:**

| Topic | Where it belongs |
|---|---|
| Launching, resuming and stopping sessions | [P-3a](../proposals.md#p-3a-session-lifecycle-commands). It can resume by the `sessionId` reported here |
| Waiting for sessions | [P-3b](../proposals.md#p-3b-the-coordinators-flow-building-blocks) |
| `serve --detach` and `stop` | [P-4](../proposals.md#p-4-a-detached-mode-for-the-router-serve---detach). It relies on the stream shutdown defined here |
| Running scenarios from a file | [P-5](../proposals.md#p-5-read-and-run-coordinator-scenarios-from-a-file) |
| Background sessions that receive channel events | [P-1](../proposals.md#p-1-ship-the-shim-as-an-approved-plugin-channel-no-development-channels-warning) |
| Sessions without a channel, results, deciding that work is done, holding prompts until idle | Not planned here |

## Observable behavior

### Requirement — match by the shim's parent process

Claude Code starts the shim directly ([channel-shim.md §1.1](../channel-shim.md#11-registering-the-shim-with-a-session)), so the shim's parent is the Claude Code process. The shim reads its parent PID once at startup and sends it as `ppid` in every `hello`, including the one sent on a D-7 retry:

```json
{"type":"hello","channelId":"reviewer_7c1e","pid":51234,"ppid":51200}
```

For `/status` and `/events`, the router finds the entry whose `pid` equals that `ppid` in a current `claude agents --json` snapshot (see "current, shared observations" below). It returns that entry's fields as they are in that snapshot, including its current `sessionId`.

- `pid` is the only matching key. The session ID, name, channel ID, `cwd` and `kind` are not used, and there is no fallback.
- An entry without `pid` is valid and never matches. Background sessions are listed that way while starting or when blocked without a process.
- If the snapshot succeeds and no entry has that PID, the result is `session: null` with `no_matching_session`.

| Scenario | Given | When | Then |
|---|---|---|---|
| **AC-1 Clear, then resume elsewhere** (main acceptance) | Window A (PID `PA`) has channel `a`. Its session is `S1` and has at least one prompt | `/clear` in A, which gives it `S2`. Then `claude --resume S1` in window B (PID `PB`). Read `a` | `session.pid = PA`, `session.sessionId = S2`, `resolvedBy: "pid"`. Never `PB` or `S1`. If B has channel `b`, reading `b` gives `PB` and `S1` |
| AC-2 Resume inside the session | A channel's session is `S1` | `/resume S0` in that window | The same `pid`, with `S0`'s ID and name |
| AC-3 Rename | A matched session | `/rename other` | The same `pid` and `sessionId`, with the new name |
| AC-4 Same name elsewhere | Another process is listed with the channel's session name | Read the channel | Only the entry with the parent's PID is returned |
| AC-5 Parent not listed | The parent PID isn't in a successful snapshot, while a background copy has the same name (run E2d) | Read the channel | `session: null`, `no_matching_session`. The copy is not returned |
| AC-6 Link retry | A registered shim loses its link | It registers again under D-7 | The same `ppid` is sent and the same process is matched |

`no_matching_session` is not evidence that the session exited. In E2d the process was still running when it left the listing.

### Requirement — status carries the session or the reason

Every 200 from `GET /v1/channels/{channelId}/status` gains `session` and `sessionResolution`. The existing fields are unchanged.

```json
{
  "channelId": "reviewer_7c1e",
  "connectedAt": "2026-11-22T09:27:39.103Z",
  "shimPid": 51234,
  "notifications": { "sent": 1, "written": 1, "failed": 0, "lastWrittenAt": "2026-11-22T09:27:44.865Z" },
  "session": {
    "pid": 51200,
    "sessionId": "e4c130d6-0b1a-4c55-9d0e-2f6a8b7c9d10",
    "name": "reviewer_7c1e",
    "kind": "interactive",
    "status": "idle",
    "state": null,
    "waitingFor": null,
    "startedAt": "2026-11-22T09:27:38.876Z"
  },
  "sessionResolution": { "resolvedBy": "pid", "observedAt": "2026-11-22T09:27:48.030Z", "error": null }
}
```

When the session can't be reported, the last two fields are:

```json
{
  "session": null,
  "sessionResolution": { "resolvedBy": "none", "observedAt": "2026-11-22T09:27:49.030Z", "error": "no_matching_session" }
}
```

- A matched `session` always has all eight fields. `pid` is an integer. Any other field the CLI omits is `null`.
- `status`, `state`, `kind` and `waitingFor` are passed through as strings, whether the router knows the value or not.
- `startedAt` is converted from epoch milliseconds to the API's timestamp format. It is the process's start, and `/clear` doesn't change it.
- `observedAt` is when that `claude agents --json` call started, whether it succeeded or failed.
- `resolvedBy` is `pid` with `error: null`, or `none` with an error.

| Scenario | Given | When | Then |
|---|---|---|---|
| AC-7 Typical read | A matched interactive session | GET status | 200 with the existing fields and the two new ones |
| AC-8 Omitted fields | The matched entry has no `status`, as seen just after launch | GET status | `session.status: null`, `error: null`, and all eight fields present |
| AC-9 Unknown values | The entry has a `status` or `state` the router doesn't know | GET status | The string is returned unchanged |
| AC-10 Not connected | No such channel | GET status or events | 404 `channel_not_found` as JSON. The CLI isn't run |
| AC-11 Other operations | Any state | GET `/healthz`, GET `/v1/channels`, or POST a notification | Responses unchanged. None of them runs or waits for the CLI |

### Requirement — a failed lookup says why

A failed lookup is still a 200, because the channel is connected. `session` is `null`, `resolvedBy` is `none`, and the previous session is never substituted.

| `sessionResolution.error` | Condition |
|---|---|
| `no_matching_session` | The call succeeded and no entry has the parent PID |
| `claude_cli_not_found` | The configured executable doesn't exist or isn't on the router's `PATH` |
| `claude_cli_failed` | It couldn't be started for another reason, or didn't complete with exit status 0 |
| `claude_cli_timeout` | It didn't finish within 5 s |
| `unparseable_output` | The output can't be parsed. Every channel then reports it |

These are values inside the response, separate from the API's error codes. There is no `ambiguous_name`.

| Scenario | Given | When | Then |
|---|---|---|---|
| AC-12 Not found | `--claude-bin` names a missing file, or a name not on `PATH` | GET status | `claude_cli_not_found`. The router keeps running |
| AC-13 CLI fails | The CLI exits non-zero, even with JSON on stdout, or can't be executed | GET status | `claude_cli_failed` |
| AC-14 CLI hangs | The CLI runs past 5 s | GET status | `claude_cli_timeout`, at most about 6 s after the call started |
| AC-15 Bad output | The CLI prints broken JSON | GET status | `unparseable_output` |
| AC-16 Empty list | The CLI prints `[]` and exits 0 | GET status | `no_matching_session` |
| AC-17 Failure after success | A session was matched, then the next call fails | Read after that call | `session: null` with the failure. The next success restores the session |
| AC-18 Delivery during a failure | The CLI is hanging or missing | POST a notification | 202, then `written`, as today |

### Requirement — current, shared observations

All reads share one observation source.

- A completed result, success or failure, can be reused for 1 s from its `observedAt`. Otherwise the reader waits for the next call to complete, joining one already running, and takes that result whatever its age.
- A result is usable for a channel only if its call started after that channel registered. A new channel never gets an answer from before it existed.
- At most one call runs at a time, and calls start at least 1 s apart.
- With subscribers, the router keeps polling. With none, it calls only for a waiting `/status`. After a call slower than 1 s, one more call may start before the last reader's cancellation is seen.

| Scenario | Given | When | Then |
|---|---|---|---|
| AC-19 Shared call | Several channels and callers, no reusable result | They read concurrently | One CLI call. All get the same `observedAt`, each with its own match |
| AC-20 Reuse and refresh | A completed result | Read within 1 s, then after it | First the same `observedAt`, then a newer one. Two calls never start less than 1 s apart |
| AC-21 New channel | A result, or a running call, started before the channel registered | Read the new channel | It waits for a call started after registration |
| AC-22 Polling stops | The only subscriber disconnects and no status read is waiting | More than 1 s passes | No further calls start, except one that may start at once after a call slower than 1 s. A call already running may finish |
| AC-23 Disconnect while waiting | Status or events is waiting for a result | The channel disconnects | 404 `channel_not_found` |

`/status` can now wait. It normally takes up to one CLI call (0.1–0.5 s observed), plus up to 1 s of spacing for a new channel. With a hanging CLI it can take about 6 s, or about 12 s for a channel that registered during that call.

### Requirement — subscribe to changes

`GET /v1/channels/{channelId}/events` (`subscribeToEventsByChannelId`) returns 200 with `Content-Type: text/event-stream` and `Cache-Control: no-cache`. The response starts once the first usable observation exists, so an error before that is an ordinary JSON error.

Each event is one `data` line followed by a blank line, with no event name and no ID:

```text
data: {"session":{"pid":51200,"sessionId":"e4c130d6-0b1a-4c55-9d0e-2f6a8b7c9d10","name":"reviewer_7c1e","kind":"interactive","status":"busy","state":null,"waitingFor":null,"startedAt":"2026-11-22T09:27:38.876Z"},"sessionResolution":{"resolvedBy":"pid","observedAt":"2026-11-22T09:27:45.011Z","error":null}}

```

- The first event is the current observation.
- A later event is sent when any `session` field, `resolvedBy` or `error` differs from the last event on that stream. A newer `observedAt` alone sends nothing.
- Changes between two samples can go unseen.
- Nothing is sent while nothing changes, and there is no heartbeat, so a client must not put a read timeout on the stream.
- Nothing is replayed, and `Last-Event-ID` is ignored.
- The stream ends, with no final event, when the channel disconnects or the router stops. The caller reconnects and gets the current observation, a 404, or a refused connection if the router stopped.

| Scenario | Given | When | Then |
|---|---|---|---|
| AC-24 First event | A connected channel | Subscribe | One event with the fields `/status` would report from the same observation |
| AC-25 Change | An open stream | `busy` becomes `idle`, or `/clear` changes the `sessionId` | One event for each observed change |
| AC-26 No change | An open stream | Several polls find the same values | No events |
| AC-27 Failure and recovery | An open stream with a matched session | A call fails, then one succeeds | An event with the error, then one with the session |
| AC-28 Reconnect | Several changes happened while the client was away | Subscribe again | The current observation first, with no replay |
| AC-29 Channel ends | An open stream | The shim disconnects, then the same ID registers again | The old stream ends and never shows the new registration. A new subscription does |
| AC-30 Shutdown with subscribers | Open streams | SIGINT or SIGTERM | `serve` finishes within its 5 s limit, removes the socket and exits 0 |
| AC-31 Shutdown while waiting | A request is waiting for its first observation | The router stops | The connection closes without a response. No lookup result is made up |
| AC-32 Web-page guard | A non-loopback `Host` | GET events | 403 `forbidden_host`. The CLI isn't run |
| AC-33 No session details in logs | A CLI entry's name and the CLI's stderr each carry a marker | Run at debug level | Neither marker appears in the router's log |

### Configuration

`serve --claude-bin <path or name>` defaults to `claude`. An empty value exits 2. A missing executable doesn't prevent startup, because delivery doesn't need it; lookups report `claude_cli_not_found`.

The router must see the same Claude Code configuration (`CLAUDE_CONFIG_DIR`) as the sessions it serves. With another one, the listing doesn't contain them and the result is `no_matching_session`.

## Technical design and alternatives

### The path through the system

```text
Claude Code (pid P) ──spawns──▶ shim: ppid = os.Getppid() = P
shim ── hello{channelId:X, pid, ppid:P} ──▶ router: channel X keeps P until disconnect

coordinator ── GET X/status or X/events ──▶ router
router: look up X (404 if absent)
router ── subscribe ──▶ internal/session resolver
                          one goroutine, at most one call per second:
                          claude agents --json ──▶ snapshot{observedAt, entries | error}
router: the first snapshot newer than X's registration ──▶ the entry with pid == P
status: unsubscribe and reply
events: send it, then send whenever the match for P changes
```

### Changes by package

| Place | Change |
|---|---|
| [link/frame.go](../../internal/link/frame.go) | `Hello` gains `PPID`, as `ppid` |
| [shim/server.go](../../internal/shim/server.go), [shim/client.go](../../internal/shim/client.go) | Read `os.Getppid()` once in `Run` and send it in every `hello` |
| `internal/session` (new) | Run and parse the CLI, hold the latest snapshot, schedule calls, publish to subscriptions, find an entry by PID. It knows nothing about channels or HTTP |
| [router/registry.go](../../internal/router/registry.go), [router/link.go](../../internal/router/link.go) | A channel keeps its `ppid` and has a `done` signal, closed on every path that removes it, including a failed `ok` write. The registration log line gains `shim_ppid` |
| [router/router.go](../../internal/router/router.go) | Takes the observation source through a small interface, so router tests never run the real `claude` |
| [router/api.go](../../internal/router/api.go) | The two status fields and the events handler, sharing one function from snapshot and PID to the response fields |
| [router/http.go](../../internal/router/http.go) | The new route. `statusRecorder` gains `Unwrap`, without which streaming can't flush |
| [cmd serve.go](../../cmd/yasdef-channel-router/serve.go) | `--claude-bin`. Create the resolver, run it under the API's context and wait for it on shutdown |

### State and ownership

| State | Owner | Lifetime |
|---|---|---|
| Parent PID | The channel record | One registration |
| Latest snapshot and the time of the last call | Resolver | Until router restart (D-5) |
| Subscription: one slot holding the newest snapshot usable for that channel | Resolver. The handler cancels it | One request |
| Last event sent | Events handler | One stream |

No session identity is stored. Each answer is computed from a snapshot and the parent PID, which is why `/clear` and `/resume` need no special handling.

### Resolver

- One goroutine, started and joined by `serve`. It waits until there is a subscription and 1 s has passed since the last start, makes one call and publishes the result.
- `/status` is a short subscription: it takes the first usable snapshot and cancels. One mechanism therefore covers caching, joining a running call and polling.
- A caller that gives up cancels only its subscription. The call belongs to the resolver.
- A subscription passes the channel's registration time, so the resolver alone applies the reuse and freshness rules. It still knows nothing about channels.
- The command is `<claude-bin> agents --json` without a shell, in its own process group, with stdin closed and the router's environment. The timeout is 5 s, plus a 1 s `exec.Cmd.WaitDelay`, so one stuck call can't freeze status for every channel.
- Failures are logged by reason, with the exit status if the CLI exited, when the reason changes. The CLI's output, stderr and session names are never logged.
- The interval, timeout and wait delay are parameters for tests. They aren't flags.

### Streaming and shutdown

- The resolver stores the latest snapshot and replaces the value in each subscription's slot without blocking, so there are no queues and one stream never delays another.
- On shutdown, the API context stops the resolver. It closes every subscription at once, returns a closed one to a late subscriber and doesn't publish the cancelled call, so handlers return before `http.Server.Shutdown` reaches its 5 s limit. `Shutdown` doesn't end active streams by itself: without this, it times out and `serve` exits 1.
- A handler still waiting for its first snapshot at shutdown aborts with `http.ErrAbortHandler`, which the existing recovery passes through. This avoids a new API error code. A handler whose client left does the same. The request is still logged, with status 0 for no response.

### Main choice: parent PID

| Option | Advantage | Why it was or wasn't chosen |
|---|---|---|
| **Parent PID (chosen)** | One input that Claude Code can't make stale while the shim runs | Follows the process through clear, rename and resume. It depends on Claude Code starting the shim directly, as it does today |
| Startup session ID, then name | Doesn't depend on the process tree | The ID stays with the shim after `/clear` and can point at another window. A name can point at a background copy or at another session |
| ID or name, checked by PID | No wrong match | More inputs, and it loses the session after `/resume` inside it |

Other alternatives:

- **Each coordinator keeps polling the CLI.** No router work, but repeated calls and repeated matching, which is the problem P-2 solves.
- **Always poll in the background.** A faster `/status`, but a subprocess every second with nobody reading.
- **One CLI call per request.** Simpler, but its cost grows with callers and `/status` and `/events` could disagree.
- **`singleflight` from `golang.org/x/sync`.** It would be a new dependency and covers only the joining of calls.

### Complexity and invariants

The added complexity is one goroutine, one subprocess and long-lived HTTP responses. The invariants in [AGENTS.md](../../AGENTS.md) are affected as follows:

| Invariant | Effect |
|---|---|
| 1 stdout | None. The shim only reads its parent PID |
| 2 Delivery | None. Notify never touches the resolver |
| 3 Report only what was observed | Values are passed through with their observation time. A failed call never reuses the last success |
| 4 Local only | The `Host` check covers the new route, and no CORS headers are sent. A web page that knows a channel ID can still cause blind GETs, which run the fixed listing command at most once a second |
| 5 Shim failure rules | None |
| 6 Limits | Unchanged. The call interval and CLI timeout bound the new subprocess work |
| 7 Contract | Additive. A client that validates `ChannelStatus` strictly must update its schema |
| 8 Package boundary | The router imports `internal/session`. The shim doesn't |

The resolver's mutex is never held during the subprocess, an HTTP write, or while taking the link or registry lock, so the existing lock order is unchanged.

## Verification and spec updates

### Evidence gathered for this design

Probes on 2026-11-22 used Claude Code 2.1.330 on macOS, with a throwaway configuration, a probe MCP server in place of the shim, no development-channels flag and no model calls.

| Observation | Result |
|---|---|
| Parent PID of a stdio MCP server, against the listed `pid` | Equal for fresh, `--resume`, `--continue` and `--fork-session` interactive sessions |
| `/clear` | Same process and server. The listed `sessionId` changes; the server's `CLAUDE_CODE_SESSION_ID` doesn't |
| `/resume <id>` inside a session | Same process and server. The listed ID and name both change |
| `/rename` | Only the listed name changes |
| `/mcp reconnect` | A new server process with the same parent |
| AC-1, run twice | The parent PID selected A and `S2`. A's startup ID selected B |
| Two live sessions asking for one name | Claude Code renamed the second |
| Listing scope | Every workspace, within one configuration directory |
| Side effects of repeated `claude agents --json` | The first call in an empty configuration directory creates `.claude.json` and a backup. Repeated calls wrote nothing there. Measured with no live session, and with the auto-updater and nonessential traffic off |

The real shim's parent PID also matched in `review42_experiments` runs E2c and E2d (Claude Code 2.1.323 and 2.1.325, interactive, with the flag). AC-5 comes from E2d's recorded listing; it wasn't reproduced.

### How each scenario is checked

Unit tests inject snapshots or a command runner and never start a process. Integration tests always pass a fake `claude` through `--claude-bin` and never use the real `~/.claude`.

| Scenarios | Unit | Integration | Real Claude Code |
|---|---|---|---|
| AC-1 | Router: two PIDs and changed IDs | Two shims under two fake parent processes, with the fake listing changed as in AC-1 | Check R-1 |
| AC-2, AC-3 | Router: changed fields on one PID | — | Check R-2 |
| AC-4, AC-5 | Router: same-name entries, parent absent | — | AC-5 belongs to check B-2 |
| AC-6 | Link: round trip with `ppid`. Shim: the retry's `hello`. Router: stores it and matches after registering again | — | — |
| AC-7 to AC-9 | Session: parsing. Router: exact JSON | Main path with a fake listing | Check R-1 |
| AC-10, AC-11 | Router: the source's call count stays zero | — | — |
| AC-12 to AC-14 | Session: error classification | CLI against a missing file, a failing script and a hanging executable, with short timeouts | — |
| AC-15 to AC-17 | Session and router: broken JSON, an empty list, a failure after a success | — | — |
| AC-18 | Router: POST while the source blocks | POST while the fake CLI hangs | — |
| AC-19 to AC-22 | Session: a counting runner with millisecond intervals. Router: the time it subscribes with, and cancellation | — | — |
| AC-23 | Router: remove the channel during the wait | — | — |
| AC-24 to AC-28 | Router: parse the event stream | One stream through change, failure and recovery | Check R-2 |
| AC-29 | Router: disconnect and register again | — | — |
| AC-30 | Router: open stream | SIGTERM with a stream | — |
| AC-31 | Router: waiting handler | — | — |
| AC-32 | Router: guard table | — | — |
| AC-33 | — | Markers searched in debug logs | — |

Manual checks with the real shim and the development flag. They run as experiment E5 in `review42_experiments`, outside M7:

- **R-1, main acceptance.** Launch A with a channel and send one prompt. Record `S1` from `/status`, run `/clear`, and record `S2`. Run `claude --resume S1` in B. `/status` for A's channel must show A's PID and `S2`, agreeing with `claude agents --json`.
- **R-2, transitions.** Keep `curl -N` on `/events` through a turn, a permission prompt, `/rename` and `/resume`. Each state that lasts over 2 s appears as an event with Claude Code's values.

### Spec and contract edits at implementation

| Document | Edit |
|---|---|
| [README.md](../README.md) | FR-3, a new FR for the subscription, a decision for parent-PID matching (next free number, currently D-14), glossary, the two out-of-scope items (session status; SSE, leaving the metrics endpoint out), and the Claude Code version verified under NFR-3 |
| [control-api.md](../control-api.md) and [openapi.yaml](../../openapi.yaml) | In the same change: both status fields, the resolution errors, latency, the events operation, and the wording that says there are five operations |
| [channel-shim.md](../channel-shim.md) | §2: `ppid` in `hello` |
| [architecture.md](../architecture.md) | Resolver component, registration, observation flow, shutdown, concurrency, limits, code map and package layout |
| [operations.md](../operations.md) | `--claude-bin`, the configuration directory, logging, and troubleshooting for each resolution error |
| [quality.md](../quality.md) | The tests and manual checks above |
| [AGENTS.md](../../AGENTS.md) | `internal/session` in the layout |

## Dependencies and open questions

P-2 needs no other design first and no new Go dependency. P-3b's waits and P-4's shutdown acceptance build on it.

### Settled

| Question from the proposal | Answer, 2026-11-22 |
|---|---|
| Which value identifies the session, given that the shim's ID may differ from the listing's? | The parent PID, matched to `pid`. The current `sessionId` is output only |
| How does the session name reach the shim? | It doesn't need to. The name fallback and `ambiguous_name` are dropped |
| Which field matches a background entry's short `id`? | Not needed for matching. The router uses `pid` and returns the full `sessionId` |

### Unverified, with a separate check

**`--bg` is unverified.** No support is claimed for it. The daemon probe wasn't run and is left for a separate check, because it starts and then has to stop Claude Code's background service.

| Check | What to observe | Effect on the design |
|---|---|---|
| **B-1 `--bg`**, fresh and resumed | Compare the shim's parent PID (`ps -o ppid= -p <shimPid>`) with the background entry's `pid`, then read `/status`. No channel delivery is needed for this | Equal: record background resolution as verified. Not listed: document `no_matching_session` as a limitation. Equal to another session's `pid`: stop and revisit the decision |
| **B-2 Agents view (`←`)**, which also starts the service | Press `←` in a channel session, then return to it | The expected result is `no_matching_session` while the process is unlisted, then a match if it is listed again. Record what happens |
| **L-1 Linux** | Run R-1 | The same expectation. A difference limits the documented support |

### Choices decided in review

These weren't in the proposal, or change it:

1. **Bad output fails as a whole (decided in review, 2026-11-22).** If the output can't be parsed, every channel reports `unparseable_output`. There are no special cases and no per-entry recovery.
2. **`/status` waits for an observation (decided in review, 2026-11-22).** The caller gets the state in one call. There is no "not observed yet" reason.
3. **A stream ends silently (decided in review, 2026-11-22).** The reason becomes visible on reconnect: an observation, a 404 or a refused connection. There is no closing event.
4. **No slow-reader limits (decided in review, 2026-11-22).** There is no queue and no write deadline. The busiest recorded session made 20 status changes in a run, and a connection nobody reads holds about 1,650 events before a write blocks. A reader stuck beyond that holds only its own stream, and would make shutdown take 5 s and exit 1.
5. **Shutdown closes waiting requests without a response (decided in review, 2026-11-22).** There is no 503 code. A unit test covers it.

Clarifications, approved by the user with the implementation plan on 2026-11-22:

6. **An entry without `pid` is valid.** It never matches. Choice 1 still applies to output that can't be parsed. Without this, one blocked background session would make every channel report `unparseable_output`.
7. **The 1 s limit applies when a reader arrives.** A waiting reader takes the next usable result whatever its age. Without this, a call slower than 1 s would never answer anyone.
8. **A cancelled call isn't published.** A subscription after the resolver stopped is closed. Shutdown then can't invent a failure or wait for a reader nobody will release. The CLI runs in its own process group, so a Ctrl-C in the router's terminal reaches only the router.
9. **A request dropped without a response is logged with status 0.**
10. **The worst-case wait of `/status` is documented.** `GET /v1/channels` is the fast check that a channel is connected.

## Implementation plan

[M7 — P-2: session state with the channel](../implementation_plan.md#m7--p-2-session-state-with-the-channel) holds the tasks and exit criteria.
