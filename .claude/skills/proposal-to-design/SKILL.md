---
name: proposal-to-design
description: Turn an existing router proposal in spec/proposals.md into a feature design, incorporate review feedback, and add tasks to the shared implementation plan once the user explicitly finishes reviewing the design.
---

# Proposal to feature design

## Draft the design

1. Identify the proposal by ID or title in `spec/proposals.md`. If the selection is unclear, ask which entry the user means. Read its decisions, the relevant spec sections, and the affected code.
2. Follow the proposal's design link or look for its file in `spec/feature_design/`. Revise the existing design in place. For a new design, use `spec/feature_design/TEMPLATE.md`, save it as `p-N-short-title.md` in that directory, and link the design and the proposal entry to each other.
3. Carry forward decisions already made. If the available evidence leaves a choice that would change the user-visible behavior, scope, or technical approach, ask a focused question and use the answer in the draft. For an unknown that needs an experiment, record what to check and how the result affects the design.
4. Fill in the template for this proposal, including concrete acceptance scenarios and how to verify them. Keep implementation checkboxes in `spec/implementation_plan.md`.

## Stop for user review

Give the user the design link, ask them to review it and tell you explicitly when their review is finished, then end the turn. Leave the shared plan untouched during drafting and review.

Answer review questions and incorporate requested changes. After revising the design, share the updated link and stop for review again. A proposal's accepted status, an answer to a design question, or a bare “ok” does not establish that the user finished reviewing the design.

## Add tasks after review

Proceed when the user explicitly says their review of the current design is finished, in their own words. A message such as “P-2 design review is complete” is sufficient, including when resuming in a new session. If the design or the user's meaning is unclear, clarify before editing the plan.

Read the reviewed design and the current `spec/implementation_plan.md`. Add one or more unchecked bullets in dependency order under the appropriate milestone. Cover implementation, any required spec or contract edits, and verification against the design's acceptance scenarios. If a new milestone is needed, add its dependency table row and exit criteria. Link the milestone and design to each other.

Check for tasks already present so resuming the workflow preserves completed work and avoids duplicates. Report the plan link and the tasks added, then stop before implementation.
