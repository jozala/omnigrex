---
status: Accepted; with 0084, supersedes 0059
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
An answer addresses the Participant that asked its round, an amendment the Participant of the input it amends, and a steer the active activation's Participant.
One rule queues all three: input for the active activation's Participant is queued only while its Stage defines a `needs_human_input` outcome, it declared no other outcome, and its Turn did not end unsettled; input for another Participant is queued until that agent next runs.
A Stage without a `needs_human_input` outcome cannot ask: `request_clarification` there is rejected without a round.
A non-waiting outcome and a native review are refused, in the same order and words, while delivered input is unassessed, input is pending, or an assessment is uncertain.

## Rationale
Keeping the activation and Session preserves the agent's context, so a wait is neither a failure nor a new Stage.
A receipt that says "queued" must be a promise that the agent reads the input.

## Consequences
- Input the running agent will not read is not queued, and the receipt says why: the Stage cannot pause, it declared its outcome, it is finishing, or no Stage runs.
  We refuse rather than deliver it to a later Stage that never asked.
- A receipt for another agent promises only delivery when that agent next runs.
- `submit_review` is fenced by the coordinator through the capability hooks on every platform; an exact retry returns its recorded result, and an unresolved round alone fences nothing.
- `request_clarification` without questions is always rejected and names `complete_stage(needs_human_input)` as the yield.
- A Human Handoff closes an open wait, so no later answer continues it.

## Links
- [Phase-two plan, section 3.10](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md#310-human-interaction)
- [0055: Serialize Work Item clarification at Turn boundaries](0055-serialize-work-item-clarification-at-turn-boundaries.md)
- [0062: Use permanent short references and explicit agent assessments](0062-use-short-conversation-references-and-explicit-assessments.md)
- [0069: Project human-input waiting independently of Stage](0069-project-human-input-waiting-independently.md)
- [0075: Deliver every Turn result through one consumption path](0075-deliver-every-turn-result-through-one-consumption-path.md)
- Supersedes, with [0084](0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md), [0059: Return durable checkpoint non-publication as an expected result](0059-return-durable-checkpoint-nonpublication.md) (noted 2026-12-12)
