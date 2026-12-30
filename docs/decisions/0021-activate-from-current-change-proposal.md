---
status: Accepted; amended by 0108
date: 2026-10-04
decision-makers: [Mariusz]
---
# Activate from the current Change Proposal

Originally numbered 0005 on `main`; renumbered 0021 when merging the independently numbered Pi decision records.

[Decision 0108](0108-trigger-stages-by-hand-through-omnigrex-action.md) replaces the `github_command` trigger named below with `omnigrex_action`, whose command counts on the Issue and on the current Change Proposal without an `on` member.

## Context
Supervising a Work Item from its Change Proposal required navigating back to the Work Item Issue to add `omnigrex:run`, because Pull Request label events were ignored.

## Decision
Accept `omnigrex:run` on the Workflow's current Change Proposal as the same activation command as on its Work Item Issue, reusing Attempt allocation, Stage selection, budget resets, Session Continuation, terminal-intent revalidation, human-control restrictions, active-Turn deferral, and label reconciliation.
Require the durable current Change Proposal association matching repository ID, Pull Request ID, and Pull Request number, resolved under the same transaction and Workflow locking as the transition.
A copied Workflow marker alone is insufficient, historical or unrelated Pull Requests remain non-actionable, and the command never creates a Work Item, adopts an external Pull Request, or reopens a closed Issue.

## Rationale
Reusing the existing Issue-trigger path keeps reactivation, lifecycle, concurrency, idempotency, and visible-label behavior predictable instead of introducing a separate Pull Request state machine.
Constraining activation to the durable active association prevents historical artifacts from controlling current automation while preserving existing conflict rejection for ambiguous evidence.

## Consequences
Accepted commands consume the trigger and converge state labels on both the Issue and the current Pull Request through the existing durable worker.
Rejected commands record a durable non-actionable outcome without label cleanup.
Duplicate deliveries, concurrent Issue and Pull Request commands, and pending or deferred replay remain safe through existing deduplication and fencing.
See the delivery plan in [issue 45](https://github.com/jozala/omnigrex/issues/45); accepted policy is distinct from shipped behavior.

## Later changes
Omnigrex 2.0 implements this decision through the provider boundary of [decision 0087](0087-keep-the-coordinator-core-behind-a-neutral-provider-boundary.md), in slice V10 of the [phase-two plan](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md).
The GitHub provider reports `omnigrex:run` added to a Pull Request as the resume trigger made on that Change Proposal, and the core resumes exactly as from the Issue, under the same write-or-above resume policy.
The current Change Proposal is the durable association, or, before an outcome recorded one, the one open Pull Request that the Developer App opened with the Work Item's marker from the Work Item's branch.
The same rule decides which Pull Request resumes a Work Item, fires a `github_label` or `github_command` trigger with `on: change_proposal`, and receives an action with `on: change_proposal` ([decision 0079](0079-activate-stages-only-through-explicit-triggers.md), [decision 0083](0083-own-workflow-states-and-project-them-on-github.md)).
On any other Pull Request, and from Omnigrex's own Apps, `omnigrex:run` does nothing.
It replaces three consequences above.
Instead of converging state labels on both the Issue and the current Pull Request, an accepted `omnigrex:run` is removed from the Pull Request it was added to, and the Work Item's states are presented on the Issue only, as [decision 0083](0083-own-workflow-states-and-project-them-on-github.md) decides and entry 6 of the [divergence map](../../internal/scenario/testdata/baseline/DIVERGENCES.md) records.
Instead of a durable non-actionable outcome without label cleanup, a refused `omnigrex:run`, such as for a closed Issue, a finishing Turn, or merged work, is reported on the Issue, which is the Work Item's subject, and removed from the Pull Request, as on the Issue.
`omnigrex:run` on a Pull Request that is not the current Change Proposal is still ignored without label cleanup.
So is `omnigrex:run` added by an actor below repository write permission, on the Issue or on the current Change Proposal: it is ignored, and the label stays.
Instead of an accepted policy distinct from shipped behavior, the policy is shipped behavior.
