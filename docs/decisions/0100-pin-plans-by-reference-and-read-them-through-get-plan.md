---
status: Accepted; later changes noted in the record
date: 2026-12-20
decision-makers: [Mariusz]
---
# Pin plans by reference and read them through `get_plan`

## Context
The agents of a Started Work Item, reviewers above all, need the full plan they work to, but an agent's read tools see only its own Issue.
Copying a large plan into each new Issue through a model risks drifting from the approved record.
Plan revisions are already stored in PostgreSQL with their declarations.
Mariusz settled access in the M7 design review (M7-Q29, Q34, Q35, Q42, Q68).

## Decision
When a Work Item is started, the coordinator pins, by reference, the Source Work Item's current plan and every plan the source has pinned, up to the root.
A current plan is the latest revision a `repository_publish` Stage published, or the latest revision when none was.
A later revision of a source never changes an existing pin.
`get_plan`, available to every Role, returns an index of the Work Item's own revisions and its pinned chain with the text of its current plan, marks unpublished revisions, and returns any other plan of the index one per call.
Storage sits behind the store interface, PostgreSQL for now, and plans are kept as long as their Work Item's records.

## Rationale
A reference copies nothing, so nothing can drift, and it costs no storage beyond the revisions Omnigrex already keeps.
Following published revisions keeps an unapproved redesign out of new Work Items until a human dispatches it.
Pinning the whole chain lets a nested Work Item still read the milestone plan, which one level would lose.
A tool keeps prompts small, as [decision 0092](0092-build-the-planner-from-generic-stage-primitives.md) intended in rejecting a `stage_output` input, while every agent can still fetch what it needs.
Deleting plans when Work Items go inactive would break immutable declarations and resumed Work Items, for tens of megabytes a year at most.

## Consequences
Every Role's policy gains `get_plan`.
A general retention policy for closed Work Items, if storage ever matters, would cover plans too.

## Amendments
2026-12-21: review of the first implementation (M7 slice S6) found that pins taken when `create_work_item` reserves a key narrowed "at creation" (M7-Q34, Q42), since a call that failed before GitHub created the Issue could be called again after a replan; on the orchestrator's direction, this records the rule as built, an elaboration of "at creation" rather than a change.
A Started Work Item pins the source's chain as it stands for the latest `create_work_item` call that may create its Issue: each such call records the pins before it creates anything, and they are frozen once Omnigrex records the Started Work Item.
The effect worker that completes a Started Work Item never changes its pins, and a call again that finds an Issue an earlier cut-off call created records its own pins first, since which call created the Issue is not known.
2026-12-24: a Started Work Item is stored with its pins in one write ([decision 0097](0097-let-a-dispatcher-start-work-items-that-the-started-workflow-admits.md)), so the pins are the source's chain at the creation, and the clarification of 2026-12-21 about calls that were cut off no longer applies.
`get_plan` names Work Items as `W-<n>` instead of their Issues.

## Links
[M7 plan](../plans/m7-dispatcher.md), [decision 0097](0097-let-a-dispatcher-start-work-items-that-the-started-workflow-admits.md).
