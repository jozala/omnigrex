---
status: Accepted; extends 0086 and amends the hook rules of 0083
date: 2026-12-20
decision-makers: [Mariusz]
---
# Report to the Source Work Item through events and route exhausted budgets

## Context
A Dispatcher must learn when the Work Items it started finish, stop, or ask a human, and an `omnigrex_event` cannot leave its Work Item today.
Hooks of a Human Handoff, `on_cancel`, and ending outcomes emit no event, and budget exhaustion always hands off.
Mariusz settled the changes in the M7 design review (M7-Q16, Q24, Q36 to Q39, Q41, Q63, Q67, Q78) and asked to weigh letting agent comments trigger Stages instead.

## Decision
An `omnigrex_event` action may set `to: source` to deliver its event to the Source Work Item's latest Attempt, from any outcome, including ending ones and the waiting actions of `needs_human_input`, and from `on_handoff` and `on_cancel`.
An active source queues it like any event; a source in Human Handoff, completed, or cancelled, or a missing source, records it and starts nothing, and events never reactivate an Attempt.
The receiving Definition subscribes with `from: started`, and validation across the commit's Definitions requires a Workflow it may start to emit the event with `to: source` and the subscribing Stage to be budgeted.
Omnigrex also sends a built-in `work_item.closed` whenever a Started Work Item's Issue closes.
The receiving Stage's `event` input names the sender.
Events go only up, never from a source to its Started Work Items.
Within a Work Item, `on_handoff`, `on_cancel`, and ending outcomes still start no Stage, but `on_limit_exhausted` may route to a Stage of its own Work Item instead of handing off.
Omnigrex keeps ignoring events it, bots, and GitHub Apps cause.

## Rationale
An event wakes the receiver, which then reads the actual state, so supersession and dropped events cannot make it diverge.
Human Handoff means autonomy stopped, closing an Issue is the human's stop button, and an ending outcome that also continued would contradict itself; moving `ends_attempt` to the last Stage gives the same flow.
Budget exhaustion was the real case for handling a problem inside the Workflow, and the existing budget rule keeps that loop bounded.
Comments as triggers would duplicate the outcome channel without verified evidence, budgets, or an actor policy, and would open a prompt-injection and feedback-loop path.

## Consequences
This extends [decision 0086](0086-hand-off-between-stages-only-through-stage-outcomes.md) across Work Items and amends the hook rules of [decision 0083](0083-own-workflow-states-and-project-them-on-github.md).

## Links
[M7 plan](../plans/m7-dispatcher.md), [decision 0097](0097-let-a-dispatcher-start-work-items-that-the-started-workflow-admits.md).
