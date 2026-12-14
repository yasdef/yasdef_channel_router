# Control API (v1)

The exact schemas are in [openapi.yaml](../openapi.yaml) at the repository root. This document covers behaviour, errors, and examples, and the [control socket](#control-socket) that the client commands use.

## Operations

| Operation | Method and path |
|---|---|
| `getHealth` | `GET /healthz` |
| `getAllChannels` | `GET /v1/channels` |
| `requestStatusByChannelId` | `GET /v1/channels/{channelId}/status` |
| `subscribeToEventsByChannelId` | `GET /v1/channels/{channelId}/events` |
| `notifyChannelByChannelId` | `POST /v1/channels/{channelId}/notifications` |
| `getNotificationById` | `GET /v1/channels/{channelId}/notifications/{notificationId}` |

The operation names are the `operationId`s in `openapi.yaml`.

## Common rules

- **Base URL:** `http://127.0.0.1:8790`, or whatever `--listen` sets. There's no authentication (decision D-2).
- **Guards against web pages:**
  - Requests whose `Host` isn't `localhost:<port>` or a loopback IP literal with the router's port (`127.0.0.0/8`, for example `127.0.0.1:<port>`, or `[::1]:<port>`) get 403 `forbidden_host`. This blocks DNS rebinding: an IP literal can't be rebound. Any loopback IP is accepted because `--listen` may be any loopback address (operations.md).
  - A POST whose `Content-Type` isn't `application/json` gets 415 `unsupported_media_type`. A browser can't send that content type cross-site without asking permission first, which the router never grants.
  - The router sends no CORS headers.
- **JSON:** responses are `application/json; charset=utf-8`, except the event stream of `subscribeToEventsByChannelId` once it has started. Request bodies are decoded strictly: unknown fields get 400 `invalid_request`.
- **Timestamps:** RFC 3339 in UTC with millisecond precision, for example `2026-10-04T14:05:09.123Z`.
- **Error envelope**, used for every non-2xx response of the six operations and of the `Host` check. `code` is stable and meant for programs; `message` is for people. A path or method outside the six operations gets Go's plain-text `404` or `405` instead: no caller relies on it, and a mistyped route still fails visibly.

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

Returns the channel and the state Claude Code reports for the session behind it ([P-2](feature_design/p-2-session-state.md)). Returns 200, or 404 `channel_not_found` if the channel isn't connected, including when it disconnects while the request waits.

```json
200 {
  "channelId": "implementer_0d9f…",
  "connectedAt": "2026-10-04T14:05:01.002Z",
  "shimPid": 51234,
  "notifications": { "sent": 1, "written": 1, "failed": 0, "lastWrittenAt": "2026-10-04T14:05:20.305Z" },
  "session": {
    "pid": 51200,
    "sessionId": "e4c130d6-0b1a-4c55-9d0e-2f6a8b7c9d10",
    "name": "implementer_0d9f…",
    "kind": "interactive",
    "status": "idle",
    "state": null,
    "waitingFor": null,
    "startedAt": "2026-10-04T14:04:58.876Z"
  },
  "sessionResolution": { "resolvedBy": "pid", "observedAt": "2026-10-04T14:05:24.030Z", "error": null }
}
```

- `sent` counts every notification sent to this channel, `written` and `failed` count those outcomes, and the difference is still awaiting an `ack`. The counters are read after the session lookup, so they are current when the response is sent.
- `session` is the `claude agents --json` entry whose `pid` is the shim's parent process (D-14). The session ID, name and channel ID are not used for matching, so `/clear`, `/resume` and `/rename` need no special handling.
- A matched `session` always has all eight fields. `pid` is an integer, any other field the CLI omits is `null`, and `kind`, `status`, `state` and `waitingFor` are passed through as strings, known or not. `startedAt` is when the process started; `/clear` doesn't change it.
- `sessionResolution.observedAt` is when that `claude agents --json` call started. `resolvedBy` is `pid` with `error: null`, or `none` with `session: null` and one of these errors:

  | `error` | When |
  |---|---|
  | `no_matching_session` | The call succeeded and no entry has the parent's PID. It doesn't prove the session exited |
  | `claude_cli_not_found` | `--claude-bin` doesn't exist or isn't on the router's `PATH` |
  | `claude_cli_failed` | It couldn't be started for another reason, or didn't exit with status 0 |
  | `claude_cli_timeout` | It didn't finish within 5 s |
  | `unparseable_output` | Its output can't be parsed. Every channel then reports it |

  These are values inside a 200, not API error codes. A failed lookup never falls back to an earlier session.
- `idle` doesn't mean the work is done, and a matched session doesn't prove that Claude Code accepted the server as a channel.

**Latency.** Lookups are shared: at most one `claude agents --json` call runs at a time, calls start at least 1 s apart, and a result is reused for 1 s. A channel only gets a result from a call that started after it registered. A status read therefore usually takes one call (0.1–0.5 s observed), plus up to 1 s for a new channel. With a hanging CLI it can take about 6 s, or about 12 s for a channel that registered during that call. To check only that a channel is connected, use `getAllChannels`: it never waits for the CLI, and neither do the other operations except `subscribeToEventsByChannelId`.

## subscribeToEventsByChannelId: `GET /v1/channels/{channelId}/events`

Follows the same observation as `requestStatusByChannelId`, as a [server-sent event](https://html.spec.whatwg.org/multipage/server-sent-events.html) stream ([P-2](feature_design/p-2-session-state.md)). The response starts once the first observation exists, with the same wait as a status read. Until then an error is ordinary JSON: 404 `channel_not_found` if the channel isn't connected or disconnects meanwhile.

Then: 200, `Content-Type: text/event-stream`, `Cache-Control: no-cache`. Each event is one `data` line holding the `session` and `sessionResolution` fields, followed by a blank line, with no event name and no ID:

```text
data: {"session":{"pid":51200,"sessionId":"e4c130d6-…","name":"implementer_0d9f…","kind":"interactive","status":"busy","state":null,"waitingFor":null,"startedAt":"2026-10-04T14:04:58.876Z"},"sessionResolution":{"resolvedBy":"pid","observedAt":"2026-10-04T14:05:21.011Z","error":null}}

```

- The first event is the current observation.
- A later event is sent when any `session` field, `resolvedBy` or `error` differs from the last event on the stream. A newer `observedAt` alone sends nothing.
- The router samples about once a second while a stream is open, so a change shorter than that can go unseen. A caller waiting for a `busy` → `idle` turn needs a timeout.
- Nothing is replayed, and `Last-Event-ID` is ignored.
- A stream sends nothing while nothing changes, possibly for minutes, and there is no heartbeat. Don't put a read or whole-request timeout on it (in Go, no `http.Client.Timeout`; in Python, no socket `timeout`). Bound it with a context or cancel it yourself. The router ends a stream by ending the response body.
- The stream ends without a final event when the channel disconnects or the router stops. A stream belongs to one registration: if the same channel ID registers again, a new subscription sees it. On reconnect the caller gets the current observation, a 404, or a refused connection if the router stopped.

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

## Control socket

The client commands (`session start`, `session resume`, `notify`) reach the router through `control.sock`, a Unix socket in the link socket's directory, mode 0600 inside the 0700 directory ([P-3a](feature_design/p-3a-session-lifecycle.md), D-15). It carries the link codec's frames: one JSON object per line, each at most 1 MiB. The HTTP API and `openapi.yaml` are unaffected: both doors call the same router code.

Each connection carries one request:

```
client → {"type":"request","op":"notify","channelId":"reviewer","content":"Review the diff."}
router → {"type":"event","body":{"notificationId":"5f3a…","channelId":"reviewer","state":"sent",…}}
router → {"type":"result","body":{"notificationId":"5f3a…","channelId":"reviewer","state":"written",…}}
router closes the connection
```

- The client sends one `request` frame with `op`, and `channelId`, `content` and `ifFirst` where the op needs them. The router answers zero or more `event` frames, then one `result` or `error` frame, and closes the connection. A connection that ends before the `result` or `error` frame leaves the outcome unknown.
- `body` is the JSON object the HTTP API returns for the same data, built by the same code. The one exception is `notify` with `ifFirst`, whose `result` may carry `body: null` (below).
- An `error` frame carries a code from [Error codes](#error-codes) and a message for people: `{"type":"error","code":"channel_not_found","message":"channel reviewer is not connected"}`.
- `content` is at most 64 KiB (`content_too_large`).
- The router stops waiting on a request when the client closes its end, sends another frame, or `serve` shuts down, and then closes the connection without a final frame. A notification still settles as usual and stays readable through `getNotificationById`. A client keeps its end open until it has read the final frame: the router can't tell a half-close of the client's write side (as `nc -U` does when its input ends) from a close, so after one only the answers that need no wait (`channels`, and errors) still arrive.

| Op | Fields | Frames | Errors |
|---|---|---|---|
| `channels` | — | `result`: the channel list, as `getAllChannels` | — |
| `wait_channel` | `channelId` | `result`: the channel's list entry, once it is registered. It waits as long as the client does | `invalid_request` for a missing or invalid ID |
| `status` | `channelId` | `result`: the channel's status, as `requestStatusByChannelId`, with the same wait for the session observation | `channel_not_found` |
| `notify` | `channelId`, `content`, and optionally `ifFirst` | `event`: the `Notification` once the frame is written to the shim, as the 202 body. It may already be `written` or `failed` (a fast ack), and is then the outcome if the connection ends before the `result`. `result`: the `Notification` once it is `written` or `failed`, within the ack timeout. With `"ifFirst":true`, a channel that has already had a notification (through either door) answers `result` with `body: null` at once, and nothing is sent | `channel_not_found`, `content_too_large`, `channel_lost`, `invalid_request` |

`ifFirst` is claimed atomically per channel: of concurrent `ifFirst` requests to a channel without notifications, exactly one is sent and the others get `body: null`. A claimed request counts as the channel's first even if it then fails, so nothing is sent again. Other ops ignore `ifFirst`. The `notify` command uses it for its tools hint ([operations.md](operations.md#notify-a-client-command)).

A frame that can't be decoded (including one over 1 MiB), a first frame that isn't a `request`, an unknown op, a missing `channelId`, or empty `content` is `invalid_request`. Each request is logged with its `op`, `channel_id`, `outcome` and `duration`; content never is.

## Examples

```sh
BASE=http://127.0.0.1:8790
curl -s "$BASE/healthz"
curl -s "$BASE/v1/channels"
curl -s "$BASE/v1/channels/implementer_0d9f…/status"
curl -sN "$BASE/v1/channels/implementer_0d9f…/events"
curl -s -X POST -H 'Content-Type: application/json' \
     -d '{"content":"Reply with the single word pong."}' \
     "$BASE/v1/channels/implementer_0d9f…/notifications"
curl -s "$BASE/v1/channels/implementer_0d9f…/notifications/5f3a9c2e8b1d4e6f0a7b3c9d2e1f4a8b"
```
