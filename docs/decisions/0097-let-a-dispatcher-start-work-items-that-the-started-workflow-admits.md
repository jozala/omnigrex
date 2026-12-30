---
status: Accepted; extends 0093; later changes noted in the record
date: 2026-12-20
decision-makers: [Mariusz]
---
# Let a Dispatcher start Work Items that the started Workflow admits

## Context
A milestone delivered in vertical slices needs one Work Item per slice, started in dependency order, without a human relay.
Until now only a human binds a Work Item: Omnigrex ignores events it causes, so it cannot bind by labelling, and a Planned Issue starts nothing ([decision 0093](0093-show-a-stage-output-on-github-through-definition-actions.md)).
Mariusz settled the replacement in the M7 design review (M7-Q2, Q4, Q6, Q11 to Q15, Q17 to Q19, Q21 to Q23, Q28, Q40, Q49, Q64, Q71, Q72, Q77).

## Decision
A new Role, the Dispatcher (`DISPATCHER`), manages Work Items on the human's behalf; in M7 it alone holds `create_work_item`, its policy also holds `list_work_items`, it declares `done`, `needs_human_input`, or `blocked`, and it never writes to the repository or acts on another Work Item.
`create_work_item` creates an Issue in the same repository and binds it to a named Workflow in one idempotent call keyed per Source Work Item, records the link and any `depends_on` in PostgreSQL, and mirrors the link as a GitHub sub-issue without depending on it.
The started Workflow admits it through `started_by`, which names source Workflows with a required `max_per_source`; without `started_by`, only a human binding label starts a Workflow, as before.
Links form a tree, nesting is allowed, existing Issues cannot be linked, and a link never changes.
The new Issue shows the binding label, and re-adding it restarts a dormant Started Work Item without a `started_by` check; rebinding it to another Workflow keeps the link and needs human admission.
Closing a source closes none of them; a built-in comment lists those still open.
`depends_on` is recorded and shown but not enforced in M7.

## Rationale
A tool for a dedicated Role keeps authority in the Role Policy and limits in the Definition, instead of an orchestration-specific Stage block, which Mariusz rejected as not generic.
Binding in the coordinator leaves untouched the rule that Omnigrex ignores its own events.
Opt-in on the started side means no agent starts a Workflow unless its own Definition says so.
The Planner works "without authorizing implementation", so starting work needed a separate Role, whose name implies neither leadership, which stays with the human, nor the application.

## Consequences
This extends decision 0093: Planned Issues remain, and a Started Work Item is a separate concept.
Recorded `depends_on` lets a later milestone start Work Items deterministically.

## Amendments
2026-12-21: the orchestrator decided during M7 slice S9 delivery to add two members to the latest Attempt that `list_work_items` shows, adding to M7-Q28's field list, which still shows no comments, bodies, or agent outputs.
A newer event for a Stage supersedes a queued one, so a slice's `slice.asks` or `slice.stopped` can be lost while the Dispatcher is busy, and a slice that waits or stops a second time, even at the same Stage with the same cause, looked the same as the wait or stop the Dispatcher already relayed.
`state_since` is the RFC 3339 time since when the Attempt is in its state: for `waiting_for_input`, when its open wait began; for `human_handoff`, when the Human Handoff happened; for `idle`, when its last activation ended; it is absent for any other state and for a time Omnigrex did not record.
In Human Handoff, `active_stage` is the Stage that a resume restarts.
A Dispatcher relays a slice again when its state or `state_since` differs from the one it relayed.
Migration 000013 records when a wait began and when an activation ended, both immutable and NULL for the records made before it; the Handoff's time was already recorded.
2026-12-24: a Started Work Item no longer begins with an Issue (UI-Q31, Q33, Q51; [decision 0106](0106-own-work-items-in-omnigrex.md)).
`create_work_item` stores the Work Item, its link, its Pinned plans, an entry in both conversations, and its first Attempt in one write, which also decides a repeated key and `max_per_source`, for calls at once too.
So the reservation of a key, the binding of the created Issue, its recovery by the effect worker, and the closure of an Issue before its binding are gone, and a call that fails created nothing.
When the Source Work Item has a Linked Issue at that moment, mirroring creates one for the new Work Item and adds it as a sub-issue; it retries both, holds up no Workflow, and shows a failure on the created Work Item.
An Issue that the source gets later changes nothing.
The Issue does not get the binding label, because nothing decides by it and the Work Item shows its Workflow ([decision 0110](0110-run-workflows-one-after-another.md)); adding it still restarts a dormant Started Work Item without a `started_by` check.
The source's Issue gets no linking comment, because the sub-issue and the "Started from #N" line link both ways; the comment on closing the source stays and names Work Items as `W-<n>`, as the tools, events, and entries do.
`list_work_items` shows a Work Item's `state` instead of the state of its Issue.

## Links
[M7 plan](../plans/m7-dispatcher.md).
