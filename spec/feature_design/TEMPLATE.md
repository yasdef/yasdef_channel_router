# P-N — Feature title

**Proposal** · [P-N in the proposal register](../proposals.md)

<!-- Copy this file to p-N-short-title.md, keep the proposal number, and link
     directly to its heading above. Link the proposal entry back to this file. -->

## Product outcome and scope

Who uses this feature, what can they do today, and what will they be able to
do after this change? Walk through one concrete use case. Identify any part
of the workflow that belongs to another proposal and link to it.

## Observable behavior

### Requirement — [short behavior name]

State one promise to the caller. For an HTTP endpoint, CLI command, event or
link frame, specify the inputs, outputs and failure behavior that change.
Use an example where the exact representation matters.

| Scenario | Given | When | Then |
|---|---|---|---|
| Typical use | Starting state | Caller action | Observable result |
| Failure or boundary case | Relevant condition | Trigger | Exact error or observable outcome |

Repeat for each distinct requirement. Use scenario names that a test or a
manual check can refer to.

## Technical design and alternatives

Trace the change from its entry point through the affected packages or
processes. Link to the existing code that will change. Where state is involved,
say who owns it, how long it lives and what happens on failure or restart.

Explain the main design choice, the alternative considered and the trade-off.
Identify where the choice adds complexity and which existing invariant it
affects.

## Verification and spec updates

For each scenario above, identify the unit test, integration test or manual
check that will demonstrate the outcome. For behavior that depends on real
Claude Code, describe the observation that would confirm it.

Link the requirements, decisions and spec sections that need edits. For HTTP
changes, update both the [control API spec](../control-api.md) and the
[OpenAPI contract](../../openapi.yaml) in the same change as the behavior.

## Dependencies and open questions

Link any prerequisite designs. For each unresolved question, say which
decision depends on it and what evidence would settle it. Record the answer
under the relevant requirement or design choice once it is known.

## Implementation plan

Link to the relevant [implementation plan](../implementation_plan.md)
milestone once its tasks are added. Implementation checkboxes live there.
