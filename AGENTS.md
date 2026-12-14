# yasdef_channel_router — working rules

A local router that pushes prompts into running Claude Code sessions through
Claude Code Channels. Coordinators call an HTTP control API. The router relays
each notification over a Unix socket to a per-session shim, which Claude Code
spawns as a stdio MCP channel server. The router and the shim are one binary
(`serve` and `channel`).

The specification is the design of record: `spec/README.md` (requirements,
decisions D-1 to D-14, open questions Q-1 to Q-3) and the documents it links.
The API contract is `openapi.yaml` at the repository root. **Read the relevant
spec document before changing behaviour.** If a change has to differ from the
spec, update the spec in the same change and say why. Silent drift between
spec and code is a defect.

Status: MVP code present (spec v0.2, deliberately minimal), smoke-tested in
M5. **Work follows
`spec/implementation_plan.md`:** take the first unchecked task of the current
milestone, and tick its checkbox in the same change that completes it. Don't
start a milestone before its dependencies' exit criteria hold. Code follows
`spec/architecture.md` (package layout) and `spec/quality.md` (tests).
Out-of-scope items in `spec/README.md` stay out until the user brings them in.

## Commands

| Task | Command |
| --- | --- |
| Local gate, before every commit | `make all` (tidy, fmt-check, lint, test) |
| Full gate | `make ci` (adds vet, coverage ≥ 80 %, integration tests, govulncheck, build) |
| Unit tests (race, shuffled) | `make test` |
| One package | `go test -race ./internal/router/...` |
| Integration tests | `make test-integration` (build tag `integration`) |
| Lint / auto-fix | `make lint` / `make lint-fix` |
| Format | `make fmt` (golangci-lint owns formatting: gofumpt + goimports) |
| Coverage gate | `make cover-check` (`make cover-html` to browse) |
| Fuzz the frame decoder | `make fuzz PKG=./internal/link TARGET=FuzzDecodeFrame` |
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

1. **In channel mode, stdout is the MCP transport.** Only the MCP SDK writes
   to stdout in the shim. Logs go to stderr. A stray print silently breaks the
   channel for the whole session (forbidigo enforces this; only `cmd/` may
   print, for `version` and the client commands' results).
2. **Delivery is in order and at most once.** The notify handler writes the
   frame inline under the link's write lock, so sequential calls keep their
   order. Nothing is retried; a duplicated prompt is worse than a reported
   failure.
3. **Report only what was observed.** `written` means the shim wrote the
   notification to Claude Code's stdin pipe. Claude Code doesn't acknowledge
   events, so the router must never claim more, in API fields, logs, or docs.
4. **Local only, guarded against web pages.** HTTP binds loopback only, the
   `Host` header is checked, and POST bodies must be `application/json`. There
   is no token, by design (D-2). The link socket and the control socket are
   0600 inside a 0700 directory.
   Notification content is never logged, at any level, in either process. No
   `mcp.LoggingTransport` outside the M0 spike.
5. **The shim's failure behaviour is the spec's.** Exit 2 on a bad channel
   ID. One retry after 5 s when the router is unreachable or the link drops,
   then exit 1 (D-7). Exit 0 when stdin closes. Don't add retry loops or
   backoff until the spec does.
6. **Limits stay in place:** a 64 KiB request body, 1 MiB link frames, and
   1000 notification records.
7. **The API contract is `openapi.yaml`.** API changes update `openapi.yaml`
   and `spec/control-api.md` together. Prefer additive changes.
8. **The shim and the router don't import each other.** They share only
   `internal/link`. `internal/client` imports only `internal/link` and
   `internal/session`.

## Layout (planned, see spec/architecture.md)

```
cmd/yasdef-channel-router/  subcommands serve | channel | notify | session | version; flags, signals, exit codes, version variables
internal/router/            HTTP API and guards, control listener, channel registry, notification records, link listener
internal/shim/              MCP server (go-sdk), notification emitter, link client, retry rule
internal/client/            client commands: one request on the control socket each
internal/link/              frame types (link and control socket) and the NDJSON codec
internal/session/           Claude's session list: runs and parses `claude agents --json`
test/integration/           //go:build integration
spec/                       design of record
openapi.yaml                API contract
router-package/skills/      skills the router delivers to the sessions it serves, the same for every CLI (fork-tasks); not skills for developing the router
```

Keep `main` thin. Add a package only when one of these grows a clearly
separate responsibility.

## Go guidelines

**Errors**
- Wrap with context: `fmt.Errorf("register channel %s: %w", id, err)`.
  Messages are lowercase, with no trailing punctuation and no "failed to".
- Conditions callers branch on are sentinel or typed errors, checked with
  `errors.Is`/`errors.As`, never by matching strings.
- API error codes come from one table that mirrors `spec/control-api.md`. The
  HTTP layer maps errors to codes in one place.
- Don't discard errors silently. `_ =` is fine in deferred cleanup where
  nothing can be done.

**Concurrency**
- `context.Context` is the first parameter, and blocking selects have a
  `<-ctx.Done()` arm.
- Whoever starts a goroutine owns its shutdown. A short comment says how it
  ends.
- Writes to one link connection are serialized by its mutex; one reader
  goroutine per connection handles incoming frames. `ok` is always the first
  frame: registration holds that mutex until `ok` is written.
- Lock order: the connection's write lock, then the registry lock, never the
  reverse.
- Hold a mutex for the shortest span possible, and never during network I/O
  other than the link write it protects.
- Timeouts and delays (ack timeout, retry delay) are parameters, so tests run
  them in milliseconds. No clock abstraction is needed.
- Everything runs under `-race`. A flaky test is a bug.

**Code shape**
- Exported identifiers have doc comments starting with the identifier's name.
- Small interfaces, defined by the consumer. Accept interfaces, return
  concrete types.
- Trust this repo's own contracts. Don't add branches or tests for another
  part of this code breaking its documented behaviour (for example, the
  router sending a `result` that isn't `written` or `failed`); the owner's
  tests hold the contract. Handle real failures (I/O, timeouts, Claude
  Code's output) and validate the inputs the spec names.
- Constructors validate and return an error rather than a half-built value.
- No mutable package-level state. Sentinel errors, compiled regexps and the
  build metadata in `main` are the only globals.

**Logging**
- `log/slog` only, with snake_case attribute keys (`channel_id`,
  `notification_id`).
- No `fmt.Print*` or `log.Print*`. `cmd/` may print the `version` output.

**Tests**
- Table-driven with named subtests; `t.Parallel()` where tests share no state.
- testify `require`/`assert`. `goleak` is welcome in packages that start
  goroutines but isn't required.
- `t.TempDir()` and `t.Cleanup()`. No network beyond loopback, and no writes
  outside temp dirs. Never touch the real `~/.yasdef` or `~/.claude`.
- Unit tests stay in-process. Subprocesses (the real binary, the fake MCP
  client) belong in `test/integration`.
- Commit crashing fuzz inputs under `testdata/fuzz/`.

**Dependencies**
- Approved by the spec (D-4, D-9): `github.com/modelcontextprotocol/go-sdk`,
  `github.com/stretchr/testify`, and optionally `go.uber.org/goleak`.
- Anything else needs the user's approval before it is added. Pin versions
  through `go.mod` and keep `make tidy-check` clean.

## Conventions

- Run `make all` before every commit, and `make ci` before calling a feature
  done.
- Commits: imperative mood with a scoped subject (`link: close conn on
  oversized frame`). Explain why in the body when it isn't obvious.
- When behaviour, flags or API change, update the matching spec document in
  the same change. Record answers to the open questions (Q-1 to Q-3) in
  `spec/README.md`.
- Comments explain the reason (often a spec decision or a Claude Code quirk),
  not the mechanics. 
- Comments must be short as possible and placed only in places where code can't talk for itself

## Change discipline

- Implement what was asked; avoid unrelated refactors, formatting-only edits
  and mass renames.
- Keep diffs small and reviewable, and follow the existing style and patterns.
- Prefer simple, approval-friendly shell commands: plain `git` invocations
  rather than compound wrappers with `&&`, pipes, or `sh -c`, so saved command
  approvals stay reusable.
- always ask user before commit changes unless user explicitly ask you implement and commit
- never merge anything to main or master branch, only user (human operator) can do it, it's non-negotiable contract