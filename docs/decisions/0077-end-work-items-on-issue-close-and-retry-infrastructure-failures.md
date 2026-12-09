---
status: accepted
date: 2026-12-09
decision-makers: [Mariusz]
---
# End Work Items on Issue close and retry infrastructure failures within a deployment limit

## Context
The configurable coordinator handed every Turn that ended without an outcome to a human, even when a worker died or a transport broke, and it ignored the Issue's lifecycle.
The legacy coordinator retried infrastructure failures and fenced work on Issue close, so phase two needed the same robustness in Workflow terms (plan sections 3.9 and 3.10, Q11 and Q12).

## Decision
A Turn that ends without an outcome for an infrastructure cause (`TURN_FAILED`) is retried in its activation, in the same Participant and Agent Session, up to the deployment's `OMNIGREX_INFRASTRUCTURE_RETRY_LIMIT` (0 to 10, default 1), before the `TURN_FAILED` Human Handoff.
A retry uses no Stage activation budget, and its Turn request records the request it retries (`RetryOf`), so the platform continues the retried Turn's mutation lineage on both bindings.
A prerequisite conflict, including a frozen grant that is no longer the Role Policy at Launch, is not retried, and neither is a prompt that failed for a subscription prerequisite (an exhausted quota, rejected credentials, or a configuration the subscription does not allow), although it hands off with `TURN_FAILED`.
Neither are `PROMPT_FAILED`, `STEP_BUDGET_EXHAUSTED`, `NO_OUTCOME`, and `MUTATIONS_UNRECONCILED`.
A recovered Turn's mutation recovery scope carries the Change Proposal of the Turn's persisted intent at the head it pinned, so a lost `submit_review` response of a recovered Reviewer Turn reconciles against that exact head, and the retry of the recovered Turn declares its outcome on the reconciled review instead of reviewing twice.
Closing the Issue ends the Work Item from any state: an ACTIVE Attempt becomes `CANCELLED` without a Handoff, its running Turn is stopped, its open waits close, its pending effects are skipped, the Workflow's `on_cancel` actions run, and the Work Item's Participant retention is scheduled.
Reopening leaves the Work Item dormant, and only a binding starts its next Attempt, in the same Participants, after it cancels the retention and retires the earlier Attempts' clarification rounds.

## Rationale
A retry of an infrastructure failure can succeed, while a prompt the provider refused, a subscription the provider does not serve, a conflict, or an exhausted budget would fail the same way, so retrying them only delays the human.
A provider-aborted prompt was an infrastructure failure for the legacy coordinator, but it is classified from the prompt's own evidence and is not transient often enough to justify a second paid prompt.
Reading the Issue's state from GitHub on each delivery makes close and reopen level-based, so redelivery and reordering are harmless.
Keeping one Work Item, its Participants, and its collaboration across Attempts preserves history and identity, and retiring old rounds keeps the earlier Attempt's questions from binding the new one.

## Consequences
- An operator can set the limit to 0 to hand off at the first infrastructure failure.
- A closed Work Item never runs another Turn, and an answer to its closed rounds is ignored silently.
- Binding an Issue whose Participants were already collected is not supported; a new Issue is used instead.

## Links
- [Phase-two plan, sections 3.9 and 3.10](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md)
- [0075: Deliver every Turn result through one consumption path](0075-deliver-every-turn-result-through-one-consumption-path.md)
- [0076: Continue a waiting activation in the same Session, fenced by pending input](0076-continue-waiting-activations-in-the-same-session.md)
