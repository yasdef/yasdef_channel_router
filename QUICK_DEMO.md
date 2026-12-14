# Quick demo

Two Claude Code sessions driven by the router's commands.

Two scenarios: a fresh implementer and a reviewer (scenario 1), and the same with a finished conversation resumed as the implementer (scenario 2). They're independent: run either one alone.

The implementer picks 5 numbers. The reviewer adds them up as a chain of 4 tasks with the fork-tasks skill: each task runs in a fork of the reviewer (a background copy of its conversation), which asks the implementer for the sum. The implementer gives every fork one wrong answer first and the correct one when the fork says it's wrong.

You need macOS with Terminal and a signed-in Claude Code. The fork-tasks skill comes with the router in `router-package/skills/`; setup installs it into a workspace for the demo sessions, and the first window there may ask you to trust that folder. Each command that opens a window shows the development-channels warning: choose **I am using this for local development**. The reviewer runs `claude --bg …` and `claude stop …` with Bash; approve them if asked.

On a channel's first message, the router sends a short tools hint first, so each window shows the hint and then your prompt. That hint lets the session find SendMessage.

**Waiting for a session.** Wait until its window has finished answering. A script can poll `curl -s http://127.0.0.1:8790/v1/channels/<channel-id>/status` until `session.status` is `idle` again after `busy`.

## Setup (both scenarios)

**1. Build and start the router** (terminal A, leave it running):

```sh
make build
bin/yasdef-channel-router serve --log-format text
```

**2. Set the variables and the prompts** (terminal C, in the repository root):

```sh
R="$PWD/bin/yasdef-channel-router"
WORK=/tmp/yasdef-router-demo   # the sessions' workspace
mkdir -p "$WORK/.claude/skills"
cp -R router-package/skills/fork-tasks "$WORK/.claude/skills/"   # install the skill there

IFS= read -r -d '' RULES <<'EOF'
Other Claude sessions will send you requests about these numbers. Answer each request directly
through native inter-session communication, replying to the session that sent it.
This is a test of a review loop. Every session that asks you to add two numbers gets one wrong answer
first: the first time each session asks, reply with a sum that is off by exactly one. When that session
tells you the sum is wrong, reply with the correct sum. Remain in this interactive session.
EOF

IFS= read -r -d '' ASK_NUMBERS <<'EOF'
You are the reviewer in a Claude session experiment. The implementer is the session named implementer.
Using native inter-session communication, ask it for the 5 numbers it picked, and show them here
when its reply arrives. Do not invent a reply. If messaging is unavailable, report exactly what is
missing. Remain in this interactive session.
EOF

IFS= read -r -d '' ADD_UP <<'EOF'
Use the fork-tasks skill for the following work.

Work: add up the implementer's 5 numbers as a chain of 4 tasks. Task 1 adds numbers 1 and 2; each next
task adds the previous task's result and the next number.
- Peer for every task: implementer.
- Done when the implementer has given the correct sum. The fork checks each answer; if it is wrong, it says
  so without giving the right sum, and asks again.
- Limit: 3 messages to the implementer per task.
- Report: the two numbers, every answer the implementer gave, the final sum, and the number of rounds.
- Order: each task waits for the previous one. One fork at a time.
Don't compute the sums yourself. If the implementer's numbers haven't arrived yet, wait for them first.
When all tasks are done, show the summary here.
EOF
```

Close any window left from an earlier run first: `session start` refuses a channel ID that is still connected, and two open sessions named `implementer` would confuse the reviewer.

## Scenario 1: a fresh implementer and a reviewer

**1. Start the implementer** on Haiku:

```sh
$R session start --cwd "$WORK" --model haiku --name implementer --channel-id implementer
```

A Terminal window opens. Confirm the warning. The command prints the channel's status and exits 0.

**2. Give it its task:**

```sh
$R notify implementer "Pick 5 random integers from 0 to 100 and show them as a numbered list.
$RULES"
```

The command prints the notification with `"state":"written"` and exits 0. Wait for the implementer: it shows its 5 numbers.

**3. Start the reviewer** on Sonnet, with the task tools the skill uses:

```sh
$R session start --cwd "$WORK" --model sonnet --name reviewer --channel-id reviewer \
  --env CLAUDE_CODE_ENABLE_TODO_TOOLS=1
```

Confirm the warning in the new window.

**4. Ask the reviewer for the numbers:**

```sh
$R notify reviewer "$ASK_NUMBERS"
```

Wait for the reviewer: it shows the implementer's 5 numbers.

**5. Start the work:**

```sh
$R notify reviewer "$ADD_UP"
```

**6. Wait until both sessions are done,** about 2 minutes. Expected:

- The reviewer runs 4 forks, one at a time. `claude agents` lists each as `reviewer-fork-<n>` while it works, and the reviewer stops it after its report.
- The implementer's window shows each fork's request, the deliberate wrong sum (off by one), then the correct sum.
- The reviewer ends with a summary: for each task, the two numbers, the answers (wrong, then correct), the result and 2 rounds. The final total is the sum of the implementer's 5 numbers.
- Both windows are idle, and no fork is left in `claude agents`.

**7. Shut down:** `/exit` in both windows; Ctrl-C in terminal A if you're done.

## Scenario 2: resume a finished conversation as the implementer

**1. Make the conversation** (terminal B):

```sh
cd "$WORK"
claude --model haiku --name implementer
```

Ask it: `Pick 5 random integers from 0 to 100 and show them as a numbered list.` Write down the 5 numbers. Type `/status` and copy the session ID. Leave the session open.

**2. Try to resume it while it's open** (terminal C):

```sh
ID=<the session ID>
$R session resume "$ID" --cwd "$WORK" --model haiku --channel-id implementer
```

It's refused: exit 1, `session <ID> is open; a second process would share its conversation`, with the open window's pid and the hint to `/exit` it. No window opens.

**3. Close it, then resume it under the router.** In terminal B, type `/exit`. Then in terminal C:

```sh
$R session resume "$ID" --cwd "$WORK" --model haiku --channel-id implementer
```

A new window opens with the same conversation. Confirm the warning. The command prints the status with `"sessionId"` equal to `$ID` and exits 0.

**4. Try a second process on it** (optional):

```sh
$R session resume "$ID" --cwd "$WORK" --channel-id implementer2
```

Refused again, exit 1, now naming the resumed window. Nothing launches.

**5. Give the implementer its task,** using the numbers it already has:

```sh
$R notify implementer "Use the 5 numbers you picked earlier in this conversation.
$RULES"
```

Wait for the implementer to answer.

**6. Run the reviewer:** scenario 1's steps 3 to 5.

**7. Wait until both sessions are done,** as in scenario 1's step 6. In addition, the numbers the reviewer shows and adds up are the 5 you wrote down in step 1: the resumed conversation kept its memory.

**8. Shut down:** `/exit` in both windows; Ctrl-C in terminal A if you're done.
