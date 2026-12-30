---
status: Accepted; amended by 0108 and 0109
date: 2026-12-10
decision-makers: [Mariusz]
---
# Activate Stages only through explicit triggers and `omnigrex_event` signals

[Decision 0108](0108-trigger-stages-by-hand-through-omnigrex-action.md) amends this record: the core trigger `omnigrex_action` replaces `github_command`.
It takes neither `on` nor an actor policy: its command counts on the Issue and on the current Change Proposal, and needs write permission.
[Decision 0109](0109-own-reviews-in-omnigrex.md) replaces `github_pull_request_review` with the core trigger `review`.

## Context
The legacy code-defined Workflow moved between Stages through a built-in transition graph.
A repository-owned Definition ([decision 0078](0078-own-workflow-definitions-in-the-repository.md)) needs a way to connect its Stages and to let humans drive them that a reader can follow in the file alone.
Mariusz settled this in the phase-two design review (plan Q4, Q16, Q18).

## Decision
The engine has no successor graph: a Stage is activated only when one of its triggers fires.
An `omnigrex_event` trigger fires on an event that an outcome or `on_start` action emits, or on the built-in `workflow.started`, which only the coordinator emits, to start a Workflow at its first Stage.
At most one Stage subscribes to an event, and a Definition fails validation when a Stage subscribes to an event that no Stage or built-in emits, when an action emits `workflow.started`, or when a Human Handoff or cancellation hook emits an event.
An emitted event is committed atomically with the change that emitted it and carries its payload, the Change Proposal revision the emitting outcome verified, a deduplication identity derived from the emitting action, and the source activation and Stage as provenance.
Event loops are bounded by the per-Attempt activation budgets of the agent Stages, not by graph analysis.
The human triggers are `github_label`, `github_command`, `github_pull_request_review`, and `github_push`, each with an actor policy that defaults to write or higher.
`github_label` and `github_command` fire on the Issue or on its Change Proposal, as the trigger's `on` member selects (Q16): `issue`, the default, or `change_proposal`, which fires only on the Work Item's current Change Proposal as [decision 0021](0021-activate-from-current-change-proposal.md) defines it and provides the `change_proposal` input.
Events that a GitHub App, a bot, or Omnigrex itself causes never fire a trigger.

## Rationale
Explicit events make the Definition a complete description of the process, while a built-in graph would carry the legacy structure into every Workflow.
Budgets bound loops that humans trigger as well as loops between Stages, which graph analysis cannot.
A default actor policy closes the legacy gap in which `omnigrex:run` checked no repository permission.

## Consequences
Self-authored GitHub triggers, where Omnigrex's own GitHub actions fire a Stage, are a deferred option: trigger identity and actor checks are designed so they can be added later without a format change, but they need their own loop and authority rules first.
Parallel Stages and joins are out of scope, and one activation runs at a time per Work Item, with later requests queued in order.

## Links
- [Phase-two plan, sections 3.4 and 3.5](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#34-signaling-between-stages)
- [Workflow triggers](../reference/workflow-triggers.md)
