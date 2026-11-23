# Quick demo

Push a prompt into a live Claude Code session by hand. You need a signed-in Claude Code and three terminals, all in the repository root.

**1. Build and start the router** (terminal A, leave it running):

```sh
make build
bin/yasdef-channel-router serve --log-format text
```

**2. Write the session's MCP config** (terminal C). It goes in `bin/`, which git ignores:

```sh
cat > bin/demo-mcp.json <<EOF
{"mcpServers": {"yasdef_channel": {
  "command": "$PWD/bin/yasdef-channel-router",
  "args": ["channel"],
  "env": {"YASDEF_CHANNEL_ID": "demo"}}}}
EOF
curl -s http://127.0.0.1:8790/healthz     # {"status":"ok",…,"channels":0}
```

**3. Start the session** (terminal B):

```sh
claude --name demo --mcp-config "$PWD/bin/demo-mcp.json" \
  --dangerously-load-development-channels server:yasdef_channel -- "Say hi"
```

Choose **I am using this for local development** in the warning, and wait until Claude has answered "Say hi". Terminal A logs `channel registered`. The notice line `server:yasdef_channel · no MCP server configured with that name` is normal.

**4. Send a prompt** (terminal C):

```sh
curl -s http://127.0.0.1:8790/v1/channels/demo/status     # 200, with "session":{"pid":…,"status":"idle",…}
curl -s -X POST -H "Content-Type: application/json" \
  -d '{"content":"Reply with the single word pong."}' \
  http://127.0.0.1:8790/v1/channels/demo/notifications    # 202, prints a notificationId
curl -s http://127.0.0.1:8790/v1/channels/demo/notifications/<notificationId>   # "state":"written"
```

The status names terminal B's Claude Code process and its state. If `session` is `null`, `sessionResolution.error` says why (spec/control-api.md).

Without any typing, terminal B shows `← yasdef_channel: Reply with the single word pong.` and Claude answers "pong". `written` means the shim wrote the event to Claude Code; Claude Code doesn't acknowledge it, so the session window is the confirmation.

**5. Shut down**, in this order:

1. Terminal B: `/exit`. The router logs `channel removed`.
2. Terminal A: Ctrl-C. The router logs `router stopped` and removes its socket.
3. Terminal C: `rm bin/demo-mcp.json`.
