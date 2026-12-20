---
status: accepted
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

## Links
[M7 plan](../plans/m7-dispatcher.md).
