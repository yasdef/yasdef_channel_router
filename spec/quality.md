# Quality: tests, static analysis, gates

## Tooling (pinned, see Makefile)

| Tool | Version | How it's used |
|---|---|---|
| Go | 1.26 (`toolchain go1.26.11` in go.mod) | Switched to automatically with `GOTOOLCHAIN=auto`. The local default toolchain (1.23) is older. |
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
    - removing a channel on disconnect.
  - **`link`:** the frame codec (round trip, invalid JSON, oversized frame, unknown type).
  - **`shim`:**
    - the `initialize` result (capability and `instructions`);
    - the exact bytes of `notifications/claude/channel`;
    - the negotiated protocol version is never `2026-07-28`;
    - SDK log lines below `warn` are dropped: a `logging/setLevel` carrying a marker never puts the marker in the logs;
    - the D-7 retry rule (one retry, then exit), with an injected dialer;
    - exit 2 on an invalid channel ID.

## Fuzz test

- `FuzzDecodeFrame` in `internal/link`. Seed corpus in `testdata/fuzz/`, which `make test` runs; crashes found by fuzzing are committed there.
- `make fuzz PKG=./internal/link TARGET=FuzzDecodeFrame` runs a longer fuzz session by hand.

## Integration tests (`make test-integration`, build tag `integration`)

Each test builds the binary and runs `serve` with a temporary socket path, a free port and a fake `claude` passed through `--claude-bin`: no test runs the real one. The shim runs under a **fake MCP client** speaking raw JSON-RPC over its stdin and stdout.

1. **Main path.** The handshake completes, then the channel appears in `GET /v1/channels`. A POST returns 202 with state `sent`. Polling `getNotificationById` reaches `written`. The fake client has received exactly one `notifications/claude/channel` with the expected content, and nothing on stdout failed to parse. Both processes run at `--log-level debug`, and the content carries a unique marker that must not appear in either process's stderr (the "never logged" rule).
2. **Disconnect.** Closing the shim's stdin makes the shim exit 0. The channel disappears, and a POST then gets 404.
3. **Router starts late.** Start the shim first, then the router within the retry delay: the shim registers on its retry. A variant where the router never starts: the shim exits 1.
4. **Duplicate ID.** A second shim with the same ID is rejected, retries once, then exits 1, while the first stays registered.

## Manual end-to-end smoke test with real Claude Code

This can't be automated: it needs a signed-in Claude Code and confirming the development-channels warning.

1. Start the router. Write a session MCP config with `YASDEF_CHANNEL_ID=smoke_<uuid>`.
2. `claude --name smoke_<uuid> --mcp-config <file> --dangerously-load-development-channels server:yasdef_channel`, then confirm the warning. Expand the startup notice if it's collapsed ("1 more notice hidden") and note its lines, in particular whether `server:yasdef_channel · no MCP server configured with that name` appears (it did in M5's working run).
3. `GET /v1/channels/smoke_<uuid>/status` returns 200.
4. POST `{"content":"Reply with the single word pong."}`, then poll the notification until `written`. The session shows `← yasdef_channel: …` and answers by itself.
5. Record the answers to Q-1 and Q-2, and the startup notice's lines, in spec/README.md.

## Coverage

- Gate: total unit-test coverage of at least **80 %** (`make cover-check`, `COVERAGE_MIN`).
- Keep `main` thin; its wiring is covered by the integration tests.

## Definition of done (MVP)

- Every operation in control-api.md is implemented exactly as specified in `openapi.yaml` (repository root).
- `make ci` is green, with no lint exclusions beyond those already in `.golangci.yml`.
- The manual smoke test has passed against a current Claude Code (2.1.318 in M5), with its results recorded.
- Q-1 to Q-3 are answered in spec/README.md, and the spec is updated wherever an answer changes it.
