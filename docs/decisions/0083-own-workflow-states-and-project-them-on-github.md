---
status: Accepted; settings-file part superseded by 0089; amended by 0093 and 0095; extended by 0096; Human Handoff notice and the Change Proposal of an action amended by 0106
date: 2026-12-10
decision-makers: [Mariusz]
---
# Own Workflow states in the coordinator and project them on GitHub

The settings-file part of this decision, with its interim default labels, is superseded by [decision 0089](0089-declare-state-indicators-in-the-workflow-definition.md); the rest remains in force.
Decision 0089 also corrects the Decision's "with no two Stages sharing one": several Stages may share one status, because a Work Item has at most one active activation, and the template shows `omnigrex:developing` for its three Developer Stages.
The interim implementation that the Consequences describe until slice V12 ended when V12 landed.
[Decision 0106](0106-own-work-items-in-omnigrex.md) amends two parts: Omnigrex posts the notice of a Human Handoff itself, which was the task of an `on_handoff` action, and a Change Proposal that the Work Item has not recorded is looked for when it is the turn of the action that needs it, and not when the action is queued.

## Context
The legacy Workflow hard-coded its state labels and Human Handoff comments.
A configurable Workflow needs presentation that repositories can shape without letting labels or hooks become a second source of state.
[ADR 0001](../adr/0001-separate-visible-workflow-and-execution-state.md) keeps PostgreSQL as the execution ledger and GitHub as the collaboration interface, and [decision 0069](0069-project-human-input-waiting-independently.md) already projected one indication level-based.
Mariusz settled the state ownership in the phase-two design review (plan Q19, Q28) and the presentation on 2026-12-11 (plan Q31, Q32).

## Decision
The coordinator owns the Work Item and Attempt states in its repositories: an Attempt is ACTIVE, COMPLETED, in Human Handoff, or CANCELLED, and a Work Item is open, closed, or dormant.
The integration provider presents them level-based, recomputed from the current state whenever the presentation runs, never as a second source of state.
A Definition declares the indicators: `states:` maps COMPLETED, Human Handoff, and waiting for human input to provider indicators, and a Stage's `status:` declares the indicator shown while its activation is active, with no two Stages sharing one.
A state without a declared indicator shows nothing.
The GitHub provider implements the `github_label` indicator as a self-correcting label on the Issue.
The presentation runs as its own job apart from the ordered effect queue, so a failed effect never hides a Human Handoff.
One-off effects are hook actions that the Definition configures: `on_start`, outcome actions, `on_handoff`, `on_cancel`, and `on_limit_exhausted`; there are no repository-wide default hook actions.
Every hook action receives the action context: the event that activated its activation, the declared outcome and the agent's summary in outcome actions, and in `on_handoff` the Human Handoff's cause and detail with the summary of a blocked declaration that caused it (Q14).
A `github_comment` action may append the agent's output and, in `on_handoff`, an explanation of the Human Handoff's cause with its detail, published as described in [decision 0080](0080-declare-stage-outcomes-with-verified-evidence.md).
The actions of a `needs_human_input` outcome are the waiting state's actions: its label and comment actions run each time its activation starts waiting, after the question is published, and it may not emit an `omnigrex_event`; the wait has no end hook, so the continuation's outcome removes what they added (Q13).

## Rationale
A level-based presentation tolerates redelivered and reordered webhooks and failed label writes, because the next presentation writes the current state again.
Label writes from event handlers were rejected for the reasons decision 0069 gives: they miss races and restarts.
State-entry actions alone were rejected because they are edge-based: a label removed by hand would not come back, and every way out of a state would need its own removal action.
Declaring indicators in the Definition keeps provider names out of the coordinator and replaces a repository-wide, provider-specific settings file with per-Workflow configuration.
Explaining the Human Handoff in its comment, rather than in a fixed text, tells the humans of the Issue what stopped the work without reading Omnigrex's records (decided 2026-12-10).

## Consequences
Omnigrex removes a managed label that a human adds or keeps at the wrong time, and removes a label an earlier Attempt presented under a name the latest Definition no longer uses.
The presentation acts only on the Issue, so the Change Proposal carries no Omnigrex state labels.
When a reopened Issue is bound to a different Workflow, Omnigrex removes the earlier Workflow's binding label, and the new Workflow's Definition presents the states from then on (slice V11 of the phase-two plan).
Label and comment actions act on the Issue or on its Change Proposal, as the action's `on` member selects ([plan section 3.8](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#38-actions)): `issue`, the default, or `change_proposal`, the Work Item's current Change Proposal as [decision 0021](0021-activate-from-current-change-proposal.md) defines it, resolved when the action is queued.
An action on the Change Proposal queued while the Work Item has none is skipped and logged, never retried, and never hands off; the presentation of states and every report stay on the Issue.
Until slice V12 of the phase-two plan lands, the implementation still differs: the Stage `status_label` field declares the status label, `omnigrex:waiting-for-input` is fixed, the COMPLETED and Human Handoff labels default to `omnigrex:completed` and `omnigrex:human-handoff`, and an optional `.omnigrex/github.yaml` renames those two; the template's `.omnigrex/github.yaml` keeps the legacy names `omnigrex:pr-ready` and `omnigrex:needs-human`.
Those interim defaults and the settings file came from delivery slices V1 and V2, not from the design review; V12 removes the settings file and `status_label`.

## Links
- [Phase-two plan, section 3.10](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#310-human-interaction) and [section 3.11](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#311-presentation)
- [State indicators](../reference/workflow-definitions.md#state-indicators)
- [Adopt the development Workflow](../repository-owners/development-workflow.md)
