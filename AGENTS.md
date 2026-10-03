# yasdef_channel_router — working rules

A local router that pushes prompts into running Claude Code sessions through
Claude Code Channels. Coordinators call an HTTP control API. The router relays
each notification over a Unix socket to a per-session shim, which Claude Code
spawns as a stdio MCP channel server.

The specification is the design of record: `spec/README.md` (requirements,
decisions D-1 to D-9, open questions Q-1 to Q-5) and the documents it links.
**Read the relevant spec document before changing behaviour.** If a change has
to differ from the spec, update the spec in the same change and say why.
Silent drift between spec and code is a defect.

Status: specification stage, so the first code should follow
`spec/architecture.md` (package layout) and `spec/quality.md` (tests).

## Commands

| Task | Command |
| --- | --- |
| Local gate, before every commit | `make all` (tidy, fmt-check, lint, test) |
| Full gate | `make ci` (adds vet, coverage ≥ 80 %, integration tests, govulncheck, build) |
| Unit tests (race, shuffled) | `make test` |
| One package | `go test -race ./internal/notify/...` |
| Integration tests | `make test-integration` (build tag `integration`) |
| Lint / auto-fix | `make lint` / `make lint-fix` |
| Format | `make fmt` (golangci-lint owns formatting: gofumpt + goimports) |
| Coverage gate | `make cover-check` (`make cover-html` to browse) |
| Fuzz one target | `make fuzz PKG=./internal/link TARGET=FuzzDecodeFrame` |
| Build / run router | `make build` / `make run` |
| Install pinned tools | `make tools` (golangci-lint v2.11.4, govulncheck v1.8.0 into `bin/tools`) |

Use the Makefile targets rather than a `golangci-lint` from `PATH`. The pinned
copy is built with the module's Go 1.26 toolchain, and an older global build
can't lint this module.

`make lint` must be clean before a change is done. Fix the code rather than
disabling a linter. If a linter is genuinely wrong in one place, use a narrow
`//nolint:<linter> // <reason>`; the config rejects unexplained ones.

## Invariants

Breaking one of these is a defect even if the tests pass.

1. **In channel mode, stdout is the MCP transport.** Only `internal/mcpchannel`
   writes to stdout, and only JSON-RPC. Logs go to stderr. A stray print
   silently breaks the channel for the whole session (forbidigo enforces this).
2. **The shim never breaks Claude Code.** It serves MCP immediately, even when
   the router is down or the channel ID is invalid. It never exits because of
   router trouble: it logs and retries. It exits only on stdin EOF or a signal.
3. **Delivery is in order per channel and at most once.** Nothing is retried
   automatically after a notification has been forwarded. A duplicated prompt
   is worse than a reported failure.
4. **Report only what was observed.** `written` means the shim wrote the
   notification to Claude Code's stdin pipe. Claude Code doesn't acknowledge
   events, so the router must never claim more, in API fields, logs, or docs.
5. **Local-only and authenticated.** HTTP binds loopback only, `/v1` needs the
   bearer token, `Host` is checked, and the link socket is 0600 with a peer-UID
   check. Notification content and the token are never logged.
6. **Everything is bounded.** Queues, maps, frames, request bodies, subprocess
   output and waits all have limits (see `spec/architecture.md` → Limits).
7. **The API contract is `openapi.yaml`** (repository root). API changes
   update `openapi.yaml` and `spec/control-api.md` together. Prefer additive changes; a
   breaking change needs a new version prefix.
8. **The process boundary is the package boundary.** Shim-side code
   (`mcpchannel`, the link client) never imports router packages, and router
   packages never import `mcpchannel`. They share only `link` frame types,
   `config` and `version`.

## Layout (planned, see spec/architecture.md)

```
cmd/yasdef-channel-router/  subcommands serve | channel | version; wiring, signals, exit codes
internal/config/            flags > env > defaults, validation
internal/controlapi/        HTTP handlers and middleware, error envelope
internal/registry/          channel records and state machine
internal/notify/            notifications, per-channel FIFO, idempotency, retention
internal/link/              NDJSON frame codec v1, router listener, shim client, peer credentials
internal/session/           `claude agents --json` resolver
internal/mcpchannel/        shim MCP server and notification emitter (owns stdout)
internal/statedir/          state dir, token, router.json
internal/version/           build metadata (-ldflags)
test/integration/           //go:build integration
spec/                       design of record
```

Keep `main` thin. Build what the MVP scope in `spec/README.md` needs; items
listed as out of scope wait until they are in scope.

## Go guidelines

**Errors**
- Wrap with context: `fmt.Errorf("register channel %s: %w", id, err)`.
  Messages are lowercase, with no trailing punctuation and no "failed to".
- Conditions callers branch on are sentinel or typed errors, checked with
  `errors.Is`/`errors.As`, never by matching strings.
- API error codes come from one table that mirrors `control-api.md`. Map
  internal errors to those codes in `controlapi`, not at the call sites.
- Don't discard errors silently. `_ =` is fine in deferred cleanup where
  nothing can be done.

**Concurrency**
- `context.Context` is the first parameter, and blocking selects have a
  `<-ctx.Done()` arm.
- Whoever starts a goroutine owns its shutdown. A short comment says how it
  ends.
- Writes to one link connection go through its single writer goroutine.
- Hold a mutex for the shortest span possible, and never during I/O. Copy
  records out of the registry instead.
- Inject time through a clock so retention, heartbeats and backoff are
  testable without sleeping.
- Everything runs under `-race`. A flaky test is a bug.

**API and code shape**
- Exported identifiers have doc comments starting with the identifier's name.
- Small interfaces, defined by the consumer. Accept interfaces, return
  concrete types.
- Constructors validate and return an error rather than a half-built value.
- No mutable package-level state. Sentinel errors, compiled regexps and build
  metadata are the only globals.

**Logging**
- `log/slog` only, with snake_case attribute keys (`channel_id`,
  `notification_id`, `request_id`).
- No `fmt.Print*` or `log.Print*`. `cmd/` may print the `version` output.

**Tests**
- Table-driven with named subtests; `t.Parallel()` where tests share no state.
- testify `require`/`assert` is the assertion style. `goleak.VerifyTestMain` in
  packages that start goroutines.
- `t.TempDir()` and `t.Cleanup()`. No network beyond loopback, and no writes
  outside temp dirs. Never touch the real `~/.yasdef` or `~/.claude`.
- Unit tests stay in-process. Subprocesses (the real binary, a fake `claude`
  script for the session resolver) belong in `test/integration`.
- Keep real `claude agents --json` samples in `testdata/` and commit crashing
  fuzz inputs under `testdata/fuzz/`.
- Prefer testing through the exported API (`package foo_test`). Internal tests
  are fine for state machines and codecs.

**Dependencies**
- Already approved by the spec (D-4, D-7): `github.com/modelcontextprotocol/go-sdk`,
  `golang.org/x/sys`, `github.com/google/uuid`, `github.com/stretchr/testify`,
  `go.uber.org/goleak`.
- Anything else needs the user's approval before it is added. Pin versions
  through `go.mod` and keep `make tidy-check` clean.

## Conventions

- Run `make all` before every commit, and `make ci` before calling a feature
  done.
- Commits: imperative mood with a scoped subject (`link: close conn on
  oversized frame`). Explain why in the body when it isn't obvious.
- When behaviour, flags, files or API change, update the matching spec
  document in the same change. Record answers to the open questions (Q-1 to
  Q-5) in `spec/README.md`.
- Comments explain the reason (often a spec decision or a Claude Code quirk),
  not the mechanics.
- Secrets: the token lives in `~/.yasdef/channel_router/token`, never in the
  repo, never in test output.

## Change discipline

- Implement what was asked; avoid unrelated refactors, formatting-only edits
  and mass renames.
- Keep diffs small and reviewable, and follow the existing style and patterns.
- Prefer simple, approval-friendly shell commands: plain `git` invocations
  rather than compound wrappers with `&&`, pipes, or `sh -c`, so saved command
  approvals stay reusable.
