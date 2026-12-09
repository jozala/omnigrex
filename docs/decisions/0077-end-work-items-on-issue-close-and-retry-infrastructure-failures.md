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
A retry of a continued Turn carries the answers that continued it, as the request it retries did, and they are delivered to the retry again, so it can assess them and declare its outcome.
A prerequisite conflict, including a frozen grant that is no longer the Role Policy at Launch, is not retried, and neither is a prompt that failed for a subscription prerequisite (an exhausted quota, rejected credentials, or a configuration the subscription does not allow), although it hands off with `TURN_FAILED`.
Neither are `PROMPT_FAILED`, `STEP_BUDGET_EXHAUSTED`, `NO_OUTCOME`, and `MUTATIONS_UNRECONCILED`.
A recovered Turn's mutation recovery scope carries the Change Proposal of the Turn's persisted intent at the head it pinned, with the head and base branches its Turn request froze, so a lost `submit_review` response of a recovered Reviewer Turn reconciles against that exact head, and the retry of the recovered Turn declares its outcome on the reconciled review instead of reviewing twice.
Closing the Issue ends the Work Item from any state: an ACTIVE Attempt becomes `CANCELLED` without a Handoff, its running Turn is stopped, its open waits close, its pending effects that never took effect are skipped, the trigger labels of its queued requests are consumed, the Workflow's `on_cancel` actions run, and the Work Item's Participant retention is scheduled when it can succeed.
A closure skips no effect that may already have taken effect or must not be lost: a Turn submission whose claim still holds, a release of the Participant retention that was claimed or tried, and the consumption of a trigger label, such as the one of the ACTIVE activation, all run to their end.
The closure's retention runs after such a release, and it is scheduled only while the Work Item has a live Participant and no live retention: a release that is DONE released the retention, one that failed for good left it live, and one that retired every Participant as collected left nothing to retain.
Only an untried release, which the closure skipped, never took effect, so the retention it would have released stays the Work Item's one.
While the Issue is closed, every human trigger that would start an Attempt, the binding label included, is refused with a comment.
Reopening leaves the Work Item dormant until a binding, `omnigrex:run`, or a `reactivates: true` trigger starts its next Attempt, which ends the dormancy.
Every Attempt after the first starts through one path, the one of a resume and a reactivation: it carries an open Change Proposal, adopts the branch's open marked Pull Request, or works on the branch head after its Pull Request was closed, and its first effects release the Participant retention, which retires collected Participants for new identities with fresh Sessions, and retire the earlier Attempts' clarification rounds with the answers to them that no Turn received yet.
A binding, and `omnigrex:run` of an Attempt that the closure cancelled, which has no Handoff to resume, start the Stage of `workflow.started`.
Merged work starts no Attempt: the refusal comment asks for a new Issue.

## Rationale
A retry of an infrastructure failure can succeed, while a prompt the provider refused, a subscription the provider does not serve, a conflict, or an exhausted budget would fail the same way, so retrying them only delays the human.
A provider-aborted prompt was an infrastructure failure for the legacy coordinator, but it is classified from the prompt's own evidence and is not transient often enough to justify a second paid prompt.
Reading the Issue's state from GitHub on each delivery makes close and reopen level-based, so redelivery and reordering are harmless.
Keeping one Work Item, its Participants, and its collaboration across Attempts preserves history and identity, and retiring old rounds keeps the earlier Attempt's questions from binding the new one.
One path for every later Attempt keeps a restart after a reopen from diverging from a resume in how it settles the Change Proposal, the retention, and the rounds.

## Consequences
- An operator can set the limit to 0 to hand off at the first infrastructure failure.
- A closed Work Item never runs another Turn, and an answer to its closed rounds is ignored silently.
- A reopened Issue continues its Work Item in the same Participants while retention has not collected them, and on new Participant identities once it has; only merged work needs a new Issue.
- A release that failed for good is taken to have left the retention live, which holds unless it cancelled the retention and lost every answer; the `Retention` port has no read of the platform's retention state, so that Work Item stays without a retention until its next Attempt or closure.
- The refusal of a trigger on a closed Pull Request is reported once per Pull Request, kind of trigger, and Attempt, so a Pull Request closed again after a later Attempt is reported again.

## Links
- [Phase-two plan, sections 3.9 and 3.10](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md)
- [0075: Deliver every Turn result through one consumption path](0075-deliver-every-turn-result-through-one-consumption-path.md)
- [0076: Continue a waiting activation in the same Session, fenced by pending input](0076-continue-waiting-activations-in-the-same-session.md)
