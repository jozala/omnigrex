---
status: Accepted; supersedes the settings-file part of 0083; amended by 0095
date: 2026-12-11
decision-makers: [Mariusz]
---
# Declare state indicators in the Workflow Definition

## Context
[Decision 0083](0083-own-workflow-states-and-project-them-on-github.md) settled that the coordinator owns the Work Item and Attempt states and that the provider presents them level-based through indicators that a Definition declares (plan Q31, Q32).
Until slice V12 of the phase-two plan, the implementation still read a repository-wide `.omnigrex/github.yaml` that renamed two fixed labels with built-in defaults, a Stage `status_label` field, and a fixed `omnigrex:waiting-for-input` label.
The settings file was provider-specific configuration beside the Definitions, and the coordinator recorded the label names on each Attempt.
Mariusz settled the replacement in the phase-two design review on 2026-12-11 (plan Q31, Q32); the orchestrator of the phase-two delivery confirmed the restoration mechanism and the sharing of Stage statuses during slice V12.

## Decision
A Definition's top-level `states` member maps `completed`, `human_handoff`, and `waiting_for_input` to indicators, and a Stage's `status` member declares the indicator shown while its activation is active.
An indicator is a one-member object named after a kind that a provider registers; the GitHub provider registers `github_label`.
Every member is optional, a state without an indicator shows nothing, and there are no default labels.
A state's indicator is distinct from every other state's and from every Stage status, while several Stages may share one status, since a Work Item has at most one active activation, so the statuses of different Stages never show together (Q19).
No label action or `github_label` trigger names an indicator; doctor and binding share these rules as part of Definition validation.
Each Attempt presents the indicators of its own Definition snapshot, so the Attempt records no label names.
When a person removes one of the indicators that the latest Attempt shows, the provider has the Work Item presented again, so the indicator comes back; the core tells which indicators those are from its own records, and any other removal costs no read.
`.omnigrex/github.yaml` is removed: Omnigrex ignores the file, and doctor reports a notice while it is present.
The template declares every indicator with the legacy label names.

## Rationale
Per-Workflow indicators keep provider names out of the coordinator and let two Workflows of one repository present differently, which the repository-wide file could not.
Keeping the file as an optional override was rejected because two sources of the same labels would need precedence rules and a migration of every Definition anyway.
Built-in default labels were rejected because a repository that wants no labels would have to opt out, and the defaults would bypass the Definition's validation of label conflicts.
Restoring a removed label on the next scheduled presentation only was rejected because the Issue would show a wrong state until an unrelated change.

Sharing a Stage status lets the template show `omnigrex:developing` for its three Developer Stages as an indicator; one status per Stage would have kept it an edge-based hook label, which 0083 rejects.

## Consequences
This supersedes the settings-file part of decision 0083 and its interim defaults `omnigrex:completed` and `omnigrex:human-handoff`; the rest of 0083 stands.
It also corrects 0083's "with no two Stages sharing one", which elaborated Q19 beyond what it requires.
A repository that relied on the defaults without a Definition indicator shows no completed or Human Handoff label until its Definition declares one.
The GitHub provider normalizes `issues.unlabeled` deliveries, and only a GitHub user's removal of an indicator that the latest Attempt shows costs a presentation; a removal without its label is ignored.

## Links
- [Phase-two plan, sections 3.11 and 3.14](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#311-presentation)
- [Decision 0083](0083-own-workflow-states-and-project-them-on-github.md)
- [Decision 0087](0087-keep-the-coordinator-core-behind-a-neutral-provider-boundary.md)
- [State indicators](../reference/workflow-definitions.md#state-indicators)

## Later changes
Noted on 2026-12-27.
Doctor no longer reports a notice while a repository holds `.omnigrex/github.yaml`; Omnigrex still ignores the file.
