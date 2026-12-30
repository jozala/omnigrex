---
status: Accepted; amends 0053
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
The coordinator counts each Human Handoff once in the counter `omnigrex.coordinator.handoffs`, after the write that recorded it is durable; its `cause` is the Handoff's cause, and its `role` is the Role bound to the Handoff's Stage, `none` for a Stage that runs no Turn.
The Handoff's Stage is the Stage whose budget a `LIMIT_EXHAUSTED` Handoff names, and otherwise the Stage of the activation it names.
When an Attempt starts, it records the Role of each agent Stage's Agent Profile at its commit, from the Profiles the start reads anyway, beside its Definition snapshot.
This counter replaces `omnigrex.agent_turn.budget_handoffs`, with the step budget as the cause `STEP_BUDGET_EXHAUSTED`, and amends decision 0053's handoff recording.
Turn submission, result consumption, and effect processing are the operations `coordinator.submit_turn`, `coordinator.consume_result`, and `coordinator.process_effect`.
Due coordinator results and effects are the pending categories `coordinator_results` and `coordinator_effects`.
Workflow and Stage names, repositories, Issues, and Work Items are never metric attributes.
The core records through a neutral telemetry port that it defines, so it imports no telemetry provider.

## Rationale
Attempt states and Human Handoff causes are the coordinator's own durable vocabulary, so the series stay bounded whatever Workflows a repository defines; Workflow and Stage names would make the series budget depend on repository content.
One counter of every Human Handoff cause covers the step budget and every other reason that work waits for a human, where a budget-only counter would miss most of them.
Counting after the durable write, from the change that moved the Attempt, keeps duplicate deliveries and retried writes from counting twice.
Recording the Roles when the Attempt starts costs no read; reading the Agent Profiles again at every Handoff would add GitHub requests after the write, exactly when GitHub may be failing.

## Consequences
The application series baseline grows from 120 to 237, within the 2050-series target.
Dashboards built on the legacy series needed the old-to-new mapping of the observability contract, which [decision 0115](0115-document-current-behavior-only.md) removed.
The counter is best-effort like every counter: a write whose commit outcome is unknown may lose its count.
Every application instrument now exports its declared unit, which earlier releases dropped, so a backend that adds unit suffixes renames the series with seconds or bytes units; the contract lists the renamed series.

## Links
- [Phase-two plan, section 3.15](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#315-restored-legacy-behaviors)
- [Decision 0053](0053-export-live-budget-observations-in-the-orchestrator.md)
