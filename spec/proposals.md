# Proposals

Ideas that aren't decided yet. Each one records the problem, what was found, and what adopting it would change in the spec. A proposal becomes a decision (D-n in [README.md](README.md)) only when the user adopts it.

## P-1: ship the shim as an approved plugin channel (no development-channels warning)

- **Status:** proposed 2026-11-13, deferred. Raised in `review42_experiments` while planning a hidden reviewer (after E2b). Until it's adopted, sessions that use the channel stay interactive, with a person to confirm the warning.
- **Problem:** a session gets our channel only through `--dangerously-load-development-channels server:yasdef_channel`, and that flag shows a full-screen warning on every launch. Someone has to confirm it, so a session without a person, such as a background session (`claude --bg`), can't have the channel. In E2b the reviewer therefore had to be a visible Terminal window, although its forks already ran in the background.
- **Finding** (Claude Code 2.1.323, the channel registration check in the binary; not yet tested):
  - A `server:` entry registers only with the development flag, so always with the warning.
  - A plugin channel, `--channels plugin:<name>@<marketplace>`, registers without the flag when both hold:
    - the plugin was installed from a marketplace (otherwise it's skipped as "from an unknown source");
    - it's listed in `allowedChannelPlugins` in managed settings. When that key is set, it replaces Anthropic's default allowlist.
  - Managed settings don't switch channels off for claude.ai individual plans. `channelsEnabled` is required for Team/Enterprise plans and Console accounts. The setting's own description says `allowedChannelPlugins` requires `channelsEnabled: true`, so set both.
  - On macOS, managed settings live in `/Library/Application Support/ClaudeCode/managed-settings.json` (root-owned; a `managed-settings.d` drop-in folder is also read).
- **Proposal:**
  1. A plugin folder in this repository (for example `plugin/`): `.claude-plugin/plugin.json`, and `.mcp.json` declaring the server `yasdef_channel`, which runs this binary's `channel` subcommand. A local marketplace (`.claude-plugin/marketplace.json`) lists it. The binary itself doesn't change.
  2. Install once: `claude plugin marketplace add <path>`, then `claude plugin install yasdef-channel@<marketplace>`.
  3. Managed settings, written once by an admin: `{"channelsEnabled": true, "allowedChannelPlugins": [{"plugin": "yasdef-channel", "marketplace": "<marketplace>"}]}`.
  4. Launch: `claude --channels plugin:yasdef-channel@<marketplace> …`, interactive or `--bg`, with no dialog.
- **Open questions:**
  - **Channel ID per session:** a plugin's `.mcp.json` is shared by every session. Options: an environment variable expanded in `.mcp.json` (`${YASDEF_CHANNEL_ID}`), or a plugin option set per session through `--settings`. Does the environment reach a `--bg` session, which the background service starts?
  - **Scope:** an installed plugin loads in every session, so the shim would start, and fail to register, everywhere. Install it disabled and enable it per session (`--settings '{"enabledPlugins": {"yasdef-channel@<marketplace>": true}}'`)?
  - **Background sessions:** do `--bg` sessions register channels at all? In M0, E-7, `-p` sessions dropped development channels.
  - **Side effects:** a managed settings file applies to the whole machine, needs admin rights, and replaces the default channel allowlist.
- **If adopted, the spec changes:**
  - a new decision D-n;
  - README.md: the out-of-scope item "Claude Code's allowlisted `--channels` mode" moves into scope;
  - channel-shim.md §1.1: the registration and launch recipe;
  - operations.md: install, managed settings, launch, troubleshooting;
  - quality.md: a smoke test without the warning, interactive and `--bg`.
- **Alternative without a channel** (also untested): to give a background session its next prompt, stop it while it's idle (`claude stop <id>`) and continue it with `claude --bg --resume <session-id> -- "<prompt>"`. This bypasses the router.

## P-2: report the Claude session's state with the channel

- **Status:** proposed 2026-11-14 by the user, not yet decided. It brings back, in simpler form, the best-effort session status of spec v0.1 (commit `117b0a0`), which v0.2 removed ("Changes from v0.1" in README.md).
- **Scope:** the session's **state only**: what `claude agents --json` reports about the session behind a channel. Not results, and not whether the session's work is finished.
- **Problem:** to know whether a session is `busy`, `idle` or `waiting`, every coordinator runs `claude agents --json` itself, about once a second, and matches the entry to its session on its own. The `review42_experiments` coordinators do this for every run (E1b, E2, E2b). A Go coordinator, for example in yasdef-cli, would have to do it again. The router already knows each channel. It can answer for the session too, from one cached call shared by all callers.
- **What `claude agents --json` reports** (Claude Code 2.1.323, observed in E1b, E2 and E2b):
  - Interactive entries have `pid`, `cwd`, `kind`, `startedAt` (epoch ms), `sessionId`, `name` and `status`: `busy`, `idle`, or `waiting` with `waitingFor`, for example `"dialog open"`.
  - Background entries (`kind: background`) have `id` and `state` (`starting`, `working`, `blocked`, `done`, `failed`…). While their process runs, they also have `pid` and `status`.
  - A just-started session was once listed without `status`.
  - One call takes 0.15–0.5 s. The command's help calls it "for scripting", but its fields aren't documented.
- **Proposal:**
  - **API:** `requestStatusByChannelId` gains two fields. The change is additive, as invariant 7 prefers, and the HTTP status stays 200 even when the session can't be resolved:

    ```json
    "session": { "pid": 92900, "sessionId": "e4c130d6-…", "name": "reviewer_…", "kind": "interactive",
                 "status": "idle", "state": null, "waitingFor": null, "startedAt": "2026-11-13T09:27:38.876Z" },
    "sessionResolution": { "resolvedBy": "pid", "observedAt": "2026-11-13T09:27:48.030Z", "error": null }
    ```

    - Fields are copied from the matching entry as observed. Unknown values are passed through. A missing field is `null`, never guessed (invariant 3).
    - `startedAt` is converted to the API's RFC 3339 format.
    - `observedAt` says when the `claude agents --json` call ran.
  - **Matching:** first, an entry whose `pid` is the shim's parent PID (`resolvedBy: "pid"`). Otherwise, an interactive entry whose `name` equals the channel ID (`resolvedBy: "name"`), which is the recommended naming. Otherwise `resolvedBy: "none"`, `session: null`, and an `error` reason: `no_matching_session`, `claude_cli_not_found`, `claude_cli_failed`, `claude_cli_timeout` or `unparseable_output`. The shim reports its parent PID in `hello` (`"ppid": …`).
  - **Freshness:** a session resolver in the router calls `claude agents --json` at most once per second. Results are cached for 1 s, only one call runs at a time, and a call times out after 5 s, as in v0.1.
  - **Configuration:** `serve --claude-bin` (default `claude` from `PATH`). This matters when the router doesn't run from a login shell.
- **Not part of it:**
  - deciding that a session's work is done;
  - results or replies from the session;
  - holding notifications until the session is idle;
  - sessions without a channel, such as the forks of `review42_experiments` E2b: callers still read those from `claude agents --json`.
- **Open questions:**
  - Is the shim's parent process the Claude Code session process, for interactive and background sessions alike? That's needed for `resolvedBy: "pid"`. Check `ps -o ppid= -p <shimPid>` against the session's `pid` in the next run.
  - Should `getAllChannels` offer the same, behind a query parameter as in v0.1 (`includeSession`)?
  - Which fields of `claude agents --json` should the API treat as its contract, given that the format isn't documented?
- **If adopted, the spec changes:**
  - README.md: FR-3, a new decision D-n, and the out-of-scope item "Claude session status … in `requestStatusByChannelId`" moves into scope;
  - control-api.md and openapi.yaml: the two new fields and the error reasons;
  - architecture.md: the session resolver and an `internal/session` package;
  - channel-shim.md §2: `hello` gains `ppid`;
  - operations.md: `--claude-bin`, and troubleshooting for `claude_cli_not_found`;
  - quality.md: resolver tests with a fake `claude` script.
