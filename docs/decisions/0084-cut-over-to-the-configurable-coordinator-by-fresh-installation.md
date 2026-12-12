---
status: accepted
date: 2026-12-10
decision-makers: [Mariusz]
---
# Cut over to the configurable coordinator by fresh installation on a clean baseline

## Context
Omnigrex 2.0 replaces the legacy code-defined Workflow coordinator with the configurable coordinator.
Legacy Workflows have no Definition identity or snapshot, and their persistence keyed platform tables, Stage Assignments, and Assignment Generations by Workflow.
[Decision 0024](0024-establish-a-clean-supported-release-baseline.md) set the precedent of a clean schema baseline with an explicit fresh installation.
Mariusz settled the cutover in the phase-two design review (plan Q1, Q21, Q27).

## Decision
The configurable coordinator replaces the legacy coordinator by hard cutover: both never run in one installation, and the legacy coordinator, its schema, and its planning tools are deleted.
One clean schema baseline replaces every earlier migration, and migrations stay forward-only after it.
Startup refuses a database that holds the legacy migration history or the legacy Workflow table, without converting or deleting it.
There is no migration path from legacy Workflows: the cutover is a fresh installation on an empty database, following the [Omnigrex 2.0 cutover procedure](../operators/omnigrex-2-cutover.md).
Coordinator tables are provider-neutral and hold the Work Item's integration reference as opaque data, and platform tables are keyed by an opaque owner instead of a Workflow.
Collaboration persistence is still keyed by GitHub repository and Issue; slice F2e of the phase-two plan makes it provider-neutral.
Phase one was delivered first, and phase two started once phase one passed its gates on main, without requiring a production release of phase one.
[ADR 0001](../adr/0001-separate-visible-workflow-and-execution-state.md) and [ADR 0003](../adr/0003-orchestrator-owns-session-control.md) are kept unchanged.

## Rationale
Converting legacy state would have to guess how legacy Stages, purposes, and Assignment Generations map to Definition snapshots, activations, and Participants, and every guess would be untested history.
Running both coordinators side by side was rejected because two writers of the same labels, Sessions, and execution platform would need ownership rules that only exist to be deleted.
An owner-keyed platform lets the execution platform serve a coordinator that it does not know.

## Consequences
An operator quiesces and backs up the legacy installation, then installs Omnigrex 2.0 on fresh storage; legacy Agent Sessions are not continued.
Legacy Issues and Pull Requests are inert until a maintainer binds an Issue to a Workflow again.
Production deployment and deletion of legacy deployment state remain the operator's decisions.

## Links
- [Phase-two plan, sections 3.13 and 6.1](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#313-persistence)
- [Omnigrex 2.0 cutover procedure](../operators/omnigrex-2-cutover.md)
- Supersedes [0052](0052-carry-current-handoff-publication-across-tracking-revisions.md), [0058](0058-retain-paired-planning-checkpoints-in-collaboration.md), [0059](0059-return-durable-checkpoint-nonpublication.md), and [0067](0067-admit-exact-plan-implementation-at-the-first-developer-turn.md), whose legacy mechanisms this cutover deleted (noted 2026-12-12)
