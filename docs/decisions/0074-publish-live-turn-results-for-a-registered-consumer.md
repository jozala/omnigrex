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
Issue closure retires a pending result without reduction, and Assignment collection waits while a result is pending.
Delivery exhaustion keeps the result pending: delivery keeps retrying with its checkpoint and barriers and never touches Workflow budgets.
The first exhaustion of a result-ready Job, through its failure acknowledgment or a lease-expired final attempt, schedules one non-reducing safety Human Handoff (`agent_turn_result_delivery_exhausted`) through the same irreversible-Job continuation as exhausted closure, collection, and recovery Jobs.
It also records one Workflow action failure for the result-ready Job as a `TERMINAL` diagnostic without an escalation Job, because the pending result is a completion barrier of the legacy action-failure escalation, which could therefore only run after the result was consumed or retired and would never surface a stuck delivery.
Later exhaustions of the same Job, also after the Workflow revision changed, keep that one handoff and record.
Exhaustion escalates nothing while Issue closure owns the Turn, because closure retires the result itself and delivery only waits, and a result-ready Job whose result is no longer pending is not continued.
Startup refuses to run while an active Turn, a Turn with unsettled recovery, or a pending result uses an unregistered route.
Fenced recovery publishes through the same checkpoint and result-ready Job: the stop or mutation-reconciliation acknowledgment that closes the last recovery barrier records the recovered technical result, including any mutation-reconciliation exhaustion, with the original execution and the acknowledging recovery Job as provenance, and reduces nothing.
The legacy consumer applies the legacy recovery policy from that durable evidence alone: one `RECOVERY` settlement bound to the result-ready Job, recovered terminal corroboration, or the reconciliation-exhaustion Human Handoff.
Issue closure retires a recovered result without reduction, as it does a live one, and a definition-incompatible Human Handoff retires a pending live result, or a live or recovered result handed to terminal corroboration, instead of losing its fence.
When expired-execution recovery fences a Turn that Issue closure was already stopping, recovery owns its stop and mutation reconciliation and retires the Turn as closure-cancelled.
Closure's stop then waits for recovery's stop, which records exit and OOM evidence and captures the workspace before removal, and only confirms the exact Runtime Process absent; closure's settlement neither lists nor reconciles the Turn's mutations and settles after the retirement.
This supersedes the ADR 0007 reducer-injection clause for Agent Turn results, live and recovered, only: the reducer belongs to the legacy result consumer and other legacy coordinator boundaries, not to execution publication, recovery acknowledgments, or the generic MCP gateway.

## Rationale
A durable checkpoint makes a finished prompt survive worker loss without a second prompt or expired-execution recovery adopting the Turn.
Delivery idempotency keyed by the result-ready Job prevents duplicate successors when an acknowledgment is lost.
Keeping interpretation in a separate consumer lets later slices route results to a configurable coordinator without changing execution.
Converting in-flight pre-change Turns was rejected because their worker would still settle directly, and a compatibility path would keep two live writers.

## Consequences
Deployment requires the manual quiescence cutover in the phase-one plan: no Turn admitted before this change may still be active, which startup route validation enforces.
Recovery acknowledgments no longer choose business continuation, so a recovered Turn stays inactive with its recovery unsettled until its result is consumed or retired.
Recovery settlements recorded before recovery publication carry no result-ready Job; later ones do.
Delivery exhaustion has a single escalation, the safety Human Handoff, which reports the stuck delivery on GitHub without stopping or reducing the Workflow; its Workflow action failure record is diagnostic only and never reaches the Human Handoff reducer path.
Safety Human Handoffs and the delivery failure record are keyed by their source Job, so a Job that keeps retrying after exhaustion never conflicts with its earlier escalation after the Workflow changed.
A reused safety Human Handoff is published against the Workflow's current state, because safety diagnostics are never superseded by a revision change; the revision in its payload only records when it was first scheduled.
In the configurable coordinator, slice V11 of the [phase-two plan](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md) implements the safety escalation as a safety report instead of a safety Human Handoff: the first exhaustion of a result-delivery Job, a stale-runtime stop Job, or a mutation-reconciliation Job whose final attempt's lease expired publishes one comment on the Issue keyed by the source Job, logs the Job's diagnostic, and leaves the Attempt and its projection unchanged; the Job keeps retrying with a backoff of at most 15 minutes, and nothing is reported while Issue closure owns the Turn.
A report that cannot be published is retried for its own Job like a coordinator effect, up to eight tries with doubling delays and without holding up the reports of other Jobs, and is dropped with an error log after the last try or at once for a permanent failure.
When closure's stop is acknowledged before recovery fences the Turn, the Runtime Process may already be removed when recovery observes it, so recovery then records no exit or OOM evidence for that Turn.

## Links
- [Phase-one execution platform plan](../plans/omnigrex-2.0-phase-1-execution-platform.md), sections 7 and 12, slices S6, S7, and S8.
- [ADR 0007](../adr/0007-use-code-defined-workflow-definitions-and-durable-attempt-stages.md), whose reducer-injection clause this partially supersedes.
- [Upgrade an installation](../operators/upgrades.md) for the quiescence precondition pattern.

## Omnigrex 2.0
Noted on 2026-12-12 for the `omnigrex-2.0` integration branch.
Omnigrex 2.0 keeps the immutable result checkpoint, the result-ready Job, and the startup refusal of unregistered routes.
The legacy route, its consumer, the legacy settlement and recovery policy, and terminal corroboration were deleted with the legacy coordinator ([decision 0084](0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md)), so the configurable coordinator is the only registered result consumer.
[Decision 0080](0080-declare-stage-outcomes-with-verified-evidence.md) replaces terminal corroboration in substance by verifying each `complete_stage` declaration's evidence when Omnigrex accepts it, and the safety report of the Consequences replaces the safety Human Handoff.
