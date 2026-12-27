# Workflow Definitions

[Reference](README.md) · [Repository-owner guide](../repository-owners/README.md)

The files that define Workflows, how they present states, and the rules that apply across their members.

## Workflow Definition files

- Every file directly in `.omnigrex/workflows/` is a Definition, so keep nothing else there: a `README.md` or an `x.yml` is an invalid one.
- The file `.omnigrex/workflows/<name>.yaml` names the Workflow: `<name>` is lowercase words of letters and digits joined by hyphens, starts with a letter, and has at most 32 characters.
- A file has at most 64 KiB and holds exactly one YAML document, without anchors, aliases, or duplicate keys.
- A Stage, an outcome, and a Profile that a Stage names have a name of at most 64 characters; those of Stages and outcomes are lowercase letters, digits, and underscores that start with a letter.
- An agent Stage runs once per Attempt unless `max_activations_per_attempt`, from 1 to 1000, allows more: its default is 1, so a Stage in a loop, such as a CI repair, needs it.
  The next activation moves the Work Item to Human Handoff, unless the Stage [routes its exhausted budget](workflow-triggers.md#routing-an-exhausted-budget).

One invalid file makes every Workflow of the repository unusable.
[`omnigrex workflow-schema`](commands.md#workflow-schema) writes the schema of all members, and this page and the [other Workflow pages](README.md#workflows) explain them.

## State indicators

A Definition declares how the Issue shows the Work Item's states.
The optional top-level `states` member maps each state to an indicator, and a Stage's optional `status` member declares the indicator shown while its activation is active.
An indicator is an object with exactly one member named after its kind; the GitHub provider's only kind is `github_label`, whose value is a label name of 1 to 50 characters.

```yaml
version: 1
states:
  completed: {github_label: omnigrex:pr-ready}
  human_handoff: {github_label: omnigrex:needs-human}
  waiting_for_input: {github_label: omnigrex:waiting-for-input}
  idle: {github_label: omnigrex:idle}
stages:
  review:
    status: {github_label: omnigrex:reviewing}
    ...
```

| State | Shown while |
| --- | --- |
| `completed` | The latest Attempt is completed |
| `human_handoff` | The latest Attempt is in Human Handoff |
| `waiting_for_input` | An active activation of the latest Attempt waits for a human answer |
| `idle` | The latest Attempt is active, no Stage activation of it is active or queued, and no ending outcome is completing it |
| A Stage's `status` | The Stage's activation is active |

Every member is optional, and a state without an indicator shows nothing: Omnigrex has no default labels.
An Attempt is idle after an outcome that neither emits an `omnigrex_event` nor ends the Attempt, until a human trigger, such as an `omnigrex_action`, starts a Stage of it.
The `idle` state presents an active Attempt that waits for a person to start its next Stage; it is not an Attempt state of its own.
A Stage activation that waits for a human answer stays active, so its Attempt shows `waiting_for_input` and not `idle`.
Omnigrex presents the states again whenever they change and whenever a person removes an indicator that the Issue currently shows: it adds each `github_label` indicator whose state holds and removes each one whose state does not, whoever added it.
So a label that a person removes while its state lasts comes back, one that someone adds at the wrong time leaves with the next change, and the Issue shows at most one Stage status and never the completed and Human Handoff labels together.
Removing any other label, including an indicator whose state does not hold, presents nothing again.
An Attempt shows the indicators of its own Definition snapshot, so a Definition change on the default branch changes the labels only from the next Attempt on.
When a later Attempt's Definition renames an indicator, Omnigrex removes the label that an earlier Attempt showed under its old name, unless the latest Definition names it otherwise.
The Change Proposal carries no indicator.
A Work Item without a Linked Issue shows none anywhere, which Omnigrex only logs; when it gets its Issue, the Issue shows the states that hold then.

No Workflow Definition names a label that Omnigrex owns as an indicator, a `github_label` trigger, in a `github_label_add` or `github_label_remove` action, or in the `labels` of a `work_item_create` action, hooks included: a binding label `omnigrex:workflow:<name>` or `omnigrex:run`.
Omnigrex never binds an Issue through a label event, since it ignores the events that it causes: a human adds a binding label, or a Dispatcher's `create_work_item` starts the Work Item it creates directly.
A state's indicator belongs to that state only: it is neither another state's indicator nor a Stage status.
Several Stages may share one status, such as the Developer Stages of the development Workflow, since one Work Item has at most one active Stage.
No label action, `work_item_create` label, or `github_label` trigger names an indicator of its Definition, since Omnigrex maintains indicators itself.
Any other label, such as `omnigrex:completed`, is the repository's own label, which actions and triggers may use when no indicator declares it.

## Other Definition rules

No `omnigrex_event` action emits or sends the built-in `workflow.started` or `work_item.closed`.
The Workflow's `on_handoff` hook emits no `omnigrex_event` within its Work Item, since an Attempt in Human Handoff activates no Stage; it may send one to the Source Work Item with `to: source`, as [Events to the Source Work Item](started-work-items.md#events-to-the-source-work-item) describes.
A Stage's `on_limit_exhausted` hook may emit one `omnigrex_event`, which routes the exhausted budget within the Work Item instead of handing it off, as [Routing an exhausted budget](workflow-triggers.md#routing-an-exhausted-budget) describes.
The Workflow's `on_cancel` hook runs once when closing the Work Item or [a merge](merge-stage.md#closing-after-a-merge) cancels an ACTIVE Attempt, and emits no `omnigrex_event` within its Work Item either, since a cancelled Attempt activates no Stage; it too may send one with `to: source`.
An outcome with `ends_attempt: true` starts no Stage of its own Work Item, so a Definition whose ending outcome emits an event that a Stage of the Workflow subscribes to is rejected with the advice to move `ends_attempt` to the last Stage; the outcome may send the event with `to: source` instead.
An outcome of kind `blocked`, which a Developer, a Reviewer, a Planner, or a Dispatcher may declare, moves the Attempt to Human Handoff with its summary as the reason after its actions run; it neither ends the Attempt nor emits an event within its Work Item, though it may send one with `to: source`, and `omnigrex:run` then restarts the blocked Stage.
An outcome of kind `done`, which a Developer, a Reviewer, or a Dispatcher may declare, needs no Change Proposal or review evidence and may end the Attempt or emit an event; a Planner never declares it.
An outcome of kind `plan_published`, which only a Planner declares, needs the plan as its [Stage output](workflow-outcomes-and-actions.md) and may end the Attempt or emit an event.
Omnigrex numbers its plan revisions per Work Item, P1, P2, and so on, and records with each the default-branch commit that the Planner's Turn investigated: the commit of its latest `refresh_default_branch`, or else the commit its workspace started from.
A Work Item's current plan is its latest plan revision that a [publish Stage](publish-stage.md) with `document: plan` published, or its latest revision when none was published.
A revision written after the latest published one becomes the current plan only once a publish Stage publishes it, so pins and `get_plan` keep taking the published plan meanwhile.
A GitHub action may set `ignore_failure: true`: when it fails for good, the Attempt does not move to Human Handoff and the effects queued after it still run; an `omnigrex_event` action cannot ignore failure.
A `github_label_add`, `github_label_remove`, or `github_comment` action may set `on: change_proposal` to act on the Work Item's current Change Proposal instead of its Issue, as in `{github_label_add: work:ready, on: change_proposal}`; `on: issue` is the default.
That is the Change Proposal that the Work Item has recorded when the action is queued, or else the one open Pull Request of its branch that the Developer App opened with its marker, which Omnigrex looks for when it is the action's turn.
Every retry acts on the Pull Request that was found.
An action for which there is none is skipped and logged: it never runs, uses no retry, and never moves the Work Item to Human Handoff, whatever its `ignore_failure`.
A failure to look for it on GitHub counts as a failed try of the action.
Every label and comment action, also one with `on: change_proposal`, is skipped and logged in the same way when the Work Item has no Linked Issue.
A label, an `/omnigrex` command, or `omnigrex:run` on the Pull Request of such a Work Item does nothing either and is only logged; pushes to it and reviews of it still count.
The Issue's state indicators and every report stay on the Issue.
While the operator has [GitHub collaboration](../operators/github-collaboration.md) turned off, every Work Item counts as one without a Linked Issue.
An outcome of kind `needs_human_input` emits no `omnigrex_event` within its Work Item, though it may send one with `to: source`, which goes when its activation starts waiting: its label and comment actions are the waiting state's actions, which run each time its activation starts waiting, after the question is published; the wait has no end hook, so the continuation's outcome removes a label they added.
Label names are compared without regard to case, as GitHub compares them, and a Definition that breaks one of these rules, or a rule of its state indicators, rejects the binding like any invalid Definition.
