# Started Work Items

[Reference](README.md) · [Repository-owner guide](../repository-owners/README.md)

A Dispatcher Stage starts Work Items with `create_work_item`: one call creates a Work Item in the same repository and starts a Workflow on it.
The new Work Item is a Started Work Item, and the Work Item whose Dispatcher started it is its Source Work Item.

```mermaid
sequenceDiagram
  participant D as Dispatcher Stage
  participant O as Omnigrex
  participant S as Started Work Item
  D->>O: create_work_item
  O->>S: create it, pin the plans, start its Workflow
  S->>O: omnigrex_event with to: source
  O->>D: activate the Stage that subscribes with from: started
  S->>O: closed, by a person or after its merge
  O->>D: work_item.closed
```

A Definition's optional top-level `started_by` lists what may start its Workflow:

```yaml
started_by:
  - human
  - workflow: milestone
    max_per_source: 40
```

| Entry | Admits |
| --- | --- |
| `human` | A person who starts the Workflow, by the binding label `omnigrex:workflow:<name>` on the Issue or [in Omnigrex itself](acting-in-omnigrex.md) |
| `workflow: <name>` | The Work Items that a Dispatcher of the Workflow `<name>` starts, at most `max_per_source`, from 1 to 1000, from one Source Work Item across all its Attempts |

Without `started_by`, only a person starts the Workflow.
Without `human`, a start by a person is refused with the reason, whether the Work Item is new or ran another Workflow before.
One start is admitted all the same: a Started Work Item restarts with the binding label of the Workflow that a Dispatcher started it into, because it was admitted when it was created.
That holds also when the Work Item ran another Workflow since.
A person who starts any other Workflow on a Started Work Item keeps its link to its Source Work Item, and that Workflow's `started_by` must list `human`.
`started_by`, when present, must list at least one entry.
A `workflow` entry needs `max_per_source`, names a Workflow at most once, and must name a Workflow that the default branch defines, or the Definitions are invalid: doctor fails and binding is rejected.
The binding label of the Workflow that a Dispatcher started the Work Item into, `omnigrex:run`, and a reactivating trigger restart a dormant Started Work Item without a `started_by` check, as the [resume and reactivation](resume-and-reactivation.md) rules describe.

`create_work_item` takes these arguments besides its `operation_id`:

| Argument | Contract |
| --- | --- |
| `key` | Required, 1 to 64 characters, ASCII letters and digits, `_`, `.`, `:`, and `-`, starting with an ASCII letter or digit: the work's name within the Source Work Item, such as `S3` |
| `workflow` | Required: the Workflow to start |
| `title` | Required, 1 to 256 characters: the new Work Item's title |
| `body` | Required: the new Work Item's description, Markdown of at most 60,000 bytes of UTF-8 |
| `labels` | Optional, at most 20 distinct labels of 1 to 50 characters: the labels of the new Work Item's Linked Issue, when it gets one |
| `depends_on` | Optional, at most 100 distinct keys, each with the pattern of `key`: the keys of Work Items that the Source Work Item already started and that this one depends on |

Before it creates anything, the call is checked against the default branch and refused with the reason when the Definitions are invalid, the Workflow is missing, its `started_by` does not admit the Source Work Item's Workflow, the Source Work Item already started `max_per_source` Work Items into it, a label is one that Omnigrex owns or an indicator of its Definition, or the body would not fit in an Issue.
It is also refused, with the key, when a `depends_on` key is the call's own key, or names no Work Item that the Source Work Item started, as a key that only another Source Work Item used.
The same key with the same Workflow, title, body, labels, and `depends_on` returns the Started Work Item that the key already names, and with any of them changed the call is refused; labels compare without regard to case or order, `depends_on` keys without regard to order, and omitted labels or `depends_on` are the same as an empty list.
Omnigrex records `depends_on` with the link and shows it, but does not act on it: it starts, holds back, or orders no Work Item by its dependencies, and it mirrors no dependency on GitHub.

The Work Item, its link to the Source Work Item, its [Pinned plans](../../CONTEXT.md), an entry in both conversations, and the first Attempt at the Stage of `workflow.started` are stored in one step or not at all.
So a call that fails created nothing, and calling again with the same key creates the Work Item, while a call whose answer got lost finds it.
Two calls at once with one key create one Work Item, and `max_per_source` holds for calls at once too.
The result names the Work Item, such as `W-12`.
Its description is by the agent, so the built-in Role guidance treats it as context unless the started Workflow's Stage instructions name the description as the requirement, as for a Planned Work Item.
Omnigrex leaves the credentials of the Dispatcher's Turn out of the title and the description.
The Work Items that one Dispatcher Turn starts have their first Turns submitted in the order it started them, unless a failure delays one, so a Dispatcher sets their priority by the order of its calls; Omnigrex has no priority field.
A Work Item has at most one Source Work Item, and the link never changes.

## The Issue of a created Work Item

A Work Item that `create_work_item` or a [`work_item_create` action](workflow-outcomes-and-actions.md) creates gets a Linked Issue when the Work Item it comes from has one at that moment, and otherwise none.
An Issue that the other Work Item gets later changes nothing.
[Mirroring](work-item-conversation.md#mirroring-to-the-linked-issue) creates the Issue a moment later through the Developer App, and nothing waits for it: while GitHub fails, the new Work Item runs its Workflow without the Issue.
The Issue has the title, the description, and the labels that the call or the action names; no binding label shows that a Workflow runs on it.
After the description, the [marked block](work-item-conversation.md#mirroring-to-the-linked-issue) of what Omnigrex adds says "Started from #N", or "Planned in #N" for `work_item_create`, with the Issue of the other Work Item, and has a "Depends on" line for each Work Item of `depends_on`, in the call's order.
These lines are no part of the Work Item's description.
A mention in a description that an agent wrote stays live only for the human participants of the other Work Item's Issue, and none does in a quoted summary.

Omnigrex then adds the Issue as a GitHub sub-issue of the other Work Item's Issue.
The sub-issue is presentation only: the link that Omnigrex recorded stays the authority, which `list_work_items` reads, and a human who removes the sub-issue, or moves it under another parent, changes no link.
The creation and the sub-issue are retried like all mirroring.
When GitHub refuses the sub-issue for good, such as when the parent already has the most sub-issues that GitHub allows, Omnigrex gives it up, the Issue stays linked, and the failure shows on the created Work Item.
Omnigrex tries a creation or a sub-issue that it gave up again when the created Work Item gets a title or description that the Issue lacks, or is closed or reopened in Omnigrex, or closed after a merge; closing or reopening the Issue on GitHub does not.
A created Work Item without an Issue also gets one when somebody asks for it in Omnigrex again or links another Issue.

A retry finds an Issue whose creation GitHub answered too late by its hidden marker and the Developer App as its author, among the Issues created since Omnigrex asked for it, less one hour.
Deleting or transferring the created Issue, or removing its marker, before that can lead to a second Issue, and so can a coordinator clock more than an hour ahead of GitHub's.
A binding label that somebody adds to the Issue in the moment before Omnigrex recorded its number can bind the Issue to a new Work Item, and the created one then stays without an Issue.

## Events to the Source Work Item

A Started Work Item reports to its Source Work Item through events; no event goes from a Source Work Item down to its Started Work Items.
An `omnigrex_event` action with `to: source` sends its event to the Source Work Item instead of emitting it within its own Work Item:

```yaml
      implemented:
        kind: done
        ends_attempt: true
        actions:
          - omnigrex_event: slice.finished
            to: source
```

`source` is the only value of `to`, and an action without it emits the event within its Work Item.
An agent Stage's outcome, including a `needs_human_input` outcome, a `github_checks`, `github_merge`, or `repository_publish` outcome, `on_handoff`, and `on_cancel` may send events; `on_start` and `on_limit_exhausted` may not.
An event sent by an outcome carries the outcome, its summary, and its Stage output, redacted unless the action sets `redact: false`; an event sent by `on_handoff` carries the Human Handoff's cause and its detail, redacted, and one sent by `on_cancel` says why the Attempt was cancelled: because the Issue or the Work Item was closed, or because the Change Proposal was merged.
Every event names the sender's Stage: the Stage of the outcome, or of the activation that the hook ran on.
The Work Item records the event with its outcome or hook and delivers it once to the Source Work Item's latest Attempt.
The events of an outcome that ends the Attempt are delivered after its other actions and the Attempt's completion, so the Source Work Item usually sees it completed; when one of those actions fails for good, the Attempt moves to Human Handoff instead and the events are still delivered.
After `merged` of a Workflow that closes after a merge, the Attempt ends before those actions run, and one that fails for good is only logged.
A Human Handoff or the closure of the Issue never drops a delivery that is already queued.

Omnigrex itself sends the built-in event `work_item.closed` to the Source Work Item whenever a Started Work Item is closed, whatever its Attempt's state: by a human, or [after the merge](merge-stage.md#closing-after-a-merge) of its Change Proposal.
The event names no Stage.

A Stage of the Source Work Item's Workflow subscribes to these events with a trigger that sets `from: started`:

```yaml
  dispatch:
    profile: dispatcher
    inputs: [work_item, {event: {optional: true}}]
    max_activations_per_attempt: 10
    triggers:
      - omnigrex_event: workflow.started
      - omnigrex_event: slice.finished
        from: started
      - omnigrex_event: work_item.closed
        from: started
```

A trigger with `from: started` matches only events that a Started Work Item sent, and a trigger without it matches only events of its own Work Item, so the two with the same name are separate subscriptions; at most one Stage holds each.
`workflow.started` never comes from a Started Work Item, so a trigger `{omnigrex_event: workflow.started, from: started}` is rejected, as is `from` on any trigger kind but `omnigrex_event`.
The receiving Stage must be of a budgeted kind, such as an agent Stage, whose `max_activations_per_attempt` bounds how often its Started Work Items wake it, so a `github_checks` Stage cannot subscribe.
It may take the `event` input, which names the sender, such as `W-12`, its Workflow, and its Stage; such a trigger never gives the `change_proposal` input, since the event carries no head of the Source Work Item's Change Proposal, so the Stage may take it only as optional.
Validation, which covers every Definition of the default branch at once, requires a Workflow whose `started_by` admits the subscribing Workflow to send each subscribed event with `to: source`, except `work_item.closed`; a Workflow may send an event that nothing subscribes to.

The subscribing Stage is the one in the Source Work Item's current Attempt's Definition snapshot.
While that Attempt is active, running, idle, or waiting for an answer, the event requests the Stage like any `omnigrex_event`: a newer request replaces the queued one, and the Stage's budget applies, with its `on_limit_exhausted` routing or the Human Handoff that follows an exhausted budget.
While the Attempt is in Human Handoff, completed, completing, or cancelled, the event is recorded and logged and starts nothing, since events never start an Attempt; a human trigger with `reactivates`, such as an `omnigrex_action` trigger with `reactivates: [completed]`, wakes a completed Source Work Item.
An event that no Stage subscribes to, and an event of a Work Item that no Dispatcher started, such as one that a human started, are recorded and logged and start nothing.

## Reading Started Work Items

A Dispatcher reads the Work Items that its Work Item started with `list_work_items`, which takes no arguments, the one started last first.
Each listed Work Item shows:

| Member | Meaning |
| --- | --- |
| `key` | The key that `create_work_item` started it under |
| `work_item` | Its name, such as `W-12` |
| `title` | Its title |
| `workflow` | Its Workflow, the latest that was started on it |
| `depends_on` | The names of the Work Items it depends on, an empty list for none |
| `state` | `open` or `closed` |
| `attempt` | Its latest Attempt: `state` is `active`, `idle`, `waiting_for_input`, `human_handoff`, `completed`, or `cancelled`; `active_stage` is the Stage that runs, waits for an answer, or is queued first, and in Human Handoff the Stage that a resume restarts; `handoff_cause` is the cause of a Human Handoff, such as `BLOCKED`; `state_since` is the RFC 3339 time since when it waits for an answer, is in Human Handoff, or is idle, absent for any other state |
| `change_proposal` | Its Change Proposal, if it has one: `number`, `head` and `head_branch`, and `state`, which GitHub reads now as `open`, `merged`, `closed`, or `replaced` when its number names another Pull Request |

It shows no comments, descriptions, summaries, or Stage outputs, so a Dispatcher reads the state here each time it wakes, and an event only wakes it.
A Work Item that waits or stops a second time, even at the same Stage with the same cause, shows a new `state_since`, so a Dispatcher can tell it from the first, also when a newer event replaced the one that it sent.
When GitHub fails a Change Proposal read, the call fails, tells the agent to call again, and logs a warning.

## Closing a Source Work Item

Closing a Source Work Item, such as by closing its Issue, ends only that Work Item: its Started Work Items continue, and Omnigrex closes none of them.
When any of them is open, Omnigrex says so in the conversation of the closed one, and in a comment on its Issue, with the name of each open Started Work Item, such as `W-12`, oldest first, whatever the state of the source's Attempt and whatever its Definition configures.
Each closure says it once; with none open, it says nothing.
A `create_work_item` call that is under way when the source closes or moves to Human Handoff starts nothing, unless it created its Work Item before that.
The comment is presentation only: when GitHub refuses it, such as on a locked Issue, Omnigrex logs the failure and moves nothing to Human Handoff.

## Pinned plans and `get_plan`

A Started Work Item references, from its creation, the plans it was started under: its Pinned plans.
When `create_work_item` creates a Started Work Item, the Work Item pins the Source Work Item's [current plan](workflow-definitions.md#other-definition-rules), if it has one, and every plan the Source Work Item pinned, up to the Work Item that no Dispatcher started, at the revisions the Source Work Item pinned.
A Source Work Item without a plan of its own passes its Pinned plans on unchanged, so a Work Item nested under a Dispatcher-only Workflow still reads the milestone plan above it.
The pins never change: a later plan revision of a source, such as after `/omnigrex replan`, never moves an existing pin, and only the Work Items created after it pin the newer revision.
A pin is a reference to the revision that Omnigrex already keeps with its declaration, so nothing is copied into the new Work Item.

Every Role's agent reads them with the read tool `get_plan`:

| Call | Returns |
| --- | --- |
| No arguments | An index of the Work Item's own plan revisions, newest first, each marked `published` true or false, with its current plan marked `current`, and of its Pinned plans, nearest source first, each numbered by its `level` from 1; every entry names its Work Item, such as `W-12`, its revision, such as `P2`, and the default-branch commit its Planner's Turn investigated. The answer also holds the text of the Work Item's current plan, or a note when it has no plan of its own. |
| `level` | The text of one Pinned plan, `1` for the nearest pinned plan, as the index numbers it; a source without a plan of its own pins nothing and has no level |
| `revision` | The text of one of the Work Item's own revisions, named as the index names it, such as `P1` |

A call returns one plan at most: a call with both `level` and `revision` is refused, and one that names a plan the Work Item does not hold returns no plan and says what the Work Item holds.
The texts are the Stage outputs as declared, without the deployment's credentials, as Omnigrex publishes them by default.
A plan is Omnigrex-authored text: the built-in Role guidance treats it as context unless the Stage instructions name it as the requirement, so a Stage that must follow its source's plan says so, for example "Implement the slice of the milestone plan that `get_plan` returns at level 1".
Plan revisions and pins are kept as long as their Work Item's records, also after the Work Items are closed; Omnigrex has no plan-specific retention.
