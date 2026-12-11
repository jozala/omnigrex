---
status: accepted
date: 2026-12-11
decision-makers: [Mariusz]
---
# Observe the configurable coordinator by Attempt state and Human Handoff

## Context
The removal of the legacy coordinator also removed its observability without a decision: the Workflow state gauge `omnigrex.workflow.count`, the budget handoff counter `omnigrex.agent_turn.budget_handoffs` of [decision 0053](0053-export-live-budget-observations-in-the-orchestrator.md), the operations `agent_turn.prepare` and `agent_turn.reconcile_outcome`, and the `preparation` and `historical_events` pending categories.
Human Handoffs were then visible only in a warning log, so no dashboard or alert could show work waiting for a human.
Mariusz decided on 2026-12-11 that observability follows the 2.0 model without backward compatibility (phase-two plan LL4, LL6).

## Decision
The store's durable snapshot exports the gauge `omnigrex.coordinator.attempts` by `state`: the latest Attempt of each Work Item by the coordinator's state names `ACTIVE`, `COMPLETED`, `HUMAN_HANDOFF`, and `CANCELLED`.
The coordinator counts each Human Handoff once in the counter `omnigrex.coordinator.handoffs`, after the write that recorded it is durable; its `cause` is the Handoff's cause, and its `role` is the Role of the Stage of the Handoff's activation, `none` for an activation that runs no Turn.
This counter replaces `omnigrex.agent_turn.budget_handoffs`, with the step budget as the cause `STEP_BUDGET_EXHAUSTED`, and amends decision 0053's handoff recording.
Turn submission, result consumption, and effect processing are the operations `coordinator.submit_turn`, `coordinator.consume_result`, and `coordinator.process_effect`.
Due coordinator results and effects are the pending categories `coordinator_results` and `coordinator_effects`.
Workflow and Stage names, repositories, Issues, and Work Items are never metric attributes.
The core records through a neutral telemetry port that it defines, so it imports no telemetry provider.

## Rationale
Attempt states and Human Handoff causes are the coordinator's own durable vocabulary, so the series stay bounded whatever Workflows a repository defines; Workflow and Stage names would make the series budget depend on repository content.
One counter of every Human Handoff cause covers the step budget and every other reason that work waits for a human, where a budget-only counter would miss most of them.
Counting after the durable write, from the change that moved the Attempt, keeps duplicate deliveries and retried writes from counting twice.

## Consequences
The application series baseline grows from 120 to 237, within the 2050-series target.
Dashboards built on the legacy series need the old-to-new mapping in the [application observability contract](../observability/application.md#legacy-coordinator-series).
The counter is best-effort like every counter: a write whose commit outcome is unknown may lose its count.
Reading the Role loads the Agent Profiles at the Attempt's commit after the Handoff; a Profile that cannot be read counts as `unknown`.

## Links
- [Phase-two plan, section 3.15](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#315-restored-legacy-behaviors)
- [Decision 0053](0053-export-live-budget-observations-in-the-orchestrator.md)
