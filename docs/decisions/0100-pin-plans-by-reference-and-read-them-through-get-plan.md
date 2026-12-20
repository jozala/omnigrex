---
status: accepted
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

## Links
[M7 plan](../plans/m7-dispatcher.md), [decision 0097](0097-let-a-dispatcher-start-work-items-that-the-started-workflow-admits.md).
