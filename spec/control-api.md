# Control API (v1)

The exact schemas are in [openapi.yaml](../openapi.yaml) at the repository root. This document covers behaviour, errors, and examples.

## Operations

| Operation | Method and path | Auth | Origin |
|---|---|---|---|
| `getHealth` | `GET /healthz` | none | added: preflight before experiments |
| `getAllChannels` | `GET /v1/channels` | bearer | requested |
| `requestStatusByChannelId` | `GET /v1/channels/{channelId}/status` | bearer | requested |
| `notifyChannelByChannelId` | `POST /v1/channels/{channelId}/notifications` | bearer | requested |
| `getNotificationById` | `GET /v1/channels/{channelId}/notifications/{notificationId}` | bearer | added: Claude Code doesn't acknowledge events, so callers need a way to check the delivery state later |

The operation names are the `operationId`s in `openapi.yaml`.

## Common rules

- **Base URL:** `http://<listen>`, where `listen` comes from `router.json`. The default is `http://127.0.0.1:8790`.
- **Authentication:** every `/v1` request needs `Authorization: Bearer <token>`, with the token read from the router's token file. A missing or wrong token gets 401 `unauthorized`. The router compares tokens in constant time and never logs them.
- **Host check:** requests whose `Host` isn't `127.0.0.1:<port>`, `[::1]:<port>`, or `localhost:<port>` get 403 `forbidden_host`. This blocks DNS rebinding. The router sends no CORS headers.
- **Content type:** request bodies must be `application/json`, otherwise 415 `unsupported_media_type`. Responses are `application/json; charset=utf-8`. Unknown JSON fields get 400 `invalid_request` (strict decoding).
- **Request ID:** the router echoes `X-Request-Id` if the caller sends a valid one (at most 128 characters from `[A-Za-z0-9._-]`); otherwise it generates one. The ID appears in every log line for the request.
- **Timestamps:** RFC 3339 in UTC with millisecond precision, for example `2026-10-03T14:05:09.123Z`.
- **Channel ID format:** `^[A-Za-z0-9_-]{1,128}$`. Anything else gets 400 `invalid_channel_id`.
- **Error envelope**, used for every non-2xx response:

  ```json
  { "error": { "code": "channel_not_connected", "message": "channel implementer_… is disconnected", "requestId": "…" } }
  ```

  `code` is stable and meant for programs. `message` is for people and may change.

## getHealth: `GET /healthz`

Needs no authentication and reveals no channel IDs.

```json
200 { "status": "ok", "version": "v0.1.0", "uptimeSeconds": 42, "channelsReady": 1 }
```

The router returns 503 `{"status": "shutting_down", …}` while it drains.

## getAllChannels: `GET /v1/channels`

| Query parameter | Default | Meaning |
|---|---|---|
| `state` | `all` | Filter: `registered`, `ready`, `disconnected`, or `all` |
| `includeSession` | `false` | Adds `session` and `sessionResolution` to each entry. This costs at most one cached `claude agents --json` call per request. |

The response is `200 { "channels": [ChannelSummary…] }`, sorted by `registeredAt` with the oldest first. It isn't paginated, because the number of channels is limited (`--max-channels`).

```json
{
  "channels": [
    {
      "channelId": "implementer_0d9f…",
      "state": "ready",
      "registeredAt": "2026-10-03T14:05:01.002Z",
      "lastSeenAt": "2026-10-03T14:05:31.010Z",
      "disconnectedAt": null,
      "mcp": { "initialized": true, "clientName": "claude-code", "clientVersion": "2.1.287", "protocolVersion": "2025-11-25" }
    }
  ]
}
```

## requestStatusByChannelId: `GET /v1/channels/{channelId}/status`

| Query parameter | Default | Meaning |
|---|---|---|
| `refreshSession` | `false` | Skip the session cache (1 s TTL) and call `claude agents --json` now. Adds 0.15–0.5 s. |

The response is `200 ChannelStatus`, or 404 `channel_not_found`. A disconnected channel stays visible for `--channel-retention` (15 min).

```json
{
  "channelId": "implementer_0d9f…",
  "state": "ready",
  "registeredAt": "2026-10-03T14:05:01.002Z",
  "lastSeenAt": "2026-10-03T14:05:31.010Z",
  "disconnectedAt": null,
  "mcp": { "initialized": true, "clientName": "claude-code", "clientVersion": "2.1.287", "protocolVersion": "2025-11-25" },
  "shim": { "pid": 51234, "ppid": 51200, "version": "v0.1.0" },
  "notifications": { "accepted": 1, "written": 1, "failed": 0, "pending": 0,
                     "lastNotificationId": "0199a7c2-…", "lastWrittenAt": "2026-10-03T14:05:20.310Z" },
  "session": { "pid": 51200, "sessionId": "5f0c…", "name": "implementer_0d9f…", "kind": "interactive",
               "cwd": "/Users/…/review42_experiments", "status": "idle", "waitingFor": null },
  "sessionResolution": { "resolvedBy": "pid", "checkedAt": "2026-10-03T14:05:30.990Z", "error": null }
}
```

- `session` is copied from the matching `claude agents --json` entry. Known `status` values are `busy`, `waiting`, and `idle`; any other value is passed through unchanged, for compatibility with future Claude Code versions.
- `sessionResolution.resolvedBy` is `pid` (the shim's parent PID matches), `name` (an interactive session's name equals the channel ID), or `none`. With `none`, `session` is null and `error` gives the reason: `no_matching_session`, `claude_cli_not_found`, `claude_cli_failed`, `claude_cli_timeout`, `unparseable_output`, or `disabled`.
- A coordinator can poll this endpoint every second instead of running `claude agents --json` itself. The answer comes from the same source, plus the channel's state.

## notifyChannelByChannelId: `POST /v1/channels/{channelId}/notifications`

Request:

```json
{
  "content": "Write your current session name, session ID, and peer address to …/first_session.json …",
  "meta": { "kind": "prompt", "run_id": "20261003-140501-123456" },
  "waitFor": "written",
  "timeoutMs": 5000
}
```

| Field | Rules |
|---|---|
| `content` | Required. Non-empty, valid UTF-8, at most `--max-content-bytes` (64 KiB). Becomes the body of the `<channel>` tag. |
| `meta` | Optional. At most 16 entries. Keys match `^[A-Za-z0-9_]{1,64}$`: Claude Code silently drops keys with other characters, so the router rejects them with 400 `invalid_meta` rather than losing them. Values are strings of at most 1024 characters. Keys must not use the reserved names (400 `reserved_meta_key`). |
| `waitFor` | `accepted` (default; returns at once) or `written` (waits for the shim's acknowledgement). |
| `timeoutMs` | Only with `waitFor=written`. 1–30000, default 2000. |

| Header | Meaning |
|---|---|
| `Idempotency-Key` | Optional, at most 128 characters from `[A-Za-z0-9._-]`, scoped to the channel. The same key with the same body returns the original notification with **200**, without creating a new one. The same key with a different body gets 409 `idempotency_key_conflict`. Keys are remembered as long as notification records are kept (`--notification-retention`). |

Reserved meta keys are added by the router and passed to Claude: `channel_id` and `notification_id`. Claude Code also adds `source`.

Responses:

| Status | When |
|---|---|
| 202 `Notification` | Created. `state` is the state at response time: `accepted` or `forwarded`, or `written` when waiting succeeded. If the wait times out, the response is still 202 with `"waitTimedOut": true`; poll `getNotificationById` afterwards. |
| 200 `Notification` | An idempotent replay. |
| 400 | `invalid_request`, `invalid_channel_id`, `invalid_content`, `invalid_meta`, `reserved_meta_key` |
| 404 | `channel_not_found` |
| 409 | `channel_not_ready` (the MCP handshake hasn't finished), `channel_not_connected`, `idempotency_key_conflict` |
| 413 | `content_too_large` |
| 415 | `unsupported_media_type` |
| 429 | `too_many_pending` (the per-channel queue is full) |
| 503 | `shutting_down` |

```json
202 {
  "notificationId": "0199a7c2-5b1e-7c3d-9f00-2a6b1c4d5e6f",
  "channelId": "implementer_0d9f…",
  "state": "written",
  "createdAt": "2026-10-03T14:05:20.301Z",
  "forwardedAt": "2026-10-03T14:05:20.303Z",
  "writtenAt": "2026-10-03T14:05:20.305Z",
  "failedAt": null,
  "failureReason": null,
  "contentBytes": 214,
  "contentSha256": "9b1c…",
  "meta": { "kind": "prompt", "run_id": "20261003-140501-123456",
            "channel_id": "implementer_0d9f…", "notification_id": "0199a7c2-…" },
  "idempotencyKey": null,
  "waitTimedOut": false
}
```

**Semantics:**
- **In order, at most once.** Notifications for one channel are written in the order the router accepted them. None is resent automatically.
- **`written` is the end of what the router can observe.** Claude Code doesn't acknowledge events. When a session is busy, Claude Code delivers queued events together on its next turn. Whether to send while the session is `busy` is the caller's choice (Q-5).
- **The response never echoes content.** Use `contentBytes` and `contentSha256` to check what was sent.

## getNotificationById: `GET /v1/channels/{channelId}/notifications/{notificationId}`

Returns `200 Notification` (without `waitTimedOut`), or 404 `notification_not_found`, including after the retention time has passed.

## Error codes

| Code | HTTP | Meaning |
|---|---|---|
| `unauthorized` | 401 | Bearer token missing or wrong |
| `forbidden_host` | 403 | `Host` header isn't loopback |
| `invalid_request` | 400 | Malformed JSON, unknown field, or bad query parameter |
| `invalid_channel_id` | 400 | Channel ID doesn't match the format |
| `invalid_content` | 400 | Content is empty or not valid UTF-8 |
| `invalid_meta` | 400 | Too many keys, a bad key, or a value too long |
| `reserved_meta_key` | 400 | The caller used `channel_id`, `notification_id`, or `source` |
| `channel_not_found` | 404 | Unknown channel ID, or its record was removed after retention |
| `notification_not_found` | 404 | Unknown notification ID, or its record expired |
| `channel_not_ready` | 409 | Link is up, but the MCP handshake hasn't finished |
| `channel_not_connected` | 409 | The channel is disconnected |
| `idempotency_key_conflict` | 409 | The same key was used with a different body |
| `content_too_large` | 413 | Content exceeds `--max-content-bytes` |
| `unsupported_media_type` | 415 | The request body isn't `application/json` |
| `too_many_pending` | 429 | The per-channel queue is full |
| `shutting_down` | 503 | The router is draining |
| `internal` | 500 | A bug; the router logs it with the request ID |

## Examples

```sh
STATE=~/.yasdef/channel_router
BASE="http://$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["listen"])' $STATE/router.json)"
TOKEN="$(cat $STATE/token)"

curl -s "$BASE/healthz"
curl -s -H "Authorization: Bearer $TOKEN" "$BASE/v1/channels?state=ready"
curl -s -H "Authorization: Bearer $TOKEN" "$BASE/v1/channels/implementer_0d9f…/status"
curl -s -X POST -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
     -H 'Idempotency-Key: e1b-20261003-140501-prompt2' \
     -d '{"content":"Reply with the single word pong.","waitFor":"written","timeoutMs":5000}' \
     "$BASE/v1/channels/implementer_0d9f…/notifications"
```
