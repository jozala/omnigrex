---
status: Superseded by 0084
date: 2026-11-03
decision-makers: [Omnigrex Developer]
---
# Retain paired planning checkpoints in the collaboration aggregate

Superseded on 2026-12-12 by [decision 0084](0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md), which deleted the planning tools and the paired planning checkpoints with the legacy coordinator.
The Planner returns with its own design review in milestone M6 of the [phase-two plan](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md).

## Context

[Work Item 164](https://github.com/jozala/omnigrex/issues/164) requires lightweight immutable planning revisions and explicit confirmation without implementation authorization.
Accepted replies, steering, preparation and Stage handoff already serialize on the Workflow row through [decision 0055](0055-serialize-work-item-clarification-at-turn-boundaries.md).

## Decision

Extend that aggregate with one captured original request, complete paired revisions, publication sources, supersession and evidence-based revalidation records.
Reserve the pair before external publication and recover only an exact operation-marked artifact through the shared channel-neutral publication boundary.
Expose planning history through the existing bounded collaboration projection/retrieval mechanism.
Reuse immutable human-input admission and safe Turn boundaries for exact-revision confirmation; a receipt does not finish planning.
Commit successful readiness only at fenced settlement, not tool execution, because input can arrive between those events.
Select Profiles for the Stage being prepared so optional Planner configuration does not become a development prerequisite.

## Rationale

Separate document repositories or independent brief/plan versions would add coordination and partial-acceptance states without serving this increment.
Deriving authority from mutable Issue comments would lose accepted contents and make retries unsafe.
Completing planning in the comment handler would skip input delivery and repository relevance assessment.
Requiring all Profiles up front would break direct development.

## Consequences

Both outputs change under one revision identity and material revisions require renewed confirmation.
Long histories reuse bounded reads; comments are readable views rather than the authoritative model.
Presence validation does not prove semantic completeness, and controlled orchestration does not replace the required one-time human assessment.
Operational recovery after a completed plan's final-label failure restores the immutable ready result and reconciles its projection without allocating a new Planner Turn.
It must not clear the completion marker and reopen discovery merely to retry publication; this follows the [separation of visible Workflow and execution state](../adr/0001-separate-visible-workflow-and-execution-state.md).
There is no planning-to-development transition, new isolation regime or additional provider authority.

## Links

[Implementation plan and verification status](../plans/planning-only-planner.md).
