---
status: accepted
date: 2026-12-09
decision-makers: [Mariusz]
---
# End Work Items on Issue close and retry infrastructure failures within a deployment limit

[Decision 0110](0110-run-workflows-one-after-another.md) amends this record: it also closes a Work Item when its Change Proposal is merged; until milestone M8 delivers it, the behavior below stays.

Its closure rule is amended by [decision 0099](0099-merge-change-proposals-through-a-github-merge-stage.md): a closure defers to an active polling Stage whose kind has closing outcomes, such as `github_merge`, a closure that meets a pending completion of `merged` completes the Attempt instead of cancelling it, and the actions of `merged` are never skipped.

## Context
The configurable coordinator handed every Turn that ended without an outcome to a human, even when a worker died or a transport broke, and it ignored the Issue's lifecycle.
The legacy coordinator retried infrastructure failures and fenced work on Issue close, so phase two needed the same robustness in Workflow terms (plan sections 3.9 and 3.10, Q11 and Q12).

## Decision
A Turn that ends without an outcome for an infrastructure cause (`TURN_FAILED`) is retried in its activation, in the same Participant and Agent Session, up to the deployment's `OMNIGREX_INFRASTRUCTURE_RETRY_LIMIT` (0 to 10, default 1), before the `TURN_FAILED` Human Handoff.
A retry uses no Stage activation budget, and its Turn request records the request it retries (`RetryOf`), so the platform continues the retried Turn's mutation lineage on both bindings.
A retry is given the whole batch of human input that was delivered to the Turns of the requests it retries, along its `RetryOf` chain: the answers that continued a wait, a routed `/omnigrex steer` message, and input admitted between a continuation and its Turn's first preparation.
Preparing the retry again gives the same batch, a retired input is never given, and the clarification fence counts the batch as delivered to the retry, so the retry can assess it and declare its outcome.
A prerequisite conflict, including a frozen grant that is no longer the Role Policy at Launch, is not retried, and neither is a prompt that failed for a subscription prerequisite (an exhausted quota, rejected credentials, or a configuration the subscription does not allow), although it hands off with `TURN_FAILED`.
Neither are `PROMPT_FAILED`, `STEP_BUDGET_EXHAUSTED`, `NO_OUTCOME`, and `MUTATIONS_UNRECONCILED`.
A recovered Turn's mutation recovery scope carries the Change Proposal of the Turn's persisted intent at the head it pinned, with the head and base branches its Turn request froze, so a lost `submit_review` response of a recovered Reviewer Turn reconciles against that exact head, and the retry of the recovered Turn declares its outcome on the reconciled review instead of reviewing twice.
Closing the Issue ends the Work Item from any state: an ACTIVE Attempt becomes `CANCELLED` without a Handoff, its running Turn is stopped, its open waits close, its pending effects are skipped except the kinds below, the trigger labels of its queued requests are consumed, the Workflow's `on_cancel` actions run, and the Work Item's Participant retention is scheduled when it can succeed.
A closure skips every pending effect of the cancelled Attempt except four kinds, which run to their end: a stop of a running Turn, the consumption of a trigger label, such as the one of the ACTIVE activation, a Turn submission whose claim still holds, which the platform may yet accept, and a release of the Participant retention that was tried, as every claimed one was.
So a closure skips a release that was never tried, a Turn submission whose claim lapsed, tried or not, and every other pending effect, such as a GitHub comment or label action, whether it was tried or not.
The closure's retention runs after such a release, and it is scheduled only while the Work Item has a live Participant and no live retention: a release that is DONE released the retention, one that failed for good left it live, and one that retired every Participant as collected left nothing to retain.
A Participant is live when the platform provisioned it and did not collect it: a Turn submission of an activation running it was tried or is DONE, and it is not retired.
A Participant that a new Attempt appended, or re-pointed an activation to after the collection of its predecessor, is not live until its first Turn submission is tried, so a closure before that try schedules no retention that the platform would refuse.
Only an untried release, which the closure skipped, never took effect, so the retention it would have released stays the Work Item's one.
While the Issue is closed, every human trigger that would start an Attempt, the binding label included, is refused with a comment.
The refused binding label stays on the Issue, so its refusal says to reopen the Issue, then remove the label and add it again.
Reopening leaves the Work Item dormant until a binding, `omnigrex:run`, or a `reactivates: true` trigger starts its next Attempt, which ends the dormancy.
Every Attempt after the first starts through one path, the one of a resume and a reactivation: it carries an open Change Proposal, adopts the branch's open marked Pull Request, or works on the branch head after its Pull Request was closed, and its first effects release the Participant retention, which retires collected Participants for new identities with fresh Sessions, and retire the earlier Attempts' clarification rounds with the answers to them that no Turn received yet.
An `/omnigrex amend` of an input whose round is retired is admitted retired too, so it never reaches a Turn of the new Attempt; an amendment of a live input is delivered as before.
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
- A release that failed for good is taken to have left the retention live, which holds unless it cancelled the retention and lost every answer; the `Retention` port has no read of the platform's retention state.
  In that case only the Work Item's next Attempt, whose own release ends DONE, lets a later closure schedule the retention again; reopening and closing the Issue without a new Attempt schedules none, so the Work Item's Participants stay uncollected.
  The case leaks storage and never collects early, and operators see it as the error log "an effect of a Work Item failed for good" of the `release_retention` effect, with the Attempt's `EFFECT_FAILED` Human Handoff unless a closure had cancelled the Attempt.
- The refusal of a trigger on a closed Pull Request is reported once per Pull Request, kind of trigger, and Attempt, so a Pull Request closed again after a later Attempt is reported again.

## Links
- [Phase-two plan, sections 3.9 and 3.10](../plans/omnigrex-2.0-phase-2-configurable-coordinator.md)
- [0075: Deliver every Turn result through one consumption path](0075-deliver-every-turn-result-through-one-consumption-path.md)
- [0076: Continue a waiting activation in the same Session, fenced by pending input](0076-continue-waiting-activations-in-the-same-session.md)
- [0085: Reactivate from named finished states and restart dormant Work Items with any reactivating trigger](0085-reactivate-from-named-states-and-restart-dormant-work-items.md), which extends the dormant restart to every trigger whose `reactivates` names a state
