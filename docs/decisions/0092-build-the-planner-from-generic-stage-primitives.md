---
status: Accepted; amends 0080 and 0086
date: 2026-12-15
decision-makers: [Mariusz]
---
# Build the Planner from generic Stage primitives

## Context
Omnigrex 2.0 had no planning Stage: the `PLANNER` Role existed, but no outcome kind let it declare a result, so a Definition with a Planner Stage failed to load.
Legacy planning had its own protocol of plan revisions, exact authorization by `/omnigrex implement P<n>`, and a confirmation step.
Mariusz settled the Planner in the M6 design review on 2026-12-14 and 2026-12-15 (M6-Q1 to Q3, Q5 to Q7, Q9, Q12, Q13, Q15, Q21, and Q22).

## Decision
The Planner is a configurable Stage built from generic primitives, and nothing in the coordinator is specific to it.
`complete_stage` accepts an optional `output` of at most 60,000 bytes, rejected rather than truncated, recorded immutably and redacted by default like the summary.
A new outcome kind `plan_published`, declared only by `PLANNER`, requires an output; Omnigrex numbers plan revisions and records the default-branch commit the Planner investigated.
A plan is free Markdown shaped by the Planner Profile's instructions.
`PLANNER` declares `needs_human_input` and `blocked`, never `done`; its Role gains the clarification tools and never gets `publish_changes`, `open_pr`, or `submit_review`.
Each Definition chooses whether implementation follows a plan through an `omnigrex_event` or waits for a human trigger; the shipped templates keep the human gate.
An `omnigrex_event` passes the whole declaration, summary and output, to the `event` input of the Stage it starts.
Ordering relies on the single-activation queue, so an `implement` command during planning implements the latest plan once planning ends.
Replanning reads the current Issue and may run at any time.
There are no agent-to-agent questions, no `stage_output` input, and no per-trigger input mappings.

## Rationale
Generic primitives keep the Definition the only place that encodes a Workflow.
A long output on `complete_stage` keeps one declaration per Stage and lets any Stage publish a document.
Free text fits every task size; the legacy fields served a confirmation protocol that M6 drops.
The single-activation queue already orders every Stage, so a guard against implementing during planning would duplicate it.
A Planner that ends with `done` would leave its Workflow without a plan, while `blocked` gives a human its reason.
Agent-to-agent questions need reply routing, budgets, and loop rules for a benefit that real use has not shown.

## Consequences
This amends [decision 0080](0080-declare-stage-outcomes-with-verified-evidence.md) with the output, `plan_published`, the Planner's declarer rights, and an `omnigrex_event` that passes the output, and [decision 0086](0086-hand-off-between-stages-only-through-stage-outcomes.md), whose `event` input now carries the output as well as the summary.
A human who asks for a replan and then for implementation gets the new plan implemented without having read it.

## Links
[M6 plan](../plans/omnigrex-2.0-m6-planner.md), issue #166, closed PR #220.
