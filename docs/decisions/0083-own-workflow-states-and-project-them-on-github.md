---
status: accepted
date: 2026-12-10
decision-makers: [Mariusz]
---
# Own Workflow states in the coordinator and project them on GitHub

## Context
The legacy Workflow hard-coded its state labels and Human Handoff comments.
A configurable Workflow needs presentation that repositories can shape without letting labels or hooks become a second source of state.
[ADR 0001](../adr/0001-separate-visible-workflow-and-execution-state.md) keeps PostgreSQL as the execution ledger and GitHub as the collaboration interface, and [decision 0069](0069-project-human-input-waiting-independently.md) already projected one indication level-based.
Mariusz settled the rest in the phase-two design review (plan Q19, Q28).

## Decision
The coordinator owns the Work Item and Attempt states in its repositories: an Attempt is ACTIVE, COMPLETED, in Human Handoff, or CANCELLED, and a Work Item is open, closed, or dormant.
The GitHub adapter projects them on the Work Item's Issue level-based, from the current state whenever the projection runs:

- the COMPLETED label, `omnigrex:completed` by default, while the latest Attempt is COMPLETED;
- the Human Handoff label, `omnigrex:human-handoff` by default, while it is in Human Handoff;
- the optional `status_label` of the Stage whose activation is active, with no two Stages sharing one;
- `omnigrex:waiting-for-input` beside the Stage status label while an activation waits for a human answer.

An optional `.omnigrex/github.yaml` renames the COMPLETED and Human Handoff labels; there are no repository-wide default hook actions.
The projection runs as its own job apart from the ordered effect queue, so a failed effect never hides a Human Handoff.
One-off effects are hook actions that the Definition configures: `on_start`, outcome actions, `on_handoff`, `on_cancel`, and `on_limit_exhausted`.
A Definition may not name a label that Omnigrex owns in a status label or label action.

## Rationale
A level-based projection tolerates redelivered and reordered webhooks and failed label writes, because the next projection writes the current state again.
Label writes from event handlers were rejected for the reasons decision 0069 gives: they miss races and restarts.
Keeping status labels one per Stage keeps the projection unambiguous; a label shared by several Stages, such as the template's `omnigrex:developing`, is expressed with hook actions instead.

## Consequences
Omnigrex removes a managed label that a human adds or keeps at the wrong time, and removes a label an earlier Attempt projected under a name the latest Definition no longer uses.
The projection acts only on the Issue, so the Change Proposal carries no Omnigrex state labels.
Label and comment actions act on the Issue or on its Change Proposal, as the action selects ([plan section 3.8](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#38-actions)); slice V10 of the phase-two plan implements the Change Proposal target.
The legacy-equivalent template needs `.omnigrex/github.yaml` to keep the legacy names `omnigrex:pr-ready` and `omnigrex:needs-human`.

## Links
- [Phase-two plan, section 3.11](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#311-presentation)
- [GitHub settings](../reference/repository-configuration.md#github-settings)
- [Adopt the development Workflow](../repository-owners/development-workflow.md)
