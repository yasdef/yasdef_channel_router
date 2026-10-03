# yasdef_channel_router

A local router that pushes prompts and events into **running Claude Code sessions** through
[Claude Code Channels](https://code.claude.com/docs/en/channels). Programs address each session by a channel ID and can query the channel's and session's status.

```
coordinator ──HTTP──▶ router (serve) ──unix socket──▶ shim (channel) ──stdio MCP──▶ Claude Code session
```

**Status:** specification stage. There's no code yet; the tooling (module, linters, test gates) is in place.

## Specification

Start with [spec/README.md](spec/README.md): purpose, scope, requirements, decisions, open questions.

- [Architecture](spec/architecture.md)
- [Control API](spec/control-api.md): `getAllChannels`, `requestStatusByChannelId`, `notifyChannelByChannelId`, `getNotificationById`, `getHealth`
- [Channel shim: MCP contract and link protocol](spec/channel-shim.md)
- [Operations: configuration, security, preflight checklist](spec/operations.md)
- [Quality: tests, linting, gates](spec/quality.md)

## API contract

[openapi.yaml](openapi.yaml) is the OpenAPI 3.1 contract of the control API. It's the source of truth for request and response schemas; [spec/control-api.md](spec/control-api.md) describes the behaviour.

## Development

Working rules for contributors and coding agents are in [AGENTS.md](AGENTS.md).

Requires Go. go.mod pins Go 1.26 (`toolchain go1.26.8`), which the go command downloads automatically.

```sh
make tools        # pinned golangci-lint v2.11.4 and govulncheck v1.8.0 into bin/tools
make all          # local gate: tidy, fmt-check, lint, test
make ci           # full gate: adds vet, coverage ≥ 80 %, integration tests, vuln scan, build
make help         # every target
```

## Planned usage

```sh
make build
bin/yasdef-channel-router serve      # keep running in its own terminal
curl -s http://127.0.0.1:8790/healthz
```

Each Claude Code session gets the shim through a per-session MCP config and
`--dangerously-load-development-channels server:yasdef_channel`. See [spec/channel-shim.md](spec/channel-shim.md).

## Consumers

- `review42_experiments`, experiment E1b: the coordinator sends a second prompt to the running session `implementer_<uuid>`.
