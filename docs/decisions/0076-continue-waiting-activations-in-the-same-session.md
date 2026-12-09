---
status: accepted
date: 2026-12-09
decision-makers: [Mariusz]
---
# Continue a waiting activation in the same Session, fenced by pending input

## Context
Decisions 0055 and 0062 serialize clarification at Turn boundaries and require explicit assessments.
The configurable coordinator needed concrete semantics for a Stage that waits for humans.

## Decision
A Developer or Reviewer Turn waits by declaring its Stage's `needs_human_input` outcome, the only yield.
The declaration ends the Turn, not the activation: it stays ACTIVE with an append-only wait.
Only human input admitted for its Participant ends the wait, and the activation continues in a new Turn of the same Session with that input delivered, consuming no activation budget.
Human input is admitted only during an active Attempt and only from a `User` with write, maintain or admin permission.
An answer goes to the Participant that asked its round, and an amendment to the Participant of the input it amends.
A steer is queued for the active activation's Participant only while its Stage defines a `needs_human_input` outcome and the activation has declared no other outcome.
A non-waiting outcome and a native review are refused, in the same order and words, while delivered input is unassessed, input is pending, or an assessment is uncertain.

## Rationale
Keeping the activation and Session preserves the agent's context, so a wait is neither a failure nor a new Stage.
A receipt that says "queued" must be a promise that the agent reads the input.

## Consequences
- A steer to a Stage that cannot pause, to an activation that already declared its outcome but is not yet settled, or between activations is not queued, and the human gets a receipt saying why.
  We refuse rather than deliver late input to the next Stage, so no input changes a Stage that never saw it.
- `submit_review` is fenced by the coordinator through the capability hooks on every platform, and the Store no longer guards review tools.
  An open or unresolved round alone fences nothing.
- `request_clarification` without questions is always rejected and names `complete_stage(needs_human_input)` as the yield.
- A Human Handoff closes an open wait, so no later answer continues it.

## Links
- [Phase-two plan, section 3.10](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#310-human-interaction)
- [0055: Serialize Work Item clarification at Turn boundaries](0055-serialize-work-item-clarification-at-turn-boundaries.md)
- [0062: Use permanent short references and explicit agent assessments](0062-use-short-conversation-references-and-explicit-assessments.md)
- [0069: Project human-input waiting independently of Stage](0069-project-human-input-waiting-independently.md)
- [0075: Deliver every Turn result through one consumption path](0075-deliver-every-turn-result-through-one-consumption-path.md)
