---
name: fork-tasks
description: "Resolve work as dependent subtasks, each in its own fork (a background copy of this session that keeps this conversation's context and can hold its own conversation with another session), started along a blockedBy plan, with each fork's result reported back here. Use when asked to work through subtasks with forks, or when each subtask needs its own multi-round exchange with another session, for example one review finding at a time with an implementer."
argument-hint: "<the subtasks, their order, and who each fork talks to>"
---

# Fork-per-task protocol

This session is the **orchestrator**. It splits the work into tasks and resolves each task in a **fork**: a background copy of this conversation, started with `claude --bg --resume <this session> --fork-session`. A fork knows everything this conversation contains, and it is a session of its own with its own address. So it can message other sessions and receive their replies, which a subagent can't: replies to a subagent's messages go to its parent session's main conversation.

The orchestrator keeps running while forks work. Each fork reports back to it, and it starts the next fork. A fork has this protocol in its context because it copies this conversation. The orchestrator follows "Orchestrator rules"; a fork, whose first message names its task, follows "Fork rules".

## Setup (for whoever launches the sessions)

- The orchestrator has the task tools (`TaskCreate`, `TaskUpdate`, `TaskList`). Current models need `CLAUDE_CODE_ENABLE_TODO_TOOLS=1` in the orchestrator's environment.
- The orchestrator may run `claude` with Bash.
- Every session a fork talks to runs in the same permission mode as the forks (`auto`). A background session holds a message from a session in another mode for approval, and with nobody to approve it, drops it.

## What the request must give

From the request or this conversation, establish for each subtask:
- **what** to do, and the **done criterion**;
- the **peer**: the session the fork talks to, by name (optional, since a fork can also work alone);
- what to **report**, beyond the outcome;
- the **limit**: how many messages the fork may send its peer (default 5).

For the whole plan, establish the **order**: which task waits for which (default: each waits for the previous one). Also establish **how many forks may run at once** (default 1).

If something essential is missing, ask before creating tasks.

Before starting, check that the task tools are available and that `$CLAUDE_CODE_SESSION_ID` is set in Bash (it is this session's ID). If either check fails, report what is missing instead of improvising.

Then find this session's name with `ListAgents`. Its first line reads "This session is <name> [<tag>]". Use `<name>`, without the bracketed tag, wherever this protocol says "this session's name". Never use a role such as "reviewer" instead: other sessions address you by your exact name, and Claude Code refuses a message to a name that doesn't match exactly.

## Orchestrator rules

1. **Plan.** Create one task per subtask with `TaskCreate`: a short subject, and a description with what to do, the done criterion, the peer, the report and the limit. Then record the order with `TaskUpdate` `addBlockedBy`.
2. **Start forks.** Pick each task that is `pending` and whose blockers are all `completed`, as long as fewer forks than allowed are running. Set it `in_progress` and start its fork with Bash:

   ```sh
   claude --bg --resume "$CLAUDE_CODE_SESSION_ID" --fork-session --model <this session's model> --permission-mode auto --name <this session's name>-fork-<task id> -- "You are the fork for task <task id> of <this session's name>. Follow the fork rules of the fork-per-task protocol for that task only."
   ```

   The command prints `backgrounded · <fork id> · <fork name>`. Record the fork id and name in the task's `metadata`. Then end your turn without waiting or polling: each report arrives as a message and starts your next turn.
3. **On a fork's report.**
   - Record its outcome and result in the task's `metadata`.
   - Stop the fork with `claude stop <fork id>`. Its conversation is kept.
   - If the outcome is `resolved`, mark the task `completed`, then apply rule 2 again.
   - If the outcome is `unresolved`, leave the task `in_progress`, so the tasks that wait on it stay blocked. Start no fork for a task that depends on it. Report the situation to whoever asked: which task, why, and what the fork tried. Then wait for instructions.
4. **Instructions after a pause.** Follow them. To retry a task, start a new fork for it as in rule 2, named `<this session's name>-fork-<task id>-retry<n>` (n = 1, 2, …), because every fork needs a name no other session has had. Then continue with rule 3.
5. **Finish.** When every task is `completed`, show a summary: each task, its outcome and result, and the fork that handled it. Send it to whoever asked: the user, or the session the request names.
6. **Never:**
   - do a task's work yourself;
   - message a fork's peer about its task while the fork runs;
   - start two forks for one task;
   - poll or loop while you wait.

## Fork rules

You are a fork: a background copy of the orchestrator's conversation, started for the one task your first message names.

- **Context.** Everything you need is in this conversation: the plan (the `TaskCreate` calls) and the earlier results (the orchestrator's records and earlier forks' reports). Don't use the task tools: the list belongs to the orchestrator, and you would see a different one.
- **Work.** Do only your task. Talk to its peer through native inter-session communication (`SendMessage`). Replies come to you, each as a new turn: after sending, end your turn and wait. Continue until the done criterion is met or the limit is reached.
- **Report.** Send exactly one message to the orchestrator, addressed to the exact name in your first message. If Claude Code refuses a send because the name doesn't match exactly, send it again to the address it suggests. The report contains:
  - the task id;
  - the outcome, `resolved` or `unresolved`;
  - the result;
  - the evidence, such as the peer's answers and the number of rounds;
  - anything later tasks need to know.
- **Then stop.** End your turn without asking anything; the orchestrator stops you.
  - Don't start sessions or forks.
  - Don't change anything your task doesn't ask for.
  - Never invent a reply or a result.

## Known limits

- **A fork that never reports goes unnoticed by the orchestrator,** which only reacts to messages. That happens if the fork crashed or its peer never answered. Whoever watches the run sees it in `claude agents --json`: the fork's `state` stays `working` or turns `blocked`, `failed` or `crashed`, instead of `done`.
- **Forks get more expensive as the conversation grows,** because every fork copies all of it.
- **A fork's first message is its only per-task input.** Anything a task needs must already be in this conversation when its fork starts.
