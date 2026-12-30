---
status: Accepted; amends 0083 and 0089
date: 2026-12-15
decision-makers: [Mariusz]
---
# Show an idle Attempt through its own indicator

## Context
After a Planner publishes a plan on the same Issue, the Attempt stays ACTIVE while nothing runs or waits in the queue until a human comments `/omnigrex implement`.
The Stage's status indicator disappears when its activation ends, so the Issue shows no state at all.
Definition validation already accepts an outcome that neither emits an event nor ends the Attempt, so this situation can occur in any Definition.
[Decision 0083](0083-own-workflow-states-and-project-them-on-github.md) and [decision 0089](0089-declare-state-indicators-in-the-workflow-definition.md) reject edge-based label actions for states.
Mariusz settled it in the M6 design review (M6-Q17).

## Decision
A Definition's `states:` member accepts `idle`, shown while an Attempt is ACTIVE and no activation is active or queued.
Its indicator is projected level-based like every other indicator and is distinct from every other state's indicator and every Stage status.
`idle` is a presentation of an ACTIVE Attempt, not a new Attempt state.
An Attempt whose ending outcome is still being completed is not idle, so the Issue never shows `idle` just before the completed indicator (decision 0083, Q28).

## Rationale
A level-based indicator stays correct when someone removes the label or a Stage starts, where label actions on the plan outcome and on the next Stage's start would drift.
A generic state serves any Definition whose outcome waits for a human trigger, not only planning.

## Consequences
This amends decisions 0083 and 0089, whose `states:` lists gain `idle`.
`planned-development.yaml` declares it as `omnigrex:plan-ready`.

## Links
[M6 plan](../plans/omnigrex-2.0-m6-planner.md).
