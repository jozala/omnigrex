---
status: accepted
date: 2026-11-15
decision-makers: [jozala]
---
# Qualify Reviewer admission and bound automatic CI repair

## Context

Completion-only admission invokes a Reviewer to route already-known failures and admits incomplete evidence at timeout.
[Work Item 195](https://github.com/jozala/omnigrex/issues/195) and its accepted P2 pair replace that policy while retaining durable agent-free waiting and trusted check selection.
This supersedes [decision 0049](0049-gate-reviewer-admission-on-ci-completion.md), not its historical rationale.

## Decision

Admit selected success, neutral, and skipped checks, or legacy status success, without relabeling conclusions.
Route definitive current selected failures directly to the Developer, never as synthetic reviews or Blocking Findings.
Wait for incomplete evidence until the absolute deadline, then create Human Handoff.
Default new requests to two hours; preserve shorter explicit settings, registration grace, frozen inventory, and existing deadlines.
Retain the explicit immediate bypass and positively confirmed no-CI exception.

Allow three committed repair dispatches since reset per Workflow Attempt, independently of actual Review Cycles and infrastructure retries.
Reset only on complete nonempty literal-success evidence accepted at Reviewer allocation.
Use the same Workflow lock, live lease, generation, Participant and Session-control fences for routing, retirement, counters and successor creation.
Record immutable repair/reset decisions so old success cannot erase later repair usage.
Reevaluate legacy released-but-unallocated requests; do not revoke running Turns or reactivate stopped work.
Coordinate rollout with all old workers stopped.

## Rationale

Strict-success-only admission would wrongly call neutral/skipped failures; unlimited repairs would permit autonomous failure loops.
A never-reset total cap was rejected in favor of the requested successful-CI reset, accepting that more than three total repairs may occur in one Attempt.
A second watcher or idle agent would duplicate existing durable coordination and provenance.

## Links

- [Verified CI provenance, 0047](0047-verify-ci-read-provenance.md).
- [Read-target authority, 0038](0038-derive-publication-read-targets-from-the-turn-ledger.md).
- [Participant handoff provenance, 0048](0048-retain-participant-handoff-provenance.md).
- [Code-defined Workflow, ADR 0007](../adr/0007-use-code-defined-workflow-definitions-and-durable-attempt-stages.md).
- [Operator scheduling and rollout](../operators/review-scheduling.md).

## Omnigrex 2.0
Noted on 2026-12-12 for the `omnigrex-2.0` integration branch.
A `github_checks` Stage replaces review admission (plan Q10, [section 3.3](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#33-stages)), and the legacy-equivalent template's `ci` Stage gates its review Stage, as entry 9 of the [divergence map](../../internal/scenario/testdata/baseline/DIVERGENCES.md) records.
It keeps the admission rule of this decision: selected success, neutral, and skipped checks pass, a failure ends the wait at once, and incomplete evidence waits until the deadline and then hands off unless the Stage defines a `timed_out` outcome.
It replaces these clauses.
Instead of a default for new requests, a `github_checks` Stage must set its `deadline`, and Mariusz decided on 2026-12-12 to keep the two-hour default in the template: its `ci` Stage sets `deadline: 2h`.
Instead of routing failures directly to the Developer, the template's `failed` outcome emits `ci.failed`, which activates the `ci_fix` Stage of the Developer's Agent Participant.
Instead of an explicit immediate bypass, a Definition without a `github_checks` Stage does not wait for CI, and instead of the confirmed no-CI exception, `registration_grace` passes a base branch that requires no checks (plan LL10).
Instead of three repair dispatches since a reset on success, `ci_fix` allows three activations per Attempt through `max_activations_per_attempt`, and a passing CI run never resets that budget (plan Q11, [section 3.9](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#39-scheduling-and-budgets), divergence 17).
The Workflow lock, generation, and rollout clauses applied to the legacy coordinator, which [decision 0084](0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md) removed.
