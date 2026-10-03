# Quality: tests, static analysis, gates

## Tooling (pinned, see Makefile)

| Tool | Version | How it's used |
|---|---|---|
| Go | 1.26 (`toolchain go1.26.8` in go.mod) | Switched to automatically with `GOTOOLCHAIN=auto`. The local default toolchain (1.23) is older. |
| golangci-lint | v2.11.4, built into `bin/tools` with the project toolchain | `make lint`, `make fmt`, `make fmt-check`, `make lint-config`. It never uses a copy from `PATH`, because the linter must be built with Go ≥ the module's Go version. |
| govulncheck | v1.8.0 in `bin/tools` | `make vuln` |
| Formatters | gofumpt and goimports (local prefix `github.com/yasdef/yasdef_channel_router`), run through `golangci-lint fmt` | |

`make tools` installs both pinned tools. `make help` lists every target.

## Gates

| Gate | Command | When |
|---|---|---|
| Local | `make all` = tidy, fmt-check, lint, test | Before every commit |
| Full | `make ci` = tidy-check, fmt-check, vet, lint, cover-check, test-integration, vuln, build | Before merging, and in CI once a remote exists |

`make ci` must pass with **zero** lint findings. A `//nolint` must name the specific linter and explain itself (`nolintlint`).

## Static analysis highlights (.golangci.yml)

- Linter set `standard` plus about 45 additional linters, matching the setup in `harnes42`.
- **stdout discipline:** `forbidigo` bans `fmt.Print*`, `print`/`println`, `log.Print*`/`Fatal*`/`Panic*`, and `os.Stdout`. Only `internal/mcpchannel` (the MCP transport) and `cmd/` (output of `version`) may use `os.Stdout`. A stray print in channel mode corrupts the JSON-RPC stream to Claude Code.
- `sloglint` with attribute-only, snake_case keys; `errchkjson`; `musttag` for API and frame types; `exhaustive` for the state enums; `containedctx` and `contextcheck` for context handling; `gosec`; `noctx`; `bodyclose`.
- Integration-test files (`//go:build integration`) are linted too (`run.build-tags`).

## Test levels

### Unit tests (`make test`)

- Flags: `-race -shuffle=on -count=1`. Every package with goroutines has `goleak.VerifyTestMain(m)` in a `TestMain`.
- Table-driven tests using testify `require` and `assert`, with `t.Parallel()` where tests share no state.
- Time is injected (a clock interface) so that retention, heartbeats, and backoff run without sleeping.
- What must be covered:
  - `config`: precedence, every validation error, loopback-only enforcement.
  - `statedir`: permission refusal, token creation and mode, atomic writes of `router.json`, stale-socket handling.
  - `registry`: every transition in the channel state machine, the single-holder rule, retention expiry, the `max-channels` limit.
  - `notify`: every transition in the notification state machine, FIFO order, the pending limit, idempotency (replay, then conflict), retention.
  - `link`: frame codec (size limit, invalid JSON, unknown type, version), heartbeat timeout, the reconnect backoff schedule.
  - `controlapi`: every endpoint, both success and every error code in control-api.md; auth; the `Host` check; request-ID echo; strict JSON decoding; waiting on `waitFor=written` (success, timeout, client cancellation).
  - `session`: parsing real `claude agents --json` samples (kept in `testdata/`), matching by PID and then by name, timeout, a missing binary, unparseable output.
  - `mcpchannel`: the capabilities and `instructions` in the `initialize` result; a notification before `initialized` is refused; the exact bytes of `notifications/claude/channel`; nothing but JSON-RPC ever reaches stdout; the negotiated protocol version is never `2026-07-28`.

### Fuzz tests (`make fuzz PKG=… TARGET=…`)

- Targets: `FuzzDecodeFrame` (link), `FuzzValidateMeta` and `FuzzValidateChannelID` (controlapi or config), `FuzzParseAgentsJSON` (session).
- Seed corpora live in `testdata/fuzz/`. Any crash the fuzzer finds is committed there as a regression input.
- The gate runs the seed corpora as part of `make test`. Long fuzz runs are manual.

### Integration tests (`make test-integration`, build tag `integration`)

Each test builds the binary, runs `serve` with a temporary state directory and `--listen 127.0.0.1:0`, and reads `router.json`. Scenarios:

1. **The main path.** Start the shim with a raw-JSON-RPC fake MCP client and complete the handshake. The channel becomes `ready`. A notify with `waitFor=written` returns state `written`, and the fake client receives exactly one `notifications/claude/channel` with the expected `content` and `meta`.
2. **FIFO.** Ten notifications in a row arrive in order.
3. **Conflict.** A second shim with the same ID is rejected while the first is live. It succeeds after the first exits.
4. **Shim exit.** Closing the shim's stdin makes the channel `disconnected`. A notify then gets 409 `channel_not_connected`, and a forwarded-but-unacknowledged notification ends as `failed: outcome_unknown`.
5. **Router restart.** Kill and restart `serve`. The shim reconnects and returns to `ready` without a new MCP handshake.
6. **Security.** Missing or wrong token gets 401. A non-loopback `Host` gets 403. A socket connection from another UID is out of scope for CI and covered by a unit test of the credential check.
7. **Session status.** `--claude-bin` points at a fake script that prints canned `claude agents --json` output. Check resolution by PID and by name, then a timeout.
8. **Idempotency.** A replay returns 200 with the same ID. The same key with a different body gets 409.
9. **Shutdown.** SIGTERM while notifications are queued: they end as `failed: router_shutdown`, the socket and `router.json` are removed, and the exit code is 0.

### Manual end-to-end smoke test with real Claude Code

This can't be automated: it needs a signed-in Claude Code and confirming the development-channels warning.

1. Start the router. Write a session MCP config with `YASDEF_CHANNEL_ID=smoke_<uuid>`.
2. `claude --name smoke_<uuid> --mcp-config <file> --dangerously-load-development-channels server:yasdef_channel`, then confirm the warning.
3. `GET /v1/channels/smoke_<uuid>/status` shows `ready` and `session.status: idle`.
4. Notify `"Reply with the single word pong."` with `waitFor=written`. The session shows `← yasdef_channel: …` and answers by itself.
5. Record the answers to Q-1 to Q-4 in spec/README.md.

## Coverage

- Gate: total unit-test coverage of at least **80 %** (`make cover-check`, `COVERAGE_MIN`).
- `cmd/` wiring is covered by integration tests rather than unit tests. If needed, its counted share is kept small by keeping `main` thin.

## Definition of done (MVP)

- Every operation in control-api.md is implemented exactly as specified in `openapi.yaml` (repository root).
- `make ci` is green, with no lint exclusions beyond those already in `.golangci.yml`.
- The manual smoke test has passed against Claude Code 2.1.287, with its results recorded.
- Q-1 to Q-4 are answered in spec/README.md, and the spec is updated wherever an answer changes it.
- The repository README describes build, run, and the preflight checklist.
