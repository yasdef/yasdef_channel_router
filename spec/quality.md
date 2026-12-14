# Quality: tests, static analysis, gates

## Tooling (pinned, see Makefile)

| Tool | Version | How it's used |
|---|---|---|
| Go | 1.26 (`toolchain go1.26.12` in go.mod) | Switched to automatically with `GOTOOLCHAIN=auto`. The local default toolchain (1.23) is older. |
| golangci-lint | v2.11.4, built into `bin/tools` with the project toolchain | `make lint`, `make fmt`, `make fmt-check`, `make lint-config`. It never uses a copy from `PATH`, because the linter must be built with Go ≥ the module's Go version. |
| govulncheck | v1.8.0 in `bin/tools` | `make vuln` |
| Formatters | gofumpt and goimports, run through `golangci-lint fmt` | |

`make tools` installs both pinned tools. `make help` lists every target.

## Gates

| Gate | Command | When |
|---|---|---|
| Local | `make all` = tidy, fmt-check, lint, test | Before every commit |
| Full | `make ci` = tidy-check, fmt-check, vet, lint, cover-check, test-integration, vuln, build | Before calling a feature done |

`make ci` must pass with **zero** lint findings. A `//nolint` must name the specific linter and explain itself.

## Static analysis highlights (.golangci.yml)

- Linter set `standard` plus about 45 additional linters, matching the setup in `harnes42`.
- **stdout discipline:** `forbidigo` bans `fmt.Print*`, `print`/`println`, `log.Print*`/`Fatal*`/`Panic*`, and `os.Stdout`. Only `cmd/` (the output of `version`) may use `os.Stdout`. In channel mode stdout is the MCP stream, and the SDK owns it.
- `sloglint` (snake_case keys), `errchkjson`, `musttag`, `exhaustive` (notification states), `gosec`, `noctx`, `bodyclose`.
- Integration-test files (`//go:build integration`) are linted too.

## Unit tests (`make test`)

- Flags: `-race -shuffle=on -count=1`.
- Table-driven tests with testify `require` and `assert`, with `t.Parallel()` where tests share no state.
- Timeouts and retry delays are parameters, so tests use milliseconds.
- What must be covered:
  - **`router`:**
    - every endpoint, in its success case and with each of its error codes from control-api.md;
    - the `Host` and `Content-Type` guards and the body limit;
    - the notification lifecycle: `written`, `shim_error`, `channel_lost`, `timeout`, and a late ack being ignored;
    - the 1000-record cap;
    - rejecting a duplicate ID, while re-registering the same ID after its connection closed succeeds, and a stale cleanup never removes a newer registration;
    - a POST during registration, made deterministic with an unexported test hook between the registry insert and the `ok` write: the shim side reads `ok` first, then `notify`;
    - removing a channel on disconnect;
    - the control socket (P-3a), on a temp socket: its mode and its removal; each op's frames (`channels`, `wait_channel` before and after registration, `status`, `notify` ending `written`, `shim_error`, `channel_lost` and `timeout`); each error, with nothing reaching the shim; bodies equal to the HTTP responses for the same state; `notify` with `ifFirst` sent on a fresh channel, answered `body: null` with nothing at the shim after that and after an HTTP notification, and sent exactly once among concurrent requests; a client closing while it waits, checked with `goleak`, after which the notification still settles; shutdown while a request waits; and content never in the log;
    - with a fake session source (P-2): matching by parent PID only, the exact `session` and `sessionResolution` JSON, each failure reason, no lookup for an unknown channel or for the other operations, delivery while a lookup blocks, the subscription's time and cancellation, a disconnect or shutdown while waiting, and the event stream's first event, changes, reconnect, end on disconnect and on shutdown.
  - **`client`** (P-3a), against a fake control server on a temp socket that scripts frames and records requests: `notify` ending `written` and with each failure reason, refused (`channel_not_found`), the router unreachable, the connection ending before and after the event, the timeout, a signal, and an event that already shows the outcome. Each checks the returned object, that the content was sent once after the hint request, and that the content never appears in an error. The tools hint: on a first notification the hint then the content, and a hint that fails or isn't confirmed (the content not sent, nothing returned). `session start` with a fake `Open` that records the command: the typical start (the exact Terminal command, the requests `channels`, `wait_channel`, `status`, the status returned), the router unreachable, the ID in use and `Open` failing (nothing launched or waited for), and the timeout while waiting for the channel. The quoting of values with `'`, `"`, `$` and spaces, and the inline MCP config with `YASDEF_ROUTER_SOCKET`. `session resume` with a fake `List` returning scripted snapshots: the typical resume (the exact Terminal command with `--resume`, `status` read until the session ID is known), an open interactive or background session and a failed lookup (nothing launched, the message naming the entry or the reason), an entry without a `pid` and a cleared window (it launches), a copy and an unverified resume (the last status returned), and an unknown session ID (the registration timeout).
  - **`cmd`:** `notify`'s flags and arguments (defaults, content starting with `-` as the second argument, exit 2 for bad flags and arguments), a missing socket (exit 1, nothing on stdout), an invalid channel ID whose message doesn't quote it, and `reportClient`'s exit-code mapping. `session start`'s flags (defaults, the random channel ID, extra args after `--`; exit 2 for an invalid channel ID, a missing `--cwd`, an `--env` without `=`, an empty `--socket`, a `--claude-bin` not found, an argument without `--`), an unknown `session` command, and a missing socket (exit 1, nothing on stdout). `session resume`'s arguments (the session ID first, then `start`'s flags; exit 2 for a name or an uppercase UUID instead of the session ID, a missing session ID, or `--name`), `-h`, and a missing socket.
  - **`session`:** parsing (an entry without `pid` never matches, broken JSON fails as a whole), classifying CLI failures, and the resolver's sharing, reuse, spacing and shutdown with millisecond intervals.
  - **`link`:** the frame codec (round trip of the link and control socket frames, invalid JSON, oversized frame, unknown type).
  - **`shim`:**
    - the `initialize` result (capability and `instructions`);
    - the exact bytes of `notifications/claude/channel`;
    - the negotiated protocol version is never `2026-07-28`;
    - SDK log lines below `warn` are dropped: a `logging/setLevel` carrying a marker never puts the marker in the logs;
    - the D-7 retry rule (one retry, then exit), with an injected dialer;
    - exit 2 on an invalid channel ID.

## Fuzz test

- `FuzzDecodeFrame` in `internal/link`. It checks that encoding a decoded frame is stable: a second round gives the same bytes (an `event` or `result` body is compacted when encoded). Seed corpus in `testdata/fuzz/`, which `make test` runs, with a seed for every frame type; crashes found by fuzzing are committed there.
- `make fuzz PKG=./internal/link TARGET=FuzzDecodeFrame` runs a longer fuzz session by hand.

## Integration tests (`make test-integration`, build tag `integration`)

Each test builds the binary and runs `serve` with a temporary socket path, a free port and a fake `claude` passed through `--claude-bin`: no test runs the real one. The shim runs under a **fake MCP client** speaking raw JSON-RPC over its stdin and stdout.

1. **Main path.** The handshake completes, then the channel appears in `GET /v1/channels`. A POST returns 202 with state `sent`. Polling `getNotificationById` reaches `written`. The fake client has received exactly one `notifications/claude/channel` with the expected content, and nothing on stdout failed to parse. Both processes run at `--log-level debug`, and the content carries a unique marker that must not appear in either process's stderr (the "never logged" rule).
2. **Disconnect.** Closing the shim's stdin makes the shim exit 0. The channel disappears, and a POST then gets 404.
3. **Router starts late.** Start the shim first, then the router within the retry delay: the shim registers on its retry. A variant where the router never starts: the shim exits 1.
4. **Duplicate ID.** A second shim with the same ID is rejected, retries once, then exits 1, while the first stays registered.

P-2 ([session state](feature_design/p-2-session-state.md)). The fake `claude` is a script whose output, stderr, exit status and hang the test sets, and which records each call:

5. **Main path with a session.** Scenario 1 also reads `/status`: the shim's parent (the test) is matched, omitted fields are `null`, an unknown status is passed through, and an entry without `pid` is ignored (AC-7 to AC-9).
6. **Clear, then resume elsewhere.** Two shims, each under its own shell as a fake Claude Code process. The listing gives B's PID `S1` and A's `S2`: each channel reports its own process, and the router logged each shim's parent PID (AC-1).
7. **Delivery during a failure.** With a hanging or missing CLI, a POST is `written` while `/status` waits, which then reports `claude_cli_timeout` within about 6 s or `claude_cli_not_found` (AC-12, AC-14, AC-18).
8. **Event stream.** One stream through unchanged calls (no event), a change, a failure and a recovery. A reconnect after changes made meanwhile gets only the newest observation (AC-24 to AC-28).
9. **Shutdown with a stream.** SIGTERM: the stream ends without a final event, `serve` exits 0 within the limit and removes the socket (AC-30).
10. **No session details in logs.** A marker in a session name and one in the CLI's stderr never appear in the debug log; a CLI exiting 3 logs `session lookup failed` with `exit_status` 3 (AC-33).

P-3a ([session lifecycle](feature_design/p-3a-session-lifecycle.md)):

11. **`notify` command.** The real binary's `notify` against `serve` and a shim under the fake MCP client: it exits 0 and prints the `written` record, and the client receives the tools hint, then the content; a second `notify` delivers only its content. A channel that isn't connected exits 1 with nothing on stdout, and so does a stopped router. `control.sock` has mode 0600 and goes on shutdown. A content marker never appears on the stderr of the router, the shim or the command (AC-16, AC-20, AC-21, AC-27, AC-29).

12. **`session start` quoting.** The Terminal command that `client.Start` builds runs under `/bin/sh -c`, against a real `serve`, with a fake `claude` that records its working directory, arguments and one environment variable. A `--cwd`, an `--env` value, `--model`, `--name` and an extra arg with `'`, `"`, `$`, a backquote and spaces each arrive unchanged, and the inline MCP config names the binary, the channel ID and `YASDEF_ROUTER_SOCKET` (AC-7).

The CLI's own failure classification runs against the same script: a missing file, a name not on `PATH`, a non-executable file, a non-zero exit, broken JSON, and a hang past a short timeout (AC-12 to AC-14).

## Manual end-to-end smoke test with real Claude Code

This can't be automated: it needs a signed-in Claude Code and confirming the development-channels warning.

1. Start the router. Write a session MCP config with `YASDEF_CHANNEL_ID=smoke_<uuid>`.
2. `claude --name smoke_<uuid> --mcp-config <file> --dangerously-load-development-channels server:yasdef_channel`, then confirm the warning. Expand the startup notice if it's collapsed ("1 more notice hidden") and note its lines, in particular whether `server:yasdef_channel · no MCP server configured with that name` appears (it did in M5's working run).
3. `GET /v1/channels/smoke_<uuid>/status` returns 200.
4. POST `{"content":"Reply with the single word pong."}`, then poll the notification until `written`. The session shows `← yasdef_channel: …` and answers by itself.
5. Record the answers to Q-1 and Q-2, and the startup notice's lines, in spec/README.md.

### P-2 checks with real Claude Code

They run by hand as experiment E5 in `review42_experiments` (its `TODO.md`).

- **R-1, main acceptance.** Window A with channel `a`: send one prompt, record `S1` from `/status`, run `/clear`, record `S2`. Run `claude --resume S1` in window B with channel `b`. Pass: `a` shows A's PID and `S2`, `b` shows B's PID and `S1`, both agreeing with `claude agents --json`.
- **R-2, transitions.** Keep `curl -N …/events` open through a turn, a permission prompt, `/rename` and `/resume`. Pass: each state lasting over 2 s appears as an event with Claude Code's values.

## Coverage

- Gate: total unit-test coverage of at least **80 %** (`make cover-check`, `COVERAGE_MIN`).
- Keep `main` thin; its wiring is covered by the integration tests.

## Definition of done (MVP)

- Every operation in control-api.md is implemented exactly as specified in `openapi.yaml` (repository root).
- `make ci` is green, with no lint exclusions beyond those already in `.golangci.yml`.
- The manual smoke test has passed against a current Claude Code (2.1.318 in M5), with its results recorded.
- Q-1 to Q-3 are answered in spec/README.md, and the spec is updated wherever an answer changes it.
