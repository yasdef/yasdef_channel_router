# Proposals

Each proposal records the problem, the evidence and the proposed changes. Its status distinguishes open questions from choices the user has adopted. Adopted decisions are recorded in [README.md](README.md).

When a proposal moves into design, copy the [feature design template](feature_design/TEMPLATE.md) to `feature_design/p-N-short-title.md` and link it from the proposal entry. Each design covers one proposal. Deferred proposals stay in this register until work on them resumes.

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

- **Status:** proposed 2026-11-14 by the user, in design since 2026-11-22: [feature design](feature_design/p-2-session-state.md), reviewed 2026-11-22 and planned as [M7](implementation_plan.md#m7--p-2-session-state-with-the-channel). On 2026-11-22 the user chose matching by the shim's parent PID only, replacing matching by session ID and name. It brings back, in simpler form, the best-effort session status of spec v0.1 (commit `117b0a0`), which v0.2 removed ("Changes from v0.1" in README.md).
- **Scope:** the session's **state only**: what `claude agents --json` reports about the session behind a channel. Not results, and not whether the session's work is finished.
- **Problem:** to know whether a session is `busy`, `idle` or `waiting`, every coordinator runs `claude agents --json` itself, about once a second, and matches the entry to its session on its own. The `review42_experiments` coordinators do this for every run (E1b, E2, E2b). A Go coordinator, for example in yasdef-cli, would have to do it again. The router already knows each channel. It can answer for the session too, from one cached call shared by all callers.
- **What `claude agents --json` reports** (Claude Code 2.1.323, observed in E1b, E2 and E2b):
  - Interactive entries have `pid`, `cwd`, `kind`, `startedAt` (epoch ms), `sessionId`, `name` and `status`: `busy`, `idle`, or `waiting` with `waitingFor`, for example `"dialog open"`.
  - Background entries (`kind: background`) have `id` and `state` (`starting`, `working`, `blocked`, `done`, `failed`…). While their process runs, they also have `pid` and `status`.
  - A just-started session was once listed without `status`.
  - One call takes 0.15–0.5 s. The command's help calls it "for scripting", but its fields aren't documented.
- **Proposal:**
  - Every 200 response from `GET /v1/channels/{channelId}/status` includes `session` and `sessionResolution`. The same response gives the coordinator either the observed session state or the reason lookup failed. A disconnected channel still returns 404.

    ```json
    "session": { "pid": 92900, "sessionId": "e4c130d6-…", "name": "reviewer_…", "kind": "interactive",
                 "status": "idle", "state": null, "waitingFor": null, "startedAt": "2026-11-13T09:27:38.876Z" },
    "sessionResolution": { "resolvedBy": "pid", "observedAt": "2026-11-13T09:27:48.030Z", "error": null }
    ```

    - For a matched session the API always includes all eight `session` fields shown above. If the CLI entry omits a key, its API field is `null`. For example, a newly started session listed without `status` has `session.status: null` and `sessionResolution.error: null`. Unknown status and state strings are passed through (invariant 3).
    - `startedAt` is converted to the API's RFC 3339 format.
    - `observedAt` says when the `claude agents --json` call ran.
  - `GET /v1/channels` lists connected channels. Session details are available through each channel's `/status` and `/events` endpoints.
  - **Subscription.** `GET /v1/channels/{channelId}/events` opens a Server-Sent Events (SSE) stream with content type `text/event-stream`. Each event's `data` contains a JSON object with the same `session` and `sessionResolution` fields as the one-shot `/status` response. The first event carries the current snapshot. Subsequent events report changes in session details or the lookup result. A newer `observedAt` alone does not trigger an update. Both endpoints share the same observations. A transition between CLI samples can go unseen.
  - **Reconnect.** Each new connection starts with the latest snapshot and streams changes observed from that point onward. Events missed during a disconnect are not replayed.
  - **Lookup input.** At registration the shim sends its parent PID (`ppid`). The router keeps it with the channel, so the coordinator only needs the channel ID to request status.
  - **Matching.** For `/status` and SSE, match `ppid` against `pid` in the current `claude agents --json` snapshot and return that entry's current `sessionId` with its other fields (`resolvedBy: "pid"`). There is no fallback to the session ID or name: the shim's startup ID goes stale after `/clear` and `/resume`, and a name can belong to another session (evidence in the design).
  - **Unresolved lookup.** Return `session: null` and `sessionResolution.resolvedBy: "none"`. Set `sessionResolution.error` to `no_matching_session` if the snapshot succeeded and no entry has that PID. If the CLI lookup fails, use `claude_cli_not_found`, `claude_cli_failed`, `claude_cli_timeout` or `unparseable_output` as the reason.
  - **Freshness:** while there are subscribers, the resolver polls `claude agents --json` for all of them together. With no subscribers it refreshes on demand for `/status`. In both cases results are cached for 1 s, calls start at most once per second, only one call runs at a time, and a call times out after 5 s.
  - **Configuration:** `serve --claude-bin` (default `claude` from `PATH`). This matters when the router doesn't run from a login shell.
- **Not part of it:**
  - deciding that a session's work is done;
  - results or replies from the session;
  - holding notifications until the session is idle;
  - sessions without a channel, such as the forks of `review42_experiments` E2b: callers still read those from `claude agents --json`.
- **Open questions:**
  - `--bg` is unverified: does the shim's parent PID equal the background entry's `pid`? The daemon probe is a separate check (B-1 in the [design](feature_design/p-2-session-state.md#unverified-with-a-separate-check)).
- **If adopted, the spec changes:**
  - README.md: FR-3, a new decision D-n, and the out-of-scope item "Claude session status … in `requestStatusByChannelId`" moves into scope;
  - control-api.md and openapi.yaml: the two status fields, the error reasons, and the subscription contract;
  - architecture.md: the session resolver and an `internal/session` package;
  - channel-shim.md §2: `hello` carries `ppid`;
  - operations.md: `--claude-bin`, and troubleshooting for `claude_cli_not_found`;
  - quality.md: resolver tests covering a PID match, no matching PID, same-name entries, and `/clear` in A followed by `--resume S1` in B (A's channel reports A's PID and new session ID).
  - quality.md: subscription tests for the initial snapshot, observed changes including lookup failure and recovery, shared polling across subscribers, and reconnection after several changes (latest snapshot first, no replay).

## P-3a: session lifecycle commands

- **Status:** split from P-3 on 2026-11-29; the scope below was agreed with the user. Designed in the [feature design](feature_design/p-3a-session-lifecycle.md), which is the design of record where it differs from the sketch below, and built in [M8](implementation_plan.md#m8--p-3a-session-lifecycle-commands), accepted on 2026-12-14 with Claude Code 2.1.346 and released in `v0.2.0`. In the design the user chose visible launches only (background launches move to P-3b; `session stop` too, on 2026-11-30), the first prompt through `notify`, and the registration timeout for an unknown resume ID. D-12 selected client subcommands of the existing Go binary for it. The flow building blocks are in P-3b.
- **Gap:** the router follows a session and pushes prompts into it, but learns about the session only when its shim registers. Launching is glue each caller writes by hand: a channel ID, a per-session MCP config, the `claude` flags, then waiting for the channel to appear. A finished conversation has no process, so the router can't follow it until something relaunches it with a channel.
- **Boundary.** The router stays infrastructure: each command performs one action or reports an observed fact. Workflow decisions (what to send and when, what `idle` means for a step, which forks matter, timeouts across steps, deciding work is done) belong to the caller, P-3b or P-5.
- **Entry.** Shim registration remains the only way a session enters the router. A session launched by these commands and one a person launched with the recipe in channel-shim.md §1.1 are followed the same way. The daemon keeps no record of who launched a session and doesn't change for this proposal.
- **Commands** (client subcommands; names are examples). Each participant is launched independently.
  - `session start`: workspace, `--model` (alias or full model ID), `--name`, visible or background, prompt. Generates the channel ID, writes the per-session MCP config, launches `claude --model <model> … -- "<prompt>"`, waits until `GET /v1/channels/{channelId}/status` returns 200 or a timeout passes, and prints the channel ID.
  - `session resume <session-id>`: relaunches `claude --resume <session-id>` in the participant's workspace with a channel attached, then waits and prints like `start`. Success means continuing that Claude Code session ID with its history available. A missing conversation or a launch that produces a copy is a failed resume. Creating a fork is a separate operation.
    - **Open-session pre-check.** Before launching, look the ID up in `claude agents --json`. If an entry with that `sessionId` and a `pid` is listed, with a channel or without, refuse without launching: a second process would share the conversation ([C-3](feature_design/p-3a-session-lifecycle.md#unverified-with-a-manual-check)). Name the session (kind, pid, name, cwd) and say how to close it: `/exit` in its window, or `claude stop <id>` for a background session. The command never closes it itself.
    - If the lookup fails, refuse with its reason: a second process on one conversation is worse than a reported failure.
    - After `/clear` the window is listed under a new session ID, so resuming the old ID is allowed (D-14).
  - `notify --wait-written`: one POST to the running daemon, then polls the notification until `written` or `failed`. Never resends. `written` means the shim wrote the event to Claude Code's input (invariant 3).
- **What the runs taught about launching.** All Python references are in `review42_experiments`.
  - Visible session: a Terminal window that runs `cd <dir> && exec [/usr/bin/env K=V…] claude --model <m> [flags…] -- "<prompt>"`. Python: `run_experiment.py` `open_session` (osascript `do script`); `run_e2.py` `channel_args`; `run_e1b.py` `write_mcp_config`.
    - The prompt goes after `--`, because some flags take several values.
    - A session with the channel shows the warning, and `claude agents` lists it only after the warning is confirmed (8.3 s after launch in E1b).
    - Settings for one session go through `env`, for example `CLAUDE_CODE_ENABLE_TODO_TOOLS=1`.
    - macOS asks once whether the launching app may control Terminal.
  - Background session: `claude --bg --model <model> --name <n> --permission-mode auto -- "<prompt>"`. The short background ID printed at launch is used by `claude stop`. Python: none yet.
    - No window and no warning, so also no channel until P-1.
    - The first call also starts Claude Code's background service and took 7.8 s; later calls took 3–7 s.
  - Pushing a prompt: `run_e1b.py` `deliver_prompt` (and `router_call`, which turns proxies off).
- **PoC acceptance.** Close an implementer session after recording its session ID and a marker in its conversation. Using the client commands, resume that ID and start a fresh reviewer with an explicitly selected model. Verify the implementer's original session ID and ask it to recall the marker. Check the reviewer's model in Claude Code's session UI. Also check that an unknown resume ID produces an error, and that resuming a session that is still open is refused before anything launches. This exercise can run before the scenario runner in P-5 exists.
- **Tests:** a fake `claude` (`--version`, `agents --json`, and a launch that records its arguments) and a fake `osascript`, in the style of `review42_experiments/simulations/`.
- **Not part of it:** everything in P-3b, and observing sessions that have no channel.
- **Open questions:**
  - **Linux:** visible sessions use Terminal.app and osascript, which exist only on macOS. Background sessions work on both. Support visible sessions on macOS only at first?
  - **Background launches** have no channel until P-1, so `session start` can only report the background ID for them. Keep them in the PoC or wait for P-1?
- **Spec work for implementation:**
  - README.md: expand the glossary and functional requirements for the client commands selected in D-12;
  - architecture.md: launching in `internal/session` next to P-2's lookup, plus the new subcommands in `cmd/`;
  - operations.md: the subcommands, macOS's Terminal automation permission, the `claude` path;
  - quality.md: the tests above;
  - implementation_plan.md: a milestone after M7;
  - AGENTS.md: the package layout, if it changes.

## P-3b: the coordinator's flow building blocks

- **Status:** split from P-3 on 2026-11-29. Deferred: decide after P-3a is implemented. Under P-3a's boundary, some of these may belong to callers or the P-5 runner rather than to this binary. Background launches moved here from P-3a's design on 2026-11-29; they are a separate scope and will likely become their own proposal.
- **Idea:** the generic flow steps of a coordinator, which `review42_experiments` wrote in Python for E1b–E2d (`run_experiment.py`, `run_e1b.py`, `run_e2.py`, `run_e2b.py`, `run_e2c.py`, `run_e2d.py`). A coordinator in any language, a shell script, yasdef-cli or overmind could then use them from one tool instead of writing them again.
- **The Python code is the source of process knowledge.** It shows what works, and what each step has to watch out for. The results recorded in `review42_experiments/TODO.md` are the evidence.
- **Where to look for tests: `review42_experiments/simulations/`.** It holds simulated runs of the Python coordinators: `sim_e2.py` (E1b, E2 and the E1 command line), `sim_e2b.py`, `sim_e2c.py` and `sim_e2d.py`. Each one replaces `claude` with a fake (`--version`, `stop`, and a scripted sequence of `claude agents --json` answers), starts a fake router over HTTP and, for E2c and E2d, a fake `ps`. It runs the coordinator's `main` and checks the order of timeline events, the POSTed prompts and the cleanup. The scenarios they script (a session that moves busy → idle, forks that appear, block, finish or disappear, a router that answers `sent` then `written`) are the test cases these building blocks need too. How to run them: `review42_experiments/README.md`, section "Simulated runs".
- **The building blocks, with their Python reference and what the runs taught.** All Python references are in `review42_experiments`.
  - **Find the session in `claude agents`.**
    - The Python watcher shares one `claude agents --json` call per tick. It finds a new interactive session by `kind`, `name`, `cwd` and `startedAt` ≥ the launch time, then follows its `pid`. It treated three missed polls as an exit. In E2d the process disappeared from the listing when the conversation continued in a background session, so a missing entry alone cannot establish an exit.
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
  - **Watch forks by `state`.**
    - What it does: logs every new entry in the workspace after the run starts, its `state` changes, and when it disappears. Forks are recognized by a name pattern. It warns when one turns `blocked`.
    - Python: `run_e2.py` `Fleet._track_others`; `run_e2b.py` `ForkFleet`; `run_e2c.py` `SkillForkFleet`.
    - Lessons:
      - A fork waiting for a reply shows `status: idle` but `state: working`.
      - `state` is Claude Code's guess from the wording of the last message: a question at the end gives `blocked`.
      - A stopped fork disappears from the list.
      - Fork names are the caller's convention (`fixN_<uuid>` in E2b, `<orchestrator>-fork-<task id>` in the skill), so the pattern is a parameter.
  - **Stop the remaining forks.**
    - What it does: `claude stop <id>` for every fork that is still listed.
    - Moved here from P-3a on 2026-11-30: a `session stop <id>` command (one `claude stop <id>` run, its output to stderr, exit 0 or 1, the `/exit` hint for interactive windows), plus the open check whether `claude stop` takes the session ID as well as the short background ID and returns only after the process ended. Interactive windows have no stop command; the operator types `/exit`.
    - Python: `run_e2b.py` `stop_forks`; `run_e2c.py` `stop_remaining_forks`.
  - **Write the timeline.**
    - What it does: one line per change, in RFC 3339 UTC with milliseconds (the API's format), to a file and to the console.
    - Python: `run_e1b.py` `Timeline` and `SessionWatcher._note`.
    - Lessons: logging only changes keeps a once-a-second poll readable.
  - **Preflight.**
    - What it does: checks that the binary exists, `/healthz` answers `ok`, `MCP_PROTOCOL_NEGOTIATION` is unset, `claude` is on `PATH`, and the system is macOS.
    - Python: `run_e1b.py` `preflight`.
  - **Check the shim's parent process.**
    - What it does: compares the shim's parent PID with the session's `pid`. P-2 now matches the channel's session this way (D-14).
    - Python: `run_e2c.py` `check_shim_parent`.
    - Lessons: E2c confirmed the parent PID matched the interactive reviewer's PID.
- **Interface considered.** Client subcommands such as `session wait|list` and `watch`, composed by the caller. P-2 supplies status and SSE observations for connected channels; forks without a channel are observed through `claude agents --json`. The caller retains control of prompts and step order. P-5 covers reading and executing that sequence from a file.
- **Not part of it:**
  - deciding that work is done, or reading results: state only, as in P-2;
  - each experiment's prompts and order of steps, which stay with whoever runs a scenario;
  - the protocol inside the sessions (the `fork-tasks` skill).
- **Open questions:**
  - **Placement:** which of these belong in this binary, and which in callers or the P-5 runner (P-3a's boundary)?
  - **Acceptance:** the Go building blocks reproduce the E1b, E2b and E2c timelines (the same events in the same order). Then the Python scripts retire.
- **Spec work if adopted:**
  - architecture.md: a package such as `internal/coordinator` (waits, observation, timeline), plus its subcommands in `cmd/`;
  - quality.md: tests ported from `review42_experiments/simulations/`;
  - implementation_plan.md: a milestone after P-3a's.

## P-4: a detached mode for the router (`serve --detach`)

- **Status.** Accepted for the PoC on 2026-11-22 (D-13). All three operator commands are required: `serve --detach`, `status` and `stop`.
- **Need:** start the router from a terminal (later, with P-5, together with a scenario run), then close that terminal or keep using it. The operator still starts the router by hand. Starting at login was considered and isn't wanted: no launchd or systemd service.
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
    - The process starts itself again as a child in a new session (`os/exec` with `SysProcAttr.Setsid`). The child receives the same flags without `--detach`. By default its standard streams go to `/dev/null`.
    - **Log policy.** Detached runs create a log only when the operator passes `--log-file <path>`. The child appends to that file, creating it with mode 0600 if needed. The operator owns retention and can archive, truncate or delete it after stopping the router. The router never reads it to recover state. The usual rule against logging prompt content applies.
    - The parent passes a private startup pipe to the child. Once its HTTP and Unix listeners are bound, the child reports its actual HTTP address (including the port assigned for `--listen 127.0.0.1:0`). The parent checks `/healthz` on that address within the startup deadline, then reports the child PID, address and any configured log path and exits 0. A healthy older router on the requested port cannot satisfy the child's startup handshake.
    - A bind failure or early child exit makes the launch fail. The parent prints the child's startup error from the pipe to the invoking terminal, even with file logging off. If the pipe closes before an error arrives, it reports the exit status. On timeout it cleans up its own child before returning.
  - **`yasdef-channel-router stop`:**
    - Request a graceful shutdown and wait, with a timeout, for the targeted daemon to finish HTTP and shim-link cleanup. This stops the router service. Claude Code sessions have their own lifecycle (`session stop` in P-3a).
    - Exit codes: 0 stopped, 1 not running, 2 timed out or invalid flags.
    - The proposed implementation uses a separate local management socket (0600 in the router's private directory). Send the request to the live daemon and receive completion on that same connection after cleanup. An early EOF or timeout reports an unconfirmed stop. A stale PID file cannot cause the CLI to signal a different process.
  - **`yasdef-channel-router status`.** Report whether the router is running. For a live router, report its PID and actual HTTP address through the management socket, plus its log path when configured. Coordinators continue to use `/healthz` for liveness.
- **Not part of it:** starting at login and restarting after a crash (launchd, systemd).
- **Relation to P-5:** a future scenario run (`run <scenario> --detach`) could detach the same way, with its timeline as the log.
- **PoC acceptance.** After the launching terminal closes, `status` reports the PID and HTTP address returned by `serve --detach`, and the daemon answers on that address. A second launch on the same port or shim socket reports the conflict while the first daemon remains available. A default start/stop cycle leaves no log file. With `--log-file`, restarting with the same path appends to the existing log. With a P-2 SSE subscriber connected, `stop` completes the existing shutdown sequence and removes the shim socket. A subsequent `status` reports that the router is stopped.
- **Spec work for implementation:**
  - operations.md:
    - the `--detach` and `--log-file` flags;
    - Files: the log and any management socket, their permissions and cleanup;
    - output and exit codes for `serve --detach`, `status` and `stop`;
    - a "Run detached" section;
  - architecture.md: the private startup handshake and shutdown of the selected management interface;
  - quality.md and the integration tests: cover the PoC acceptance checks above;
  - implementation_plan.md: a milestone.

## P-5: read and run coordinator scenarios from a file

- **Status.** Proposed 2026-11-20 as a separate feature built on P-3a, and on P-3b if it is adopted.
- **Purpose.** An operator can repeat a multi-session workflow by editing its participants, prompts and steps in a file. A possible entry point is `yasdef-channel-router run <scenario>`.
- **How it would work.** The runner reads the file and uses P-3a's operations to start or resume participants, send prompts and stop sessions. It waits for observed states and observes forks, through P-3b or on its own. It writes the run timeline. Each participant can start fresh with its own model or resume a saved conversation by session ID. For example, a scenario can reopen yesterday's implementer and start a new reviewer on the chosen model.
- **Open design questions.** Choose the file format (JSON or YAML), where scenarios and prompts live, and what the runner does when a step fails or times out.
