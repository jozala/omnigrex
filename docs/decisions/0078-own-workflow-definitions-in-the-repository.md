---
status: Accepted; amended by 0110
date: 2026-12-10
decision-makers: [Mariusz]
---
# Own Workflow Definitions in the repository and snapshot them per Attempt

[Decision 0110](0110-run-workflows-one-after-another.md) amends this record: a Work Item runs one Workflow after another, so its binding lasts until the next Workflow starts, and the binding label of another Workflow starts that one whenever no Attempt is active.
Closing the Work Item or merging its Change Proposal ends the work, with a Linked Issue or without one.

## Context
[ADR 0007](../adr/0007-use-code-defined-workflow-definitions-and-durable-attempt-stages.md) made every deployment construct one immutable Workflow Definition in code, and Workflow Attempts persisted their current Stage without a Definition identity, version, or snapshot.
Changing the process therefore needed an orchestrator release, and an incompatible change needed a Human Handoff or a database reset.
[Decision 0074](0074-publish-live-turn-results-for-a-registered-consumer.md) already superseded its reducer-injection clause for Agent Turn results.
Omnigrex 2.0 phase two replaces the legacy coordinator with a configurable one, and Mariusz settled how Definitions are owned in its design review (plan Q3, Q7, Q8, Q9).

## Decision
Workflow Definitions are repository-owned only; a deployment defines none.
Each Workflow is one strict YAML file `.omnigrex/workflows/<name>.yaml` with `version: 1` on the default branch, and the file name is the Workflow name.
Loading follows the Agent Profile loader: one exact default-branch commit, strict decoding that rejects unknown keys, a size limit of 64 KiB per file, and failure of the whole load when any Definition or any Agent Profile at that commit is invalid.
The JSON Schema that `omnigrex workflow-schema` writes is generated from the same code registries as the validator, and the validator rejects every construct that is not implemented.
When an Attempt starts, the coordinator stores the Definition as canonical JSON with its SHA-256 content hash and source commit in a content-addressed table, and every activation of that Attempt uses this snapshot.
An Issue is bound to a Workflow by the label `omnigrex:workflow:<name>` from an actor with write or higher permission, and the binding lasts until the Workflow ends (Q9).
A second, different binding label while the Workflow has not ended is rejected and reported, never used to switch Workflows.
Closing the Issue ends the Workflow, and once the Issue is reopened a binding label from a write-or-above actor binds the Work Item again, to the same or a different Workflow (Q9, Q12); a binding label for the same Workflow already restarts a dormant Work Item, and slice V11 of the phase-two plan implements binding a reopened Issue to a different Workflow.
This supersedes ADR 0007 as a whole.

## Rationale
Repository owners own their process, so changing it needs a commit, not an operator release.
A snapshot per Attempt keeps a default-branch edit from changing running work, which removes the need for a definition-incompatible Human Handoff and for database resets on Definition changes.
Deployment-level Definitions were rejected because deployment configuration is environment-only and the process belongs to the repository.
Reading the default branch at every activation was rejected because an edit in the middle of an Attempt would silently change its rules.
A generated schema cannot drift from the validator, unlike a hand-written one.

## Consequences
Stage names come from the Definition, and an edited Definition applies from the next Attempt, including a resume or reactivation.
An invalid Definition rejects the binding with an explanatory comment and starts nothing.
Role Policies stay code-defined deployment policy and remain the bound of every Stage's authority.

## Links
- [Phase-two plan, section 3.1](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#31-definitions)
- [Repository configuration reference](../reference/repository-configuration.md)
- [0084: Cut over to the configurable coordinator by fresh installation](0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md)
