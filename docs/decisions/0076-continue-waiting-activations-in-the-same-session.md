---
status: accepted
date: 2026-12-09
decision-makers: [Mariusz (phase-two plan Q11, Q12, Q13, Q16, Q22), phase-two V6 delivery]
---
# Continue a waiting activation in the same Session, fenced by pending input

## Context
Decision 0055 serializes clarification at Turn boundaries, and decision 0062 requires explicit assessments.
The configurable coordinator needed concrete semantics for a Stage that waits for humans: what waits, what continues it, who may answer, what it costs, and how an agent yields to input that arrives while its Turn runs.

## Decision
A Developer or Reviewer Turn waits by declaring its Stage's `needs_human_input` outcome.
The declaration ends the Turn, not the activation: the activation stays ACTIVE in its Stage, with no Turn and no Runtime Process, and its declaration moves unchanged to an append-only wait.
Only human input admitted for the activation's Participant ends the wait: the activation continues in a new Turn request of the same activation, Attempt, Stage, Participant and Agent Session, with that input delivered.
A continuation is no new activation, so it consumes no Stage activation budget and is not refused by the once-per-Stage bound.
Human input is admitted only while the Work Item has an active Attempt, and only from a `User` with write, maintain or admin permission; anything else is ignored without a receipt.
An answer is admitted for the Participant that asked its round, an amendment for the Participant of the input it amends, and steering for the Participant of the active activation; each Participant has its own current round.
`needs_human_input` is the only yield: its evidence is a published round of the activation that no delivered answer ended, or input admitted for the Participant and not yet delivered to it.
A non-waiting outcome is refused while such input is pending or while an assessment of the Participant is uncertain.
The continuation is submitted once the asking Turn's result is consumed, because its Session has an unfinished Turn until then.

## Rationale
Keeping the activation, Participant and Session preserves the agent's context and the Work Item's single active activation, so a wait is neither a failure nor a new Stage.
Only a delivered answer ends a round, so an answer that arrives before the Turn declares its wait continues it at once instead of stranding it.
Refusing handoff while input is pending keeps the promise of the receipt that the input is queued for the agent.
An empty-question request was rejected as a second yield: it asks nothing and cannot continue the Stage by itself.

## Consequences
A Human Handoff of the Attempt, whatever its cause, ends the waiting activation and closes its wait explicitly, so no later answer continues it; resuming such a Work Item needs its own decision.
A continuation that ends without an outcome hands off like any other Turn without one, while the waiting declaration itself is never a no-outcome ending.
Admission advances the Work Item's revision, so a declaration that observed the collaboration before the input arrived is retried.

## Links
- [Phase-two plan, section 3.10](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#310-human-interaction)
- [0055: Serialize Work Item clarification at Turn boundaries](0055-serialize-work-item-clarification-at-turn-boundaries.md)
- [0062: Use permanent short references and explicit agent assessments](0062-use-short-conversation-references-and-explicit-assessments.md)
- [0069: Project human-input waiting independently of Stage](0069-project-human-input-waiting-independently.md)
- [0075: Deliver every Turn result through one consumption path](0075-deliver-every-turn-result-through-one-consumption-path.md)
