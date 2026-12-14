# Implementation plan — yasdef_channel_router

Milestones M0–M6 cover the [v0.2 MVP](README.md), its
[HTTP contract](../openapi.yaml) and its first consumer. Milestone 0
checked the assumptions about Claude Code before implementation began.
Later milestones draw on the designs for individual proposals.

## How to use this plan

- Once a feature design is agreed, add its implementation and verification
  tasks here in dependency order. Link the milestone to the design, add any
  new milestone to the table below, and use the design's acceptance scenarios
  to define the exit criteria.
- Work on the first unchecked task of the current milestone. Tick its checkbox
  in the same change that completes it.
- A milestone is done when its exit criteria hold. Each milestone ends with
  `make all` green (from milestone 4 on, `make ci`) and a commit by the user.
- If reality differs from the spec, update the spec in the same change
  (AGENTS.md). Milestone 0 exists to find such differences early.
- Dependencies are added only where a task says so: the MCP Go SDK in M0,
  testify in M1. Both are approved by the spec (D-4, D-9).

| # | Milestone | Depends on |
|---|---|---|
| M0 | Spike against real Claude Code | — |
| M1 | `internal/link` | — |
| M2 | `internal/router` | M1 |
| M3 | `internal/shim` (grown from the spike) | M0, M1 |
| M4 | `cmd` wiring and integration tests | M2, M3 |
| M5 | Manual end-to-end check, `v0.1.0` | M4 |
| M6 | E1b coordinator (in `review42_experiments`) | M5 |
| M7 | [P-2: session state with the channel](#m7--p-2-session-state-with-the-channel) | M5 |
| M8 | [P-3a: session lifecycle commands](#m8--p-3a-session-lifecycle-commands) | M7 |

M2 and M3 can be done in either order.

## Findings to carry into the work

- **F-1 — SDK version and MCP protocol `2026-07-28`** (checked and decided
  2026-10-04). The MCP Go SDK v1.8.0 supports `2026-07-28` and treats it as
  its latest version; Claude Code doesn't register a channel server that
  negotiates that revision. v1.8.0 offers
  `ServerOptions.SupportedProtocolVersions` to narrow what the server
  negotiates; v1.6.0 has no such option, and its latest version is a draft
  (`2026-06-30`). **Decision (spec D-4):** v1.8.0, with
  `SupportedProtocolVersions` set to `2025-11-25`, `2025-06-18`, `2025-03-26`,
  and `2024-11-05`. **Confirmed in M0** on Claude Code 2.1.289 (E-4, E-4b;
  see "Results (M0)" in README.md).
- **F-2 — Unix socket paths on macOS** are limited to about 104 bytes.
  `t.TempDir()` paths under `/var/folders/…` often exceed that, and binding
  then fails. Tests that create sockets use a short directory from
  `os.MkdirTemp("/tmp", "ycr-")`, removed in `t.Cleanup`.
- **F-3 — Discovering the port in tests.** With `--listen 127.0.0.1:0` the OS
  picks the port. The router logs the actual address in its `router started`
  line (attribute `listen`), and integration tests read it from there.

---

## M0 — Spike against real Claude Code

Goal: prove the shim's Claude Code side end to end and answer the open
questions. The spike code is **kept**: its MCP part becomes the start of
`internal/shim` and is cleaned up in M3.

### Notes for the session that runs M0

M0 starts in a fresh session. Read these first.

**Context**
- Read `AGENTS.md`, `spec/README.md` (decisions D-4, D-7, D-10; questions
  Q-1 to Q-3), and `spec/channel-shim.md` §1 before writing code.
- State when these notes were written: commit `e67dff9` on `main`. Tooling is
  in place; there is no Go code yet. There is no remote; the work is local
  (D-10).

**Git**
- Work on a branch, for example `m0-spike`. Never merge into `main`: only the
  user merges (AGENTS.md).
- The user commits, so propose commit points rather than committing
  unasked.

**Toolchain**
- Inside the repo, `go` switches to go1.26.8 by itself; the machine's default
  Go is 1.23.3.
- `bin/` is ignored by git. If `bin/tools/golangci-lint` is missing, run
  `make tools` (about 30 s).
- For M0, build the binary with
  `go build -o bin/yasdef-channel-router ./cmd/yasdef-channel-router`.
  `make build` works too, once `cmd/` exists.

**Division of labour**
The agent can't operate an interactive Claude Code window.
- The agent writes and builds the spike, prepares the scratch directory and
  the exact commands, and afterwards reads the traffic logs.
- The user runs each `claude` command in a separate terminal and reports what
  they saw.
- At the start, ask the user to run `claude --version`. The spec targets
  2.1.287; if the version differs, record the actual one with the results.

**Scratch directory:** `/tmp/yasdef-spike`, outside the repo. Nothing in it is
committed. One MCP config and one traffic log per experiment
(`mcp-e1.json`, `traffic-e1.log`, …). The first launch there shows Claude
Code's workspace-trust dialog; accept it.

**MCP config template** (absolute paths; the `YASDEF_SPIKE_*` variables drive
the spike trigger and traffic log):
```json
{"mcpServers": {"yasdef_channel": {
  "command": "/path/to/yasdef_channel_router/bin/yasdef-channel-router",
  "args": ["channel"],
  "env": {"YASDEF_CHANNEL_ID": "spike_e1",
          "YASDEF_SPIKE_DELAY": "15s",
          "YASDEF_SPIKE_CONTENT": "Reply with the single word pong.",
          "YASDEF_SPIKE_LOG": "/tmp/yasdef-spike/traffic-e1.log"}}}}
```

**Launch command template** (E-1, E-2). For E-3, drop the
`--dangerously-load-development-channels` flag:
```sh
cd /tmp/yasdef-spike
claude --name spike_e1 --mcp-config /tmp/yasdef-spike/mcp-e1.json \
  --dangerously-load-development-channels server:yasdef_channel -- "Say hi"
```

**What the user reports for each experiment:**
1. The startup notice, including any warning lines under it.
2. Which dialogs appeared: the full-screen development-channels warning
   (choose **I am using this for local development**), and any MCP consent
   dialog.
3. Whether "Say hi" was submitted.
4. Whether a `← yasdef_channel: …` line appeared after the delay, and whether
   Claude answered "pong" without being prompted.
5. What `/mcp` shows for `yasdef_channel`.

**Experiment-specific setup**
- E-5: use `YASDEF_SPIKE_CONTENT_FILE` with a 60 KiB file generated in the
  scratch directory.
- E-6: set `YASDEF_SPIKE_DELAY` to about `20s` and give a first prompt that
  keeps Claude busy longer without tools, for example a long essay (a tool
  call may stop for permission, which leaves the session waiting, not busy).
- E-7: write `-p` output to a file in the scratch directory
  (`out-e7a.jsonl`, `out-e7b.jsonl`) so it can be read afterwards. E-7b feeds
  stdin from a pipe, so no terminal is attached, as with a real harness.

**If something fails:** check `/mcp`, then rerun with `claude --debug …` and
read `~/.claude/debug/<session-id>.txt`. If the server doesn't load from
`--mcp-config`, use a project `.mcp.json` in the scratch directory (the
fallback task below).

**Allowed shortcuts in M0**
- No unit tests yet; they start in M3. But `make all` must be green, because
  the code is kept.
- Mark spike-only code (the trigger and the traffic log) with a `// spike:`
  comment so M3 can remove it cleanly.

**Recording results**
- Add a "Results (M0)" note under the open-questions table in
  `spec/README.md`. Give each answer with its date and Claude Code version,
  and record the protocol version proposed and the one negotiated (E-4).
- Tick the tasks below as they're done.
- Stop and consult the user if E-2 or E-4 contradict D-4.

### Tasks

- [x] Add `github.com/modelcontextprotocol/go-sdk` v1.8.0 (D-4, F-1).
- [x] `cmd/yasdef-channel-router/main.go`: minimal dispatch with only the
      `channel` subcommand. `serve` and `version` come in M4.
- [x] `internal/shim`: an MCP server over stdio with `serverInfo.name`
      `yasdef_channel`, the capability `experimental["claude/channel"]`, the
      `instructions` text from channel-shim.md §1.3, and
      `SupportedProtocolVersions` as in F-1.
- [x] Transport wrapper around `StdioTransport` that keeps the
      `mcp.Connection`, plus `emit(ctx, content)`. `emit` writes a
      `jsonrpc.Request` with no ID: method `notifications/claude/channel`,
      params `{"content": …}`.
- [x] Temporary spike trigger, removed in M3: after `notifications/initialized`,
      wait `YASDEF_SPIKE_DELAY` (for example `15s`), then emit
      `YASDEF_SPIKE_CONTENT`, or the contents of the file named by
      `YASDEF_SPIKE_CONTENT_FILE` (for E-5's large content).
- [x] Traffic log for the spike: wrap the transport in `mcp.LoggingTransport`
      and write to the file named by `YASDEF_SPIKE_LOG`. It records the
      `initialize` request (protocol version, client info) and everything else
      Claude Code sends. **This is the only allowed exception to "content is
      never logged" (operations.md):** the log records full messages, so it
      lives in the scratch directory outside the repo, is used only with
      made-up prompts, and is removed in M3.
- [x] Run the experiments in `/tmp/yasdef-spike` with the user, as described
      in the notes above (templates, what to report). Record each result:
  - [x] **E-1 (Q-1):** launch with
        `claude --name spike_<n> --mcp-config <file> --dangerously-load-development-channels server:yasdef_channel -- "Say hi"`.
        Does the startup notice name `server:yasdef_channel`? Does a consent
        dialog appear? Is the prompt after `--` submitted?
  - [x] **E-2 (D-4):** with the session idle, the timer fires. Does
        `← yasdef_channel: …` appear, and does the session start a turn by
        itself?
  - [x] **E-3 (Q-2):** launch without the development-channels flag, so it's a
        plain MCP server. Is the event dropped? Does anything in the traffic
        log differ from E-1?
  - [x] **E-4:** which protocol version Claude Code proposes in `initialize`,
        and which one gets negotiated (from the traffic log).
  - [x] **E-4b (D-4, added during M0):** the same launch as E-1, with
        `YASDEF_SPIKE_ALL_VERSIONS=1`, which lifts the
        `SupportedProtocolVersions` restriction. Which version gets
        negotiated, and is the event dropped? This tests F-1 on the Claude
        Code version in use, rather than taking it on trust. `2026-07-28`
        has no `initialize`/`initialized` handshake, so in this mode the
        trigger's delay starts at process start.
  - [x] **E-5 (Q-3, optional):** about 60 KiB of content. Does it arrive
        intact?
  - [x] **E-6 (optional):** make the timer fire while the session is busy.
        Is the event delivered on the next turn? Run with a 20 s delay, not
        5 s, because the timer can start while the development-channels
        warning is still open.
  - [x] **E-7 (optional, added during M0): headless `-p` mode.** Can an
        external harness push into a session that runs with `claude -p`?
        The spike binary is used unchanged.
    - [x] **E-7a:** `claude -p … --dangerously-load-development-channels
          server:yasdef_channel` from a terminal, `--output-format
          stream-json --verbose`, a long first prompt, and a 5 s delay. What
          does the development-channels confirmation do in `-p` mode? Is the
          event, written during the turn, processed before the process exits,
          or lost?
    - [x] **E-7b:** `claude -p --input-format stream-json --output-format
          stream-json --verbose`, with stdin held open by the caller rather
          than a terminal, the first prompt "Say hi", and a 20 s delay. Does
          the channel load without a terminal, and does an idle headless
          session start a turn on the event?
  - [ ] Fallback, only if E-1 fails to load the server: a project `.mcp.json`
        in the scratch directory. Not needed: E-1 loaded the server.
- [x] Record the answers in `spec/README.md`: Q-1 to Q-3, plus the protocol
      version Claude Code proposes and the one negotiated (E-4). Update the
      launch recipe in channel-shim.md if E-1 required changes. If E-4 shows
      the restricted versions don't work with Claude Code, stop and revisit
      D-4 with the user.

**Exit:** Q-1 and Q-2 answered, D-4 confirmed by E-2 and E-4, and the spec
updated. `make all` green (lint clean); unit tests come in M3.

## M1 — `internal/link`

- [x] Add `github.com/stretchr/testify`.
- [x] Frame types `hello{channelId, pid}`, `ok`, `error{code, message}`,
      `notify{id, content}`, `ack{id, error?}`, distinguished by a `type` field.
      Error-code constants `channel_id_in_use` and `invalid_channel_id`.
- [x] `ValidChannelID`, the shared check for `^[A-Za-z0-9_-]{1,128}$`.
- [x] An encoder that writes one JSON object per line, and a decoder that
      enforces the 1 MiB line limit. Sentinel errors for an oversized frame,
      malformed JSON, and an unknown type.
- [x] Tests: a round trip per frame type, oversized frame, malformed JSON,
      unknown type, channel-ID validation.
- [x] `FuzzDecodeFrame` with a seed corpus in `testdata/fuzz/`.

**Exit:** `make all` green.

## M2 — `internal/router`

- [x] **Registry:** a map from channel ID to connection, behind an RWMutex.
      `Register` returns a sentinel for `channel_id_in_use`.
      `Remove(id, conn)` deletes only if the ID still maps to that connection.
      `List` returns channels oldest first. Each entry holds `connectedAt`,
      `shimPid`, and the counters `sent`, `written`, `failed`,
      `lastWrittenAt`.
- [x] **Notification records:** IDs of 16 random bytes in hex from
      `crypto/rand`; states `sent`, then `written` or
      `failed{shim_error|channel_lost|timeout}`. The first terminal state
      wins, and a late ack is logged at debug level and ignored. A
      `time.AfterFunc` timer (the ack timeout is a parameter), armed once
      the frame is written, is stopped on the terminal state. At most 1000
      records, the oldest evicted first. Records outlive their channel.
- [x] **Link connection:** frame writes serialized by a mutex. One reader
      goroutine per connection that applies acks. When the connection
      closes, that goroutine is the single cleanup path: remove the ID only
      if it still maps to this connection, close, then fail the channel's
      records still in `sent` with `channel_lost` (closing first makes a
      racing notify write fail, so its record is `channel_lost` too).
- [x] **Listener:** create the socket directory with mode 0700, remove a stale
      socket file (one nothing listens on), bind, and set mode 0600. For
      each connection: read `hello`, validate the ID, then register and
      reply `ok`, or reply `error` and close. Whichever side detects a
      broken link closes the socket (architecture.md, Disconnect).
      **`ok` must be the first frame on the connection:** registration holds
      the connection's write lock from the registry insert until `ok` is
      written, and notify handlers take the same lock, so a POST arriving
      during registration waits. If writing `ok` fails, remove the
      registration and close. Lock order is the connection lock, then the
      registry lock, never the reverse (architecture.md, Registration).
- [x] **HTTP API** for the five operations in control-api.md:
  - Guards: the `Host` check on every request (403), `application/json` on
    POST (415), `MaxBytesReader` of 64 KiB (413).
  - Strict JSON decoding, and the error envelope built from one code table.
  - `ReadHeaderTimeout` of 5 s, and panic recovery into a 500 `internal`.
- [x] **Notify handler order:** create the record, then write the frame under
      the connection lock. On a write error, mark the record
      `failed{channel_lost}`, close the connection, and return 502. Otherwise
      return 202. Every link write has a deadline of the ack timeout, so a
      shim that stopped reading can't block a POST forever (added in M2
      review).
- [x] Logging as in operations.md. Content is never logged; only
      `content_bytes`.
- [x] Unit tests for everything listed for `router` in quality.md, using
      `httptest` and real Unix sockets in short temporary directories (F-2):
  - every endpoint and error code;
  - the guards;
  - every transition of the notification lifecycle, plus the late ack;
  - the record cap;
  - duplicate rejection, re-registering after a close, and a stale cleanup
    not removing a newer registration;
  - a POST during registration, made deterministic by an unexported test
    hook that pauses between the registry insert and the `ok` write: the
    shim side must read `ok`, then `notify`;
  - removing a channel on disconnect.

**Exit:** `make all` green; `make cover` shows `internal/router` at 80 % or
more.

## M3 — `internal/shim` (grown from the spike)

- [x] Remove the spike trigger, the `YASDEF_SPIKE_*` variables (including
      `YASDEF_SPIKE_CONTENT_FILE` and `YASDEF_SPIKE_ALL_VERSIONS`), and `mcp.LoggingTransport` completely. Search for
      `// spike:` markers. That transport logs whole messages,
      including notification content, which would also land in Claude Code's
      debug log, because Claude Code stores an MCP server's stderr there.
      Debug logging comes from our own code and may record JSON-RPC method
      names, the negotiated protocol version, client info, and
      `content_bytes`. Never `params.content`.
- [x] Configuration from the environment: the channel ID from
      `YASDEF_CHANNEL_ID`, validated (invalid means exit 2), and the socket
      from `YASDEF_ROUTER_SOCKET`, else the default path.
- [x] Link client: after `notifications/initialized`, dial the socket, send
      `hello`, and wait for `ok` or `error`. Any other first frame is a
      protocol error: close and apply D-7. For each `notify`, emit the
      notification, then send `ack`, or `ack{error}` if writing failed.
- [x] Retry rule D-7, with an injected dialer and delay: one retry per
      incident, where an `error` frame counts as a failure. Exit 1 when the
      retry fails; a successful retry resets the rule.
- [x] Lifecycle: stdin EOF, SIGTERM, or SIGINT closes the link and exits 0.
      Signals are handled in `cmd`; the shim exposes `Run(ctx)` and an
      exit-status mapping.
- [x] Unit tests for everything listed for `shim` in quality.md, using
      `mcp.IOTransport` over pipes, so the tests read the exact bytes on the
      server's stdout (`NewInMemoryTransports` hands back decoded messages):
  - the `initialize` result (capability, `instructions`);
  - the exact bytes of `notifications/claude/channel`;
  - a client asking for `2026-07-28` never gets it;
  - a `logging/setLevel` carrying a marker never puts the marker in the
    logs (SDK lines below `warn` are dropped);
  - the retry rule;
  - exit codes 0, 1, and 2.

**Exit:** `make all` green.

## M4 — `cmd` wiring and integration tests

- [x] `main`: the subcommands `serve`, `channel`, and `version`, with the
      settings from operations.md (`serve` flags, `channel` environment); exit codes 0, 1,
      and 2; `slog` to stderr (JSON or text); `version` and `commit` set
      through `-ldflags`. `version` prints the version, commit, and Go
      version.
- [x] `serve` startup:
  - check that `--listen` is a loopback address;
  - bind TCP first (exit 1 if the port is taken);
  - bind the socket;
  - log `router started` with the actual `listen` address (F-3).
- [x] `serve` shutdown: `http.Server.Shutdown` with a 5 s limit, close the
      listener and the links, remove the socket file, exit 0.
- [x] `test/integration` (build tag `integration`):
  - a `TestMain` that builds the binary once into a short temporary directory;
  - helpers that start `serve` with `--listen 127.0.0.1:0` and a short socket
    path;
  - a fake MCP client speaking raw JSON-RPC over the shim's stdin and stdout.
- [x] The four scenarios in quality.md: the main path, disconnect, router
      starting late (plus the variant where it never starts), and duplicate
      ID. The main path runs both processes at `--log-level debug` and checks
      that a unique marker in the content never appears in either process's
      stderr.

**Exit:** `make ci` green: lint, race, coverage ≥ 80 %, integration tests,
govulncheck, build.

## M5 — Manual end-to-end check and `v0.1.0`

- [x] `make build`, then the manual smoke test in quality.md against Claude
      Code 2.1.287. Use `--name smoke_<uuid>` and a prompt after `--`, as in
      E1b. Ran on 2.1.318.
- [x] Record the results in `spec/README.md`, and fix the spec wherever
      reality differs. Include the startup notice's lines: whether
      `no MCP server configured with that name` shows up in a normal run
      decides what preflight step 5 in operations.md tells operators.
- [x] Update the README status line: code present, MVP.
- [x] Tag the release `v0.1.0`.

**Exit:** the smoke test passed and its results are recorded.

## M6 — E1b coordinator (in `review42_experiments`)

This milestone lives in the other repo and follows its `TODO.md` (E1b steps 0
to 4). It's listed here so the router work is seen through to its first
consumer.

- [x] Preflight: `GET /healthz` succeeds and the router binary exists.
- [x] A per-run `implementer_<uuid>` name, `runs/<run-id>/mcp_config.json`,
      and launching session 1 with the development-channels flag and the
      prompt after `--`.
- [x] Poll `claude agents --json`: trigger on the first `busy` → `idle`, treat
      `waiting` as not idle, apply a timeout, and write `timeline.log`.
- [x] Check the channel's status (200), POST prompt 2, then poll
      `getNotificationById` until `written` or `failed`. No resend.
- [x] `wait_for_identity`, then launch session 2 and record the results as
      `TODO.md` lists.
- [x] Keep the coordinator Python 3.9-compatible, since the `.venv` is 3.9.6:
      no `match`, no `X | Y` type unions.

**Exit met on 2026-11-08.** E1b run `20261108-183700-037647` used router
`79e975f` and Claude Code 2.1.319. The timeline records one POST, the
`written` notification and the completed identity file. Session 2 then
launched and received a reply, as recorded in `review42_experiments/TODO.md`.

## M7 — P-2: session state with the channel

Goal: a coordinator that knows only a channel ID can ask whether that
session is busy, idle or waiting, once (`/status`) or as live updates
(`/events`). The answer stays with the same Claude window after `/clear`,
`/rename` or `/resume`.

Design: [P-2 — Session state with the channel](feature_design/p-2-session-state.md),
reviewed on 2026-11-22. The AC numbers below are its acceptance scenarios,
and its table "How each scenario is checked" says which test covers each.
Build only what it describes. No new dependencies. Automated tests never run
the real `claude`. Each task names the code it changes, the requirements it
serves (FR-9 is the new subscription requirement) and where its tests live.

- [x] **The shim reports which process started it.** (AC-6; FR-1, FR-7)
  - Code: `Hello` in `internal/link/frame.go`; `Run` in
    `internal/shim/server.go`; `linkClient.session` in
    `internal/shim/client.go`; `channel` in `internal/router/registry.go`;
    `register` and `serveLink` in `internal/router/link.go`.
  - `ppid` in `hello`: the shim reads its parent PID once at startup and
    sends it on every registration, the retry included. The router keeps it
    with the channel and logs `shim_ppid`.
  - Tests: the frame round trip (`TestRoundTrip`), the retry's `hello`
    (`TestRetryRule`) and the router storing it (`TestRegistration`) (AC-6).
  - Spec: D-14 (match by parent PID only) in README.md, `ppid` in
    channel-shim.md §2, Registration in architecture.md.
- [x] **`internal/session`: read Claude's session list.** (AC-7 to AC-9,
      AC-12 to AC-16; FR-3)
  - Code: new `snapshot.go` (`parse`, `Snapshot.Find`) and `cli.go`
    (`CLI.List`, `reasonOf`) in `internal/session`.
  - Run `claude agents --json` in its own process group, with the 5 s
    timeout and 1 s `WaitDelay`, parse it, and find an entry by PID. A
    failure is one of the design's reasons. Output that can't be parsed
    fails as a whole, with no special cases. An entry without `pid` is
    valid and never matches.
  - Unit tests: a typical entry, omitted and unknown values, an entry without
    `pid` (AC-7 to AC-9), broken JSON and an empty list (AC-15, AC-16), and
    the reason for each kind of failure (AC-12 to AC-14).
  - Integration tests in `test/integration`, the only directory
    `make test-integration` runs, with fake executables: not found, failing,
    and hanging (AC-12 to AC-14).
  - Spec: the package in architecture.md and in the AGENTS.md layout.
- [x] **`internal/session`: one shared observation for all callers.**
      (AC-17, AC-19 to AC-22, AC-31; NFR-2)
  - Code: new `resolver.go` (`Resolver.Run`, `Resolver.Subscribe`) in
    `internal/session`.
  - One resolver goroutine: at most one call at a time, at most one start a
    second, calls only while someone waits or listens (one more may start
    after a call slower than 1 s), a result reusable for 1 s and only for
    channels registered before its call started. The 1 s applies when a
    reader arrives: a reader already waiting takes the next such result
    whatever its age.
  - It keeps the latest snapshot and replaces each subscriber's one slot
    without blocking, with no queues. Stopping it releases every subscriber
    at once and closes later subscriptions. A cancelled call isn't published.
  - Log a failure's reason when it changes, never the CLI's output or
    session names.
  - Tests with a counting runner and millisecond intervals: a failure after
    a success (AC-17), sharing, reuse, a new channel, polling that stops
    (AC-19 to AC-22), a call slower than the interval, shutdown during a call
    and a subscription after it (AC-31).
  - Spec: the resolver, its concurrency and limits in architecture.md.
- [x] **`serve` runs the resolver.** (Configuration; NFR-2)
  - Code: `serveConfig`, `parseServeFlags` and `serve` in
    `cmd/yasdef-channel-router/serve.go`; `startRouter` in
    `test/integration/helpers_test.go`.
  - Add `--claude-bin` (default `claude`; empty exits 2). Run the resolver
    under the API's context and wait for it on shutdown. A missing
    executable doesn't stop the router from starting.
  - Point the existing `serve` and integration tests at a fake `claude`
    before any endpoint uses the resolver.
  - Tests: the flag's default and empty value (`TestParseServeFlags`),
    startup and shutdown without `claude` (`TestServeStopsCleanly`).
  - Spec: the flag and the Claude configuration directory in operations.md.
- [x] **`/status` returns the session or the reason.** (AC-1 to AC-11,
      AC-15 to AC-18, AC-21 to AC-23, AC-31; FR-3, FR-8)
  - Code: `Config` and `New` in `internal/router/router.go`;
    `registry.register` and `registry.remove` (the `done` signal);
    `requestStatusByChannelID` in `api.go`; new `observation.go`; `handle`
    and `logRequests` in `http.go`.
  - The router takes the observation source through a small interface and
    `serve` passes the resolver. Add `session` and `sessionResolution`,
    matched only by parent PID, from one function that `/events` will reuse.
  - The request waits for a usable observation. A channel that disconnects
    meanwhile gives 404, through a `done` signal closed wherever the channel
    is removed. A router shutdown drops the connection, and the request is
    still logged. A client that leaves cancels its subscription.
  - Tests with an injected source: matching (AC-1 to AC-6), the response
    (AC-7 to AC-9), no CLI use where none is needed (AC-10, AC-11), failed
    lookups (AC-15 to AC-17), delivery while a lookup hangs (AC-18), the
    subscription's time and cancellation (AC-21, AC-22), disconnect while
    waiting (AC-23), one unit test for shutdown while waiting (AC-31).
  - Spec, in the same change: control-api.md and `openapi.yaml`; FR-3, scope
    and glossary in README.md; the flow in architecture.md; troubleshooting
    for each reason in operations.md; the status line in `QUICK_DEMO.md`.
- [x] **`/events` streams the changes.** (AC-10, AC-22 to AC-30, AC-32;
      FR-8, FR-9)
  - Code: `handler` and `statusRecorder` in `internal/router/http.go`; new
    `events.go`, which reuses `observation.go`.
  - Add the SSE route and `statusRecorder.Unwrap`. Send the current
    observation first, then only changes. End without a final event when the
    channel disconnects or the router stops. No replay, no reader queue, no
    write deadline.
  - Tests: an unknown channel and a disconnect before the first event
    (AC-10, AC-23), the headers and content (AC-24 to AC-28), a client that
    leaves a quiet stream (AC-22), registering again
    (AC-29), shutdown with an open stream (AC-30), the `Host` guard (AC-32).
  - Spec, in the same change: control-api.md and `openapi.yaml`, now six
    operations; a new FR and SSE in scope in README.md; stream and shutdown
    in architecture.md; request logging in operations.md; the operation list
    in the root `README.md`.
- [x] **Integration tests through the real binary, with a fake `claude`.**
      (AC-1, AC-7 to AC-9, AC-12, AC-14, AC-18, AC-24 to AC-28, AC-30, AC-33;
      NFR-1)
  - Code: new `session_test.go` in `test/integration`, and a fake parent
    process for the shim: `startShim` makes the test every shim's parent.
  - `/clear` in A, then resume `S1` in B: two shims under two fake Claude
    processes (AC-1).
  - The main path with session fields (AC-7 to AC-9), and delivery while the
    CLI hangs (AC-18).
  - One stream through a change, unchanged polls, a failure, a recovery and
    a reconnect (AC-24 to AC-28), and SIGTERM with a stream open (AC-30).
  - Markers in a session name and in the CLI's stderr never reach the debug
    log, and a CLI that exits 3 logs exit_status 3 (AC-33).
  - Spec: the P-2 tests and manual checks in quality.md.
- [x] **`make ci` green**, before the manual checks.
- **Manual checks with real Claude Code: moved to `review42_experiments`**
  (decided by the user on 2026-11-23). R-1 and R-2 (quality.md) run there as
  the first part of experiment E5 in its `TODO.md`, by hand. Their results
  go into README.md as "Results (M7)", with the Claude Code version under
  NFR-3.

**Exit:** all 33 acceptance scenarios pass in the unit and integration tests
the design's table assigns them, the spec and `openapi.yaml` match the
behaviour, and `make ci` is green. The design's real Claude Code column
(R-1, R-2, and AC-5's check B-2) is outside M7.

Not part of M7: the design's
[separate checks](feature_design/p-2-session-state.md#unverified-with-a-separate-check)
of background sessions (`--bg`), the `←` agents view and Linux. No support
is claimed for `--bg` until it's checked.

## M8 — P-3a: session lifecycle commands

Goal: a coordinator brings a Claude Code session under the router with one
command, a fresh one on a chosen model or a finished one resumed by its
session ID, and delivers prompts with one command per prompt. The client
commands launch the sessions and reach the daemon through its control socket;
the HTTP API stays as it is.

Design: [P-3a — Session lifecycle commands](feature_design/p-3a-session-lifecycle.md).
The AC and C numbers below are its acceptance scenarios and manual checks,
and its table "Verification and spec updates" says which test covers each.
Build only what it describes. No new dependencies. Automated tests never run
the real `claude` or `osascript`. Each task is one piece end to end: code,
`cmd` wiring, tests and spec, in one change.

- [x] **Check C-1 and C-2 by hand, before building the launch.** Both can
      change the design.
  - With a running `serve`, launch one session by hand with the inline
    `--mcp-config '{"mcpServers":{"yasdef_channel":…}}'` from the design's
    `start` step 4 (C-1): the channel must register and a notification must
    reach the session.
  - `/exit` it, then `claude --resume <its session ID>` the same way (C-2):
    `/status` must report the same `sessionId` once the channel registers.
  - Record both answers in the design with the Claude Code version.
- [x] **The control socket in the router.** (AC-21 to AC-24)
  - Code: the frames `Request`, `Event` and `Result` in `internal/link`
    (`Error` is shared); new `internal/router/control.go` with the listener
    on `control.sock` next to the link socket (through `router.Listen`) and
    the ops `channels`, `wait_channel`, `status` and `notify`; a settle
    signal on notification records and a registration signal on the
    registry; `serve.go` starts the listener and closes it and its
    connections on shutdown.
  - One request per connection: `event` frames, then one `result` or
    `error`, then close. Bodies are the HTTP API's objects, built by the
    same code. `notify` uses the same inline link write as the HTTP handler.
    The router stops working on a request when its client closes the
    connection. Limits: 1 MiB frames, 64 KiB content. Each request is logged
    with op, `channel_id`, outcome and duration, never content.
  - Unit tests on a temp socket: each op's frames and errors (AC-22), a
    client closing mid-wait with `goleak` (AC-23), bodies equal to the HTTP
    handlers' for the same state (AC-24), the socket's mode and removal
    (AC-21). Codec tests and fuzz seeds for the new frames.
  - Spec, in the same change: the "Control socket" section in
    control-api.md; the control listener, its flow and code map in
    architecture.md; `control.sock` under Files in operations.md; README.md's
    functional requirement and glossary entry for the control socket, and
    D-15 (the design's decisions); AGENTS.md's layout and invariant 4;
    quality.md.
- [x] **`notify`, and the client side's shared parts.** (AC-16 to AC-20)
  - Code: new package `internal/client` (`Config`, `control.go` that dials
    the control socket, sends one request and reads frames up to the final
    one, `notify.go`, the error sentinels); new
    `cmd/yasdef-channel-router/notify.go`; `run` in `main.go` dispatches
    `notify`, prints the stdout object, and maps the client's errors to exit
    codes 1 and 2 in one place. Client commands log as `slog` text on stderr.
    `--socket` names the router's link socket, and `--timeout` (30 s)
    limits the whole command.
  - One request. The event (the record as of the write), then the
    `written` or `failed` result: `written` is exit 0, `failed` is exit 1. A
    connection that ends, or a timeout, after the event is `not confirmed;
    not resent` with the event's record printed, unless that record already
    shows the outcome. An `error` frame before `sent` prints nothing. The
    content is an argument only and never reaches logs or the command's own
    messages; flags are parsed as for `serve`.
  - Unit tests with a fake control server: written, each failure reason,
    not connected, the connection ending after `sent`, the timeout, and a
    log buffer that never holds the content (AC-16 to AC-20). `cmd` tests
    for flags and exit codes, and a missing socket (exit 1, nothing on
    stdout).
  - Integration test: the real binary's `notify` against a real `serve` and
    a shim driven by the fake MCP client (AC-16, AC-20).
  - Spec, in the same change: FR-11 (client commands) and the glossary in
    README.md; `internal/client`, its code map and dependency rule in
    architecture.md; `notify`, output, exit codes and troubleshooting in
    operations.md; AGENTS.md's layout and invariants 1 and 8; the `cmd/`
    comment in `.golangci.yml`; quality.md.
- [x] **`session start`.** (AC-1 to AC-7)
  - Code: new `terminal.go` (the Terminal command, single-quoting, running
    `/usr/bin/osascript`) and `start.go` in `internal/client`; new
    `cmd/yasdef-channel-router/session.go` with the `start` flags; `run`
    dispatches `session`.
  - `channels` checks that the router is up and the channel ID is free
    before launching. Resolve `--claude-bin` to an absolute path, pass the
    MCP config inline (with `YASDEF_ROUTER_SOCKET` when `--socket` is set),
    then `wait_channel`, then `status` once. The window stays open.
  - Unit tests with the fake control server and a fake `Open`: the typical
    start, router down, ID in use, `osascript` failing, never registering
    (AC-1 to AC-3, AC-5, AC-6). `cmd` tests for invalid flags (AC-4).
  - Integration test: run the generated command with `/bin/sh -c` and a fake
    `claude` that records its arguments and environment (AC-7).
  - Spec, in the same change: `session start`, its flags, macOS's Automation
    permission and troubleshooting in operations.md; the "Start and resume"
    flow in architecture.md; the inline `--mcp-config` form in
    channel-shim.md §1.1; the "visible session" glossary entry in README.md.
- [x] **`session resume`.** (AC-8 to AC-15)
  - Code: `Resume` in `internal/client/start.go`; `cwd` in
    `session.Entry` (`internal/session/snapshot.go`); the `resume` flags in
    `session.go`.
  - The UUID check, the open-session check (not open; open, with a channel
    or without, refused; lookup failed, refused), the launch with
    `--resume`, and the verify step: `status` every 250 ms until
    `session.sessionId` is known.
  - Unit tests with the fake control server and a fake `List`: each
    open-session outcome (AC-9, AC-10, AC-11), the typical resume, a copy
    and an unverified session (AC-8, AC-13, AC-14), the timeout (AC-15). The
    new `Entry` field in the snapshot tests, and `/status` unchanged by it.
    `cmd` test for a name instead of a UUID (AC-12).
  - Spec, in the same change: `session resume` and its messages in
    operations.md, with the `CLAUDE_CONFIG_DIR` caveat for the caller's
    `claude agents --json`; P-3a's link to the design in proposals.md.
- [x] **`make ci` green**, before the manual checks.
- [x] **The tools hint in `notify`.** (AC-27 to AC-29)
  - Why: Claude Code 2.1.346 adds a session's tool and skill lists to a
    channel prompt only after its first tool call (README.md, "Results
    (M8)"), so a session started with `session start` and `notify` doesn't
    know SendMessage.
  - Code: `IfFirst` in `link.Request`; `channel.claimFirst` and the
    `ifFirst` branch of `controlNotify` in `internal/router`; `toolsHint` and
    the hint step in `Client.Notify`.
  - Before a channel's first notification, `notify` sends the hint with
    `ifFirst` and sends the content only once the hint is `written`. A
    failed or unconfirmed hint ends the command without sending the
    content.
  - Tests: codec and fuzz seed; the router's `ifFirst` (first, not first,
    after an HTTP notification, concurrent requests); the client's hint
    step; the integration test's hint before the first notification only.
  - Spec, in the same change: control-api.md (`ifFirst`, `body: null`), the
    design (decision 4, the notify requirement, AC-16, AC-27 to AC-29),
    operations.md, README.md (FR-10, FR-11, "Results (M8)"), architecture.md,
    quality.md.
- [x] **Manual checks with real Claude Code**: AC-25, AC-26 and C-4,
  run as an experiment in `review42_experiments`, as M7's were, and E6a
  rerun without a hint of its own: the implementer replies with SendMessage.
  Record the results in the design and in README.md as "Results (M8)",
  with the Claude Code version under NFR-3.

**Exit:** AC-1 to AC-24 and AC-27 to AC-29 pass in the unit and integration tests the design's
table assigns them, C-1 to C-3 are recorded, the spec matches the
behaviour, and `make ci` is green. The manual checks AC-25, AC-26 and C-4
are the PoC acceptance of D-12.

**Exit met on 2026-12-14.** Release `v0.2.0` carries M8. The manual checks
passed in E6a runs 2, 3, 5 and 6 (`review42_experiments/TODO.md`) on Claude
Code 2.1.346, recorded in the design's results and in README.md,
"Results (M8)".

Not part of M8: background launches (P-3b), anything P-3b lists, and
terminals other than macOS Terminal.
