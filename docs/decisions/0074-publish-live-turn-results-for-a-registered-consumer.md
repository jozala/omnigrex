---
status: accepted
date: 2026-12-06
decision-makers: [Mariusz]
---
# Publish live Agent Turn results for a registered result consumer

## Context
The execution worker used to interpret its own prompt ending and settle the Agent Turn in the same process, so execution owned Workflow reduction, successors, budgets, and terminal corroboration.
Phase one extracts durable Agent Turn execution from the legacy coordinator, and a lost worker after a finished prompt must not lose or repeat the result.
ADR 0007 states that the Workflow Reducer is injected into persistence and event-processing boundaries, which read as if every execution persistence boundary applied it.

## Decision
The execution worker publishes one immutable technical result checkpoint per Turn and execution epoch together with a result-ready Job, and never interprets it.
Publication transfers ownership: the execution Job succeeds, the Turn lease and execution slot are released, and the Turn stays `SETTLING` until its result is consumed.
Each admitted Turn records its result route; the legacy route's consumer applies the legacy settlement policy, or hands the result to terminal corroboration, only under the result-ready Job's own delivery lease.
That transaction is the only writer of a live settlement, and the corroboration checkpoint is its delivery receipt.
Issue closure retires a pending result without reduction, delivery exhaustion surfaces one safety Human Handoff while delivery continues, and Assignment collection waits while a result is pending.
Startup refuses to run while an active Turn, a Turn with unsettled recovery, or a pending result uses an unregistered route.
Fenced recovery publishes through the same checkpoint and result-ready Job: the stop or mutation-reconciliation acknowledgment that closes the last recovery barrier records the recovered technical result, including any mutation-reconciliation exhaustion, with the original execution and the acknowledging recovery Job as provenance, and reduces nothing.
The legacy consumer applies the legacy recovery policy from that durable evidence alone: one `RECOVERY` settlement bound to the result-ready Job, recovered terminal corroboration, or the reconciliation-exhaustion Human Handoff.
Issue closure retires a recovered result without reduction, as it does a live one, and a definition-incompatible Human Handoff retires a pending live result instead of losing its fence.
This supersedes the ADR 0007 reducer-injection clause for live Agent Turn results only: the reducer belongs to the legacy result consumer and other legacy coordinator boundaries, not to execution publication.

## Rationale
A durable checkpoint makes a finished prompt survive worker loss without a second prompt or expired-execution recovery adopting the Turn.
Delivery idempotency keyed by the result-ready Job prevents duplicate successors when an acknowledgment is lost.
Keeping interpretation in a separate consumer lets later slices route results to a configurable coordinator without changing execution.
Converting in-flight pre-change Turns was rejected because their worker would still settle directly, and a compatibility path would keep two live writers.

## Consequences
Deployment requires the manual quiescence cutover in the phase-one plan: no Turn admitted before this change may still be active, which startup route validation enforces.
Recovery acknowledgments no longer choose business continuation, so a recovered Turn stays inactive with its recovery unsettled until its result is consumed or retired.
Recovery settlements recorded before recovery publication carry no result-ready Job; later ones do.
Delivery-failure escalation through the Workflow action failure path remains for slice S8.

## Links
- [Phase-one execution platform plan](../plans/omnigrex-2.0-phase-1-execution-platform.md), sections 7 and 12, slices S6 and S7.
- [ADR 0007](../adr/0007-use-code-defined-workflow-definitions-and-durable-attempt-stages.md), whose reducer-injection clause this partially supersedes.
- [Upgrade an installation](../operators/upgrades.md) for the quiescence precondition pattern.
