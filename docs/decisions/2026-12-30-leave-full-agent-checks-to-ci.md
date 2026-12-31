---
status: Accepted
date: 2026-12-30
decision-makers: [jozala]
---
# Leave full test suites to CI for Omnigrex-run Developers

## Context

Full local suites duplicated CI work and held scarce Agent Turn slots after a change was ready to publish.
W-9 documents delays in development, CI repair, and merge-only review repairs, including a UI regression missed when focused checks excluded the relevant browser specs.
The development Workflow already has an agent-free CI Stage that gates review and activates `ci_fix` on failure.

## Decision

Omnigrex-run Developers run format and lint for affected sources and tests of changed packages, including browser specs covering changed UI behavior, then inspect the complete diff, publish, and promptly declare `published`.
This applies to every Developer Stage that publishes a Change Proposal, including the slice Workflow's `resolve_conflict` Stage.
CI repair reruns the failing tests plus format and lint, not full suites.
A Turn that only merges the base branch named by the Stage (such as `main`) verifies the clean merge and runs format and lint; tests are required only when conflict resolution changes code, focused on that code.
Full suites remain in CI, not in the agent's local publication gate, and the Developer neither waits for CI nor repeats its suites.
The PR and Stage outcome summary name focused results and checks left to CI.
Those deferred checks are not missing evidence or blockers, and passing CI evidence covering the required command on the published commit satisfies acceptance criteria that require it to pass.
Reviewers accept this evidence split.
External agents retain `mise run check` and applicable integration tests.

## Rationale

Keeping the full local gate would duplicate work and occupy agent capacity while CI already owns the wait and repair routing.
Skipping all local tests would lose fast feedback; omitting relevant browser specs already missed changed UI behavior.
Focused verification preserves that feedback without turning an agent into a CI waiter.

## Consequences

Some failures are discovered only in CI and require another Developer Turn.
The CI Stage remains the pre-review gate; deferred checks must never be reported as locally passed.
No Workflow transition or CI suite is removed.

## Links

- [W-9 Linked Issue and human decisions](https://github.com/jozala/omnigrex/issues/392).
- [Verification policy](../../AGENTS.md#omnigrex-run-versus-external-agents).
- [Development Workflow](../../.omnigrex/workflows/development.yaml).
- [CI admission and repair routing](0068-qualify-review-admission-and-bound-ci-repair.md).
