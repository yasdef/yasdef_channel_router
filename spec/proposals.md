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

## P-3: the coordinator's building blocks in the router, in Go

- **Status:** proposed 2026-11-15 by the user, not yet decided. It builds on P-2: the session lookup is shared.
- **Idea:** the router binary also provides the generic building blocks of a coordinator. `review42_experiments` wrote them in Python for E1b–E2c (`run_experiment.py`, `run_e1b.py`, `run_e2.py`, `run_e2b.py`, `run_e2c.py`). A coordinator in any language, a shell script, yasdef-cli or overmind could then use them from one tool instead of writing them again.
- **The Python code is the source of process knowledge.** It shows what works, and what each step has to watch out for. The results recorded in `review42_experiments/TODO.md` are the evidence.
- **The building blocks, with their Python reference and what the runs taught.** All Python references are in `review42_experiments`.
  - **Start a visible session.**
    - What it does: opens a Terminal window that runs `cd <dir> && exec [/usr/bin/env K=V…] claude --model <m> [flags…] -- "<prompt>"`.
    - Python: `run_experiment.py` `open_session` (osascript `do script`); `run_e2.py` `channel_args`; `run_e1b.py` `write_mcp_config`.
    - Lessons:
      - The prompt goes after `--`, because some flags take several values.
      - A session with the channel shows the warning, and `claude agents` lists it only after the warning is confirmed (8.3 s after launch in E1b).
      - Settings for one session go through `env`, for example `CLAUDE_CODE_ENABLE_TODO_TOOLS=1`.
      - macOS asks once whether the launching app may control Terminal.
  - **Start a background session.**
    - What it does: `claude --bg [--resume <id> --fork-session] --name <n> --permission-mode auto -- "<prompt>"`, then reads `backgrounded · <id> · <name>` from the output.
    - Python: none yet. In E2b and E2c the reviewer started forks through Bash, following the `fork-tasks` skill.
    - Lessons:
      - No window and no warning, so also no channel until P-1.
      - The first call also starts Claude Code's background service and took 7.8 s; later calls took 3–7 s.
  - **Find the session in `claude agents`.**
    - What it does: one `claude agents --json` call per tick, shared by every watcher. A new interactive session is matched by `kind`, `name`, `cwd` and `startedAt` ≥ the launch time, then followed by `pid`. Three missed polls in a row mean the session has exited.
    - Python: `run_e1b.py` `list_agents` and `SessionWatcher` (`poll`, `_find`); `run_e2.py` `Fleet`.
    - Lessons:
      - A call takes 0.15–0.5 s.
      - Interactive entries have `status`. Background entries have `state`, plus `pid` and `status` while their process runs.
      - A just-started session can be listed without `status`.
  - **Wait for busy → idle.**
    - What it does: triggers on the first `idle` seen after a `busy`. `waiting` (with `waitingFor`) is not idle. There's a timeout.
    - Python: `run_e1b.py` `wait_for_first_turn`; `run_e2.py` `Focus`.
    - Lessons:
      - Idle means the turn ended, not that the work is done: a session is also idle while it waits for a peer or a fork.
      - A session stays `busy` while its background subagents run.
  - **Wait for quiet.**
    - What it does: waits until every watched session is `idle` and no fork is `starting`, `working` or `blocked`, for N s (120 in the experiments), with a maximum duration.
    - Python: `run_e2.py` `observe`; `run_e2b.py` `fork_active` and `ACTIVE_FORK_STATES`.
    - Lessons: the end is noticed N s late, and a pause longer than N ends the wait too early.
  - **Push a prompt and confirm `written`.**
    - What it does: channel status 200, then one POST, then polls the notification until `written` or `failed`. Never resends.
    - Python: `run_e1b.py` `deliver_prompt` (and `router_call`, which turns proxies off).
    - Lessons: inside the router this becomes an internal call instead of HTTP. `written` is as far as anything can be observed (invariant 3).
  - **Watch forks by `state`.**
    - What it does: logs every new entry in the workspace after the run starts, its `state` changes, and when it disappears. Forks are recognized by a name pattern. It warns when one turns `blocked`.
    - Python: `run_e2.py` `Fleet._track_others`; `run_e2b.py` `ForkFleet`; `run_e2c.py` `SkillForkFleet`.
    - Lessons:
      - A fork waiting for a reply shows `status: idle` but `state: working`.
      - `state` is Claude Code's guess from the wording of the last message: a question at the end gives `blocked`.
      - A stopped fork disappears from the list.
      - Fork names are the caller's convention (`fixN_<uuid>` in E2b, `<orchestrator>-fork-<task id>` in the skill), so the pattern is a parameter.
  - **Stop sessions.**
    - What it does: `claude stop <id>` for background sessions that are still listed. Their conversations are kept.
    - Python: `run_e2b.py` `stop_forks`; `run_e2c.py` `stop_remaining_forks`.
    - Lessons: interactive windows have no stop command; the operator types `/exit`.
  - **Write the timeline.**
    - What it does: one line per change, in RFC 3339 UTC with milliseconds (the API's format), to a file and to the console.
    - Python: `run_e1b.py` `Timeline` and `SessionWatcher._note`.
    - Lessons: logging only changes keeps a once-a-second poll readable.
  - **Preflight.**
    - What it does: checks that the binary exists, `/healthz` answers `ok`, `MCP_PROTOCOL_NEGOTIATION` is unset, `claude` is on `PATH`, and the system is macOS.
    - Python: `run_e1b.py` `preflight`.
  - **Check the shim's parent process.**
    - What it does: compares the shim's parent PID with the session's `pid`.
    - Python: `run_e2c.py` `check_shim_parent`.
    - Lessons: this answers P-2's open question.
- **Possible shapes:**
  1. **Client subcommands of the same binary** (D-1), for example `yasdef-channel-router session start|wait|list|stop`, `notify --wait-written` and `watch`. They talk to the running router over HTTP and to `claude` directly. A coordinator (a shell script, yasdef-cli, overmind, Python) combines them. This adds no new attack surface to the daemon. The out-of-scope "`ctl` client subcommand" grows into this.
  2. **A run file:** `yasdef-channel-router run <scenario>` carries out a declarative scenario (launch, wait, notify, observe, stop) with the building blocks above, and writes the timeline. E1b–E2c would become scenario files holding their prompts, with no code per experiment.
  3. **Server-side:** the daemon itself starts and tracks sessions behind new HTTP endpoints. It's the most convenient for callers, but any local process could then start Claude sessions in `--permission-mode auto` through the API. The current security model (D-2, NFR-1) doesn't cover that.

  Claude's recommendation: shape 1 first, shape 2 on top of it, and not shape 3.
- **Not part of it:**
  - deciding that work is done, or reading results: state only, as in P-2;
  - each experiment's prompts and order of steps, which stay with whoever runs a scenario;
  - the protocol inside the sessions (the `fork-tasks` skill).
- **Open questions:**
  - **Linux:** visible sessions use Terminal.app and osascript, which exist only on macOS. Background sessions work on both. Support visible sessions on macOS only at first?
  - **Run-file format,** for shape 2: JSON (standard library) or YAML (a new dependency, which needs approval).
  - **Where scenarios and prompts live:** in this repository as examples, or with the projects that use them.
  - **Acceptance:** the Go building blocks reproduce the E1b, E2b and E2c timelines (the same events in the same order). Then the Python scripts retire.
  - **Scope:** today the router's purpose is transport: pushing prompts into running sessions. This would also make it the toolkit for launching and watching sessions. The alternative considered was putting the building blocks into yasdef-cli (Go, which has an `orchestrate` proof of concept) and keeping the router to transport only. The user prefers the router.
- **If adopted, the spec changes:**
  - README.md: purpose and scope (launching and watching sessions), the glossary (session, fork, scenario, timeline), new FRs, a decision D-n, and the out-of-scope item "`ctl` client subcommand" moves into scope;
  - architecture.md: packages such as `internal/session` (P-2's lookup, launching, watching) and `internal/coordinator` (waits, observation, timeline), plus new subcommands in `cmd/`;
  - operations.md: the subcommands, macOS's Terminal automation permission, the `claude` path;
  - quality.md: tests with a fake `claude` and a fake `osascript`, as the Python scratch tests did;
  - implementation_plan.md: new milestones, M7 onwards;
  - AGENTS.md: the package layout;
  - control-api.md and openapi.yaml: only for shape 3.

## P-4: a detached mode for the router (`serve --detach`)

- **Status:** proposed 2026-11-15 by the user, not yet decided.
- **Need:** start the router from a terminal (later, with P-3, together with a coordinator run), then close that terminal or keep using it. The operator still starts the router by hand. Starting at login was considered and isn't wanted: no launchd or systemd service.
- **Today, without a code change** (checked against the code, not tested):
  - **Why it works:** `serve` handles only SIGINT and SIGTERM, with a graceful shutdown (`signal.NotifyContext`, `cmd/yasdef-channel-router/serve.go:45`). It doesn't handle SIGHUP, the signal a closing terminal sends. A process started under `nohup` begins with SIGHUP ignored, and Go keeps that ignore for every signal the program doesn't `Notify`. So the router survives the terminal closing.
  - **Recipe (zsh):** `nohup bin/yasdef-channel-router serve --log-format text > bin/router.log 2>&1 < /dev/null &!`. In bash, end with `& disown`.
    - Check it: `curl -s http://127.0.0.1:8790/healthz`.
    - Stop it: `pkill -TERM -f 'yasdef-channel-router serve'`.
    - Alternative: `screen -dmS router bin/yasdef-channel-router serve --log-format text`, and reattach with `screen -r router`.
  - **Drawbacks:**
    - the operator has to remember the recipe;
    - there's no PID file, so stopping depends on matching the command line;
    - the log goes wherever the operator points it.
- **Proposal:**
  - **`serve --detach`:**
    - The process starts itself again as a child in a new session (`os/exec` with `SysProcAttr.Setsid`; Go can't `fork` without `exec`). The child gets the same flags without `--detach`, stdin from `/dev/null`, and stdout and stderr written to a log file.
    - The log file is `--log-file`, by default `~/.yasdef/channel_router/router.log`, mode 0600.
    - The parent waits, with a timeout, until the child's `/healthz` answers. Then it prints the child's PID, the listen address and the log path, and exits 0.
    - If the child fails, for example the port is in use or a flag is invalid, the parent prints the reason from the log and exits with the child's exit code.
  - **`yasdef-channel-router stop`:**
    - Sends SIGTERM to the router, then waits, with a timeout, until `/healthz` stops answering and the socket is gone.
    - Exit codes: 0 stopped, 1 not running, 2 timed out or invalid flags.
    - It finds the router through a PID file (`~/.yasdef/channel_router/router.pid`, mode 0600, written by the detached child and removed on a clean shutdown), or through a PID that `/healthz` reports.
  - **Optional `yasdef-channel-router status`:** `/healthz` plus the PID.
- **Not part of it:** starting at login and restarting after a crash (launchd, systemd).
- **Relation to P-3:** a coordinator run (`run <scenario> --detach`) would detach the same way, with its timeline as the log.
- **Open questions:**
  - **How `stop` finds the router:** a PID file or the PID in `/healthz` (`{"status":"ok", "pid": …}`)? A PID file can go stale after a crash, and the PID may then belong to another process. `/healthz` works only while the router answers.
  - **The log file:** append or truncate at start? Any size limit? The router doesn't rotate its log.
  - **Is `stop` needed at all,** or is a documented `kill`/`pkill` enough?
  - **Where the log goes:** next to the socket in `~/.yasdef/channel_router` (mode 0700), or elsewhere?
- **If adopted, the spec changes:**
  - README.md: a decision D-n, and D-1's list of subcommands (`stop`, perhaps `status`);
  - operations.md:
    - the `--detach` and `--log-file` flags;
    - Files: the log file and the PID file next to the socket (today it says "Nothing else is written");
    - exit codes for `stop`;
    - a "Run detached" section;
  - control-api.md and openapi.yaml: only if `/healthz` gains the PID (an additive change);
  - quality.md and the integration tests: start detached, check health, stop;
  - implementation_plan.md: a milestone.
