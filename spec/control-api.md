# Control API (v1)

The exact schemas are in [openapi.yaml](../openapi.yaml) at the repository root. This document covers behaviour, errors, and examples.

## Operations

| Operation | Method and path |
|---|---|
| `getHealth` | `GET /healthz` |
| `getAllChannels` | `GET /v1/channels` |
| `requestStatusByChannelId` | `GET /v1/channels/{channelId}/status` |
| `notifyChannelByChannelId` | `POST /v1/channels/{channelId}/notifications` |
| `getNotificationById` | `GET /v1/channels/{channelId}/notifications/{notificationId}` |

The operation names are the `operationId`s in `openapi.yaml`.

## Common rules

- **Base URL:** `http://127.0.0.1:8790`, or whatever `--listen` sets. There's no authentication (decision D-2).
- **Guards against web pages:**
  - Requests whose `Host` isn't `localhost:<port>` or a loopback IP literal with the router's port (`127.0.0.0/8`, for example `127.0.0.1:<port>`, or `[::1]:<port>`) get 403 `forbidden_host`. This blocks DNS rebinding: an IP literal can't be rebound. Any loopback IP is accepted because `--listen` may be any loopback address (operations.md).
  - A POST whose `Content-Type` isn't `application/json` gets 415 `unsupported_media_type`. A browser can't send that content type cross-site without asking permission first, which the router never grants.
  - The router sends no CORS headers.
- **JSON:** responses are `application/json; charset=utf-8`. Request bodies are decoded strictly: unknown fields get 400 `invalid_request`.
- **Timestamps:** RFC 3339 in UTC with millisecond precision, for example `2026-10-04T14:05:09.123Z`.
- **Error envelope**, used for every non-2xx response of the five operations and of the `Host` check. `code` is stable and meant for programs; `message` is for people. A path or method outside the five operations gets Go's plain-text `404` or `405` instead: no caller relies on it, and a mistyped route still fails visibly.

  ```json
  { "error": { "code": "channel_not_found", "message": "channel implementer_… is not connected" } }
  ```

## getHealth: `GET /healthz`

```json
200 { "status": "ok", "version": "v0.1.0", "channels": 1 }
```

## getAllChannels: `GET /v1/channels`

Lists the connected channels, oldest first. A disconnected channel isn't listed; it's removed when its shim disconnects.

```json
200 {
  "channels": [
    { "channelId": "implementer_0d9f…", "connectedAt": "2026-10-04T14:05:01.002Z", "shimPid": 51234 }
  ]
}
```

## requestStatusByChannelId: `GET /v1/channels/{channelId}/status`

Returns 200, or 404 `channel_not_found` if the channel isn't connected.

```json
200 {
  "channelId": "implementer_0d9f…",
  "connectedAt": "2026-10-04T14:05:01.002Z",
  "shimPid": 51234,
  "notifications": { "sent": 1, "written": 1, "failed": 0, "lastWrittenAt": "2026-10-04T14:05:20.305Z" }
}
```

- `sent` counts every notification sent to this channel, `written` and `failed` count those outcomes, and the difference is still awaiting an `ack`.
- The status covers the channel only. Whether the Claude session is busy or idle comes from `claude agents --json`; adding it here is a later candidate.

## notifyChannelByChannelId: `POST /v1/channels/{channelId}/notifications`

Request:

```json
{ "content": "Write your current session name, session ID, and peer address to …/first_session.json …" }
```

- `content` is required and non-empty. The whole request body is at most 64 KiB (413 `content_too_large`).
- It becomes the body of the `<channel source="yasdef_channel">` tag in the session.

Behaviour:
- The router writes the content to the channel's shim immediately and returns **202**. It doesn't wait for the shim. The notification then moves to `written` when the shim acknowledges it, or to `failed`.
- Calls made one after another reach the session in the same order.
- Delivery is at most once. Nothing is retried, and resending is the caller's decision.
- A notification is forwarded at once even while the session is busy. Claude Code then delivers it together with others on the session's next turn.

```json
202 {
  "notificationId": "5f3a9c2e8b1d4e6f0a7b3c9d2e1f4a8b",
  "channelId": "implementer_0d9f…",
  "state": "sent",
  "sentAt": "2026-10-04T14:05:20.301Z",
  "writtenAt": null,
  "failedAt": null,
  "failureReason": null,
  "contentBytes": 214
}
```

| Status | Code | When |
|---|---|---|
| 202 | — | Sent to the shim |
| 400 | `invalid_request` | Malformed JSON, an unknown field, or `content` missing or empty |
| 403 | `forbidden_host` | `Host` isn't loopback |
| 404 | `channel_not_found` | The channel isn't connected |
| 413 | `content_too_large` | The body is over 64 KiB |
| 415 | `unsupported_media_type` | The body isn't `application/json` |
| 502 | `channel_lost` | Writing to the shim failed or didn't finish within the ack timeout (5 s); the channel was removed and the notification is `failed` |

## getNotificationById: `GET /v1/channels/{channelId}/notifications/{notificationId}`

Returns a `Notification`, as in the 202 response above. It returns 404 `notification_not_found` if the ID is unknown, if it belongs to another channel, or if the record was dropped (only the newest 1000 are kept).

States:
- `sent`: waiting for the shim's `ack`.
- `written`: the shim wrote the event to Claude Code. This is the strongest guarantee available, because Claude Code doesn't acknowledge events.
- `failed`, with `failureReason`:
  - `shim_error`: the shim couldn't write the event. If Claude Code had already closed the pipe, the shim exits instead, and the reason is `channel_lost`.
  - `channel_lost`: the link closed before the `ack`.
  - `timeout`: no `ack` within 5 s.

Records outlive their channel, so the state stays readable after a disconnect.

## Error codes

| Code | HTTP | Meaning |
|---|---|---|
| `invalid_request` | 400 | Malformed JSON, unknown field, missing or empty `content` |
| `forbidden_host` | 403 | `Host` header isn't loopback |
| `channel_not_found` | 404 | The channel isn't connected |
| `notification_not_found` | 404 | Unknown, dropped, or belongs to another channel |
| `content_too_large` | 413 | Request body over 64 KiB |
| `unsupported_media_type` | 415 | POST body isn't `application/json` |
| `channel_lost` | 502 | Writing to the shim failed or timed out |
| `internal` | 500 | A bug; logged by the router |

## Examples

```sh
BASE=http://127.0.0.1:8790
curl -s "$BASE/healthz"
curl -s "$BASE/v1/channels"
curl -s "$BASE/v1/channels/implementer_0d9f…/status"
curl -s -X POST -H 'Content-Type: application/json' \
     -d '{"content":"Reply with the single word pong."}' \
     "$BASE/v1/channels/implementer_0d9f…/notifications"
curl -s "$BASE/v1/channels/implementer_0d9f…/notifications/5f3a9c2e8b1d4e6f0a7b3c9d2e1f4a8b"
```
