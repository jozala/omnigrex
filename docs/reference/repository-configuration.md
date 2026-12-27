# Repository configuration reference

[Reference](README.md) · [Repository-owner guide](../repository-owners/README.md)

## File authority

| Path | Source revision | Purpose |
| --- | --- | --- |
| `.omnigrex/team/*.md` | One pinned latest default-branch commit before each Turn | Required Agent Profiles |
| `.omnigrex/workflows/<name>.yaml` | The latest default-branch commit when a Workflow starts on the Work Item, and again for each later Attempt | Workflow Definitions, validated against [`omnigrex workflow-schema`](commands.md#workflow-schema) |
| `.omnigrex/environment.yaml` | Same commit as Profiles | Optional image/platform/capability request for new Participants |
| `.omnigrex/turn-configuration.yaml` | Same commit as Profiles | Optional disk-backed tool-path requests for configured Roles |
| `.agents/skills/<name>/SKILL.md` | Prepared working checkout | Explicitly authorized engineering procedures |
| `mise.toml` and its scripts/hooks | Actual working checkout | Repository tool installation and activation |

Default-branch configuration authority does not imply default-branch skills or tool installation during Change Proposal review.
Unknown configuration is rejected rather than silently ignored.

The legacy-equivalent template is this repository's [`.omnigrex/workflows/development.yaml`](../../.omnigrex/workflows/development.yaml); [Adopt the development Workflow](../repository-owners/development-workflow.md) explains how to copy and change it.
The `milestone` and `slice` templates, [`.omnigrex/workflows/milestone.yaml`](../../.omnigrex/workflows/milestone.yaml) and [`.omnigrex/workflows/slice.yaml`](../../.omnigrex/workflows/slice.yaml), deliver a milestone in slices with the primitives below; [Deliver a milestone](../repository-owners/deliver-a-milestone.md) explains them.

## Agent Profiles

| Field | Contract |
| --- | --- |
| `name` | Stable repository-local identity, lowercase letters/digits/hyphens/underscores |
| `role` | Role ID, `DEVELOPER`, `REVIEWER`, `PLANNER`, or `DISPATCHER` |
| `runtime` | `pi-rpc/v2` |
| `model` | Exact `provider/model` supported by the image and supplied credentials |
| `thinking` | Optional `off`, `minimal`, `low`, `medium`, `high`, `xhigh`, or `max`; vocabulary validity is distinct from model-specific support, verified against the actual Pi runtime |
| `max_steps` | Optional positive decimal integer (1..2147483647) or `unlimited`; omission inherits the operator default; see [step budgets](agent-step-budgets.md) |
| `permissions` | Nonempty map of supported local permission names to `allow` or `deny` |

Supported local permissions are `read`, `edit`, `write`, `bash`, `grep`, `find`, `ls`, and `skill`.
Omitted permissions default to deny; Reviewer and Dispatcher `edit`/`write` cannot be allowed.
MCP capabilities are authorized independently.
Delegation, unknown Profile fields, and unknown permissions are unsupported.
Every direct lowercase Markdown child of `.omnigrex/team/` is treated as configuration.
A Workflow Stage names the Profile of its Turns; the coordinator reads it at the commit of the Attempt's Definition snapshot.
Several Profiles may share a Role, and each Stage names one of them.
A Planner Profile serves a Stage whose outcomes are of kind `plan_published`, `needs_human_input`, or `blocked`, such as the planning Stage of the [planned-development Workflow](../repository-owners/planning-workflow.md) or the `planning` Stage of the [new-Issue planning](../repository-owners/new-issue-planning.md) template.
A Dispatcher Profile serves a Stage whose outcomes are of kind `done`, `needs_human_input`, or `blocked`, and manages Work Items on the human's behalf by [starting Work Items](#started-work-items) with `create_work_item` and reading their state with [`list_work_items`](#reading-started-work-items).
Its Role Policy holds `get_work_item`, `list_conversation`, `post_message`, `create_work_item`, `list_work_items`, `complete_stage`, `get_plan`, and the clarification tools, and no repository write or Change Proposal tool; it edits no files and discards its workspace.
Only the Dispatcher holds `create_work_item`.
Every Role holds [`get_plan`](#pinned-plans-and-get_plan), which reads the Work Item's plan revisions and the plans it was started under.
Doctor and binding share the validation of the repository configuration: the coordinator's Definition loader with the GitHub provider's rules, at one default-branch commit.
It covers every Workflow Definition with the rules of its labels and [state indicators](#state-indicators), and every Agent Profile, whether or not a Stage names it.
A configuration that fails this validation fails doctor and makes binding reject the label with the same reason.
Binding also rejects a label for reasons doctor cannot see, since they depend on the label or the Issue: a repository without Workflow Definitions, a label that names no Workflow of the default branch, a Workflow whose [`started_by`](#started-work-items) lists no `human`, a closed Issue, an active Attempt of another Workflow, and a Change Proposal that was merged.
Doctor also qualifies each Profile's runtime and the repository's development environment, which binding does not check.
Every Definition must have a Stage that `workflow.started` activates, since it could never start otherwise.
A Definition without one makes the whole set of Definitions invalid, as any invalid Definition does: doctor fails, the binding of every Workflow of the repository is rejected, and a resume or reactivating trigger of any Work Item of the repository is refused.
A repository without Workflow Definitions passes the check with a notice, since its binding labels will be rejected.
A repository that still holds `.omnigrex/github.yaml`, the GitHub settings file that Omnigrex read before the Definitions declared their state indicators, passes with a notice that the file is ignored; binding ignores it too, whatever it holds.

`max` is Pi's native maximum reasoning level and is distinct from `xhigh`; neither is substituted for the other.
A valid vocabulary value passes discovery, but the selected model must also advertise it through `get_available_thinking_levels`.
Unsupported or silently clamped selections fail during runtime preparation and doctor before any prompt is admitted, without fallback or downgrade.

The body follows strict YAML front matter and holds preferences/instructions.
Filename changes preserve identity when `name` remains unchanged.
Do not put secrets or a directory README among the Profiles.
See [configuration examples](../repository-owners/configure-agents.md).

## Workflow Definition files

- Every file directly in `.omnigrex/workflows/` is a Definition, so keep nothing else there: a `README.md` or an `x.yml` is an invalid one.
- The file `.omnigrex/workflows/<name>.yaml` names the Workflow: `<name>` is lowercase words of letters and digits joined by hyphens, starts with a letter, and has at most 32 characters.
- A file has at most 64 KiB and holds exactly one YAML document, without anchors, aliases, or duplicate keys.
- A Stage, an outcome, and a Profile that a Stage names have a name of at most 64 characters; those of Stages and outcomes are lowercase letters, digits, and underscores that start with a letter.
- An agent Stage runs once per Attempt unless `max_activations_per_attempt`, from 1 to 1000, allows more: its default is 1, so a Stage in a loop, such as a CI repair, needs it.
  The next activation moves the Work Item to Human Handoff, unless the Stage [routes its exhausted budget](#routing-an-exhausted-budget).

One invalid file makes every Workflow of the repository unusable.
[`omnigrex workflow-schema`](commands.md#workflow-schema) writes the schema of all members, and the sections below explain them.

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

No Workflow Definition names a label that Omnigrex owns as an indicator, a `github_label` trigger, in a `github_label_add` or `github_label_remove` action, or in the `labels` of a `work_item_create` action, hooks included: a binding label `omnigrex:workflow:<name>`, `omnigrex:run`, or `omnigrex:plan`.
Omnigrex never binds an Issue through a label event, since it ignores the events that it causes: a human adds a binding label, or a Dispatcher's `create_work_item` starts the Work Item it creates directly.
A state's indicator belongs to that state only: it is neither another state's indicator nor a Stage status.
Several Stages may share one status, such as the Developer Stages of the development Workflow, since one Work Item has at most one active Stage.
No label action, `work_item_create` label, or `github_label` trigger names an indicator of its Definition, since Omnigrex maintains indicators itself.
Any other label, such as `omnigrex:completed`, is the repository's own label, which actions and triggers may use when no indicator declares it.

## Other Definition rules

No `omnigrex_event` action emits or sends the built-in `workflow.started` or `work_item.closed`.
The Workflow's `on_handoff` hook emits no `omnigrex_event` within its Work Item, since an Attempt in Human Handoff activates no Stage; it may send one to the Source Work Item with `to: source`, as [Events to the Source Work Item](#events-to-the-source-work-item) describes.
A Stage's `on_limit_exhausted` hook may emit one `omnigrex_event`, which routes the exhausted budget within the Work Item instead of handing it off, as [Routing an exhausted budget](#routing-an-exhausted-budget) describes.
The Workflow's `on_cancel` hook runs once when closing the Work Item or [a merge](#closing-after-a-merge) cancels an ACTIVE Attempt, and emits no `omnigrex_event` within its Work Item either, since a cancelled Attempt activates no Stage; it too may send one with `to: source`.
An outcome with `ends_attempt: true` starts no Stage of its own Work Item, so a Definition whose ending outcome emits an event that a Stage of the Workflow subscribes to is rejected with the advice to move `ends_attempt` to the last Stage; the outcome may send the event with `to: source` instead.
An outcome of kind `blocked`, which a Developer, a Reviewer, a Planner, or a Dispatcher may declare, moves the Attempt to Human Handoff with its summary as the reason after its actions run; it neither ends the Attempt nor emits an event within its Work Item, though it may send one with `to: source`, and `omnigrex:run` then restarts the blocked Stage.
An outcome of kind `done`, which a Developer, a Reviewer, or a Dispatcher may declare, needs no Change Proposal or review evidence and may end the Attempt or emit an event; a Planner never declares it.
An outcome of kind `plan_published`, which only a Planner declares, needs the plan as its [Stage output](#outcome-guidance-and-published-output) and may end the Attempt or emit an event.
Omnigrex numbers its plan revisions per Work Item, P1, P2, and so on, and records with each the default-branch commit that the Planner's Turn investigated: the commit of its latest `refresh_default_branch`, or else the commit its workspace started from.
A Work Item's current plan is its latest plan revision that a [publish Stage](#publish-stage-repository_publish-stages) with `document: plan` published, or its latest revision when none was published.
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

## Started Work Items

A Dispatcher Stage starts Work Items with `create_work_item`: one call creates a Work Item in the same repository and starts a Workflow on it.
The new Work Item is a Started Work Item, and the Work Item whose Dispatcher started it is its Source Work Item.
A Definition's optional top-level `started_by` lists what may start its Workflow:

```yaml
started_by:
  - human
  - workflow: milestone
    max_per_source: 40
```

| Entry | Admits |
| --- | --- |
| `human` | A person who starts the Workflow, by the binding label `omnigrex:workflow:<name>` on the Issue or [in Omnigrex itself](#acting-in-omnigrex-itself) |
| `workflow: <name>` | The Work Items that a Dispatcher of the Workflow `<name>` starts, at most `max_per_source`, from 1 to 1000, from one Source Work Item across all its Attempts |

Without `started_by`, only a person starts the Workflow.
Without `human`, a start by a person is refused with the reason, whether the Work Item is new or ran another Workflow before.
One start is admitted all the same: a Started Work Item restarts with the binding label of the Workflow that a Dispatcher started it into, because it was admitted when it was created.
That holds also when the Work Item ran another Workflow since.
A person who starts any other Workflow on a Started Work Item keeps its link to its Source Work Item, and that Workflow's `started_by` must list `human`.
`started_by`, when present, must list at least one entry.
A `workflow` entry needs `max_per_source`, names a Workflow at most once, and must name a Workflow that the default branch defines, or the Definitions are invalid: doctor fails and binding is rejected.
The binding label of the Workflow that a Dispatcher started the Work Item into, `omnigrex:run`, and a reactivating trigger restart a dormant Started Work Item without a `started_by` check, as the [resume and reactivation](#resume-and-reactivation) rules describe.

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

### The Issue of a created Work Item

A Work Item that `create_work_item` or a [`work_item_create` action](#outcome-guidance-and-published-output) creates gets a Linked Issue when the Work Item it comes from has one at that moment, and otherwise none.
An Issue that the other Work Item gets later changes nothing.
[Mirroring](#mirroring-to-the-linked-issue) creates the Issue a moment later through the Developer App, and nothing waits for it: while GitHub fails, the new Work Item runs its Workflow without the Issue.
The Issue has the title, the description, and the labels that the call or the action names; no binding label shows that a Workflow runs on it.
After the description, the [marked block](#mirroring-to-the-linked-issue) of what Omnigrex adds says "Started from #N", or "Planned in #N" for `work_item_create`, with the Issue of the other Work Item, and has a "Depends on" line for each Work Item of `depends_on`, in the call's order.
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

### Events to the Source Work Item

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

`source` is the only value of `to`, and an action without it emits the event within its Work Item, as before.
An agent Stage's outcome, including a `needs_human_input` outcome, a `github_checks`, `github_merge`, or `repository_publish` outcome, `on_handoff`, and `on_cancel` may send events; `on_start` and `on_limit_exhausted` may not.
An event sent by an outcome carries the outcome, its summary, and its Stage output, redacted unless the action sets `redact: false`; an event sent by `on_handoff` carries the Human Handoff's cause and its detail, redacted, and one sent by `on_cancel` says why the Attempt was cancelled: because the Issue or the Work Item was closed, or because the Change Proposal was merged.
Every event names the sender's Stage: the Stage of the outcome, or of the activation that the hook ran on.
The Work Item records the event with its outcome or hook and delivers it once to the Source Work Item's latest Attempt.
The events of an outcome that ends the Attempt are delivered after its other actions and the Attempt's completion, so the Source Work Item usually sees it completed; when one of those actions fails for good, the Attempt moves to Human Handoff instead and the events are still delivered.
After `merged` of a Workflow that closes after a merge, the Attempt ends before those actions run, and one that fails for good is only logged.
A Human Handoff or the closure of the Issue never drops a delivery that is already queued.

Omnigrex itself sends the built-in event `work_item.closed` to the Source Work Item whenever a Started Work Item is closed, whatever its Attempt's state: by a human, or [after the merge](#closing-after-a-merge) of its Change Proposal.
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

### Reading Started Work Items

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
| `attempt` | Its latest Attempt: `state` is `active`, `idle`, `waiting_for_input`, `human_handoff`, `completed`, or `cancelled`; `active_stage` is the Stage that runs, waits for an answer, or is queued first, and in Human Handoff the Stage that a resume restarts; `handoff_cause` is the cause of a Human Handoff, such as `BLOCKED`; `state_since` is the RFC 3339 time since when it waits for an answer, is in Human Handoff, or is idle, absent for any other state and for a time Omnigrex did not record, such as one from before this member existed |
| `change_proposal` | Its Change Proposal, if it has one: `number`, `head` and `head_branch`, and `state`, which GitHub reads now as `open`, `merged`, `closed`, or `replaced` when its number names another Pull Request |

It shows no comments, descriptions, summaries, or Stage outputs, so a Dispatcher reads the state here each time it wakes, and an event only wakes it.
A Work Item that waits or stops a second time, even at the same Stage with the same cause, shows a new `state_since`, so a Dispatcher can tell it from the first, also when a newer event replaced the one that it sent.
When GitHub fails a Change Proposal read, the call fails, tells the agent to call again, and logs a warning.

### Closing a Source Work Item

Closing a Source Work Item, such as by closing its Issue, ends only that Work Item: its Started Work Items continue, and Omnigrex closes none of them.
When any of them is open, Omnigrex says so in the conversation of the closed one, and in a comment on its Issue, with the name of each open Started Work Item, such as `W-12`, oldest first, whatever the state of the source's Attempt and whatever its Definition configures.
Each closure says it once; with none open, it says nothing.
A `create_work_item` call that is under way when the source closes or moves to Human Handoff starts nothing, unless it created its Work Item before that.
The comment is presentation only: when GitHub refuses it, such as on a locked Issue, Omnigrex logs the failure and moves nothing to Human Handoff.

### Pinned plans and `get_plan`

A Started Work Item references, from its creation, the plans it was started under: its Pinned plans.
When `create_work_item` creates a Started Work Item, the Work Item pins the Source Work Item's [current plan](#other-definition-rules), if it has one, and every plan the Source Work Item pinned, up to the Work Item that no Dispatcher started, at the revisions the Source Work Item pinned.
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

## Outcome guidance and published output

Every outcome of an agent Stage has one of these kinds, which says who may declare it with which evidence:

| Kind | Roles that declare it | Evidence and effect |
| --- | --- | --- |
| `change_proposal_published` | Developer | The open Change Proposal stands at a head that Omnigrex published for the Work Item, in this Turn or, if no such outcome reported it yet, in an earlier one, or this Turn opened it |
| `review_approved`, `review_changes_requested` | Reviewer | The Reviewer's own [Review](#reviews) with that verdict of the current head |
| `plan_published` | Planner | The plan as the Stage output, which becomes the next [plan revision](#other-definition-rules) |
| `done` | Developer, Reviewer, Dispatcher | None |
| `needs_human_input` | Every Role | A question that waits for its answer, or human input that arrived during the Turn; the Stage waits too, and goes on with the answer or the input |
| `blocked` | Every Role | None; the Work Item moves to Human Handoff with the summary as the reason |

An agent Stage's outcome may carry a `description` of 1 to 1000 characters that says when to declare it.
The Turn's prompt lists every outcome of its Stage as `- <name> (<kind>)`, followed by `: <description>` on the same line when the outcome has one.
A `github_checks`, `github_merge`, or `repository_publish` outcome takes no description, since no agent declares it.

```yaml
outcomes:
  published:
    kind: change_proposal_published
    description: Declare once the Change Proposal you published implements the whole Work Item.
    actions:
      - github_comment:
          text: The Change Proposal is ready.
          include_agent_output: true
```

`complete_stage` removes every control character except line feeds and tabs from the summary and stores the rest as written, at most 4000 characters.
Omnigrex also computes, when it accepts the summary, a copy without the deployment's credentials: the model provider credentials, the subscription redactor's values, and the repository credentials of the declaring Turn, each replaced by `[REDACTED]`.
Omnigrex stores the summary as written only in PostgreSQL and its backups; logs show only the redacted copy.

`complete_stage` also takes an optional `output`, the Stage output: a long text such as a plan or a report, which any outcome may carry and an outcome of kind `plan_published` needs.
An output over 60,000 bytes of UTF-8 is rejected with the reason, and so is one that would not fit in a comment that an action of the declared outcome posts, or in the body of an Issue whose description such an action writes or replaces, also while the Work Item has no Linked Issue, so the agent shortens it and declares again in the same Turn; Omnigrex never cuts an output.
Omnigrex removes the output's control characters except line feeds and tabs, records it with the declaration, which never changes, and computes its redacted copy as it does the summary's.
An output of only whitespace counts as no output.
Declaring the recorded outcome again returns the recorded declaration, but a new declaration of it with another summary or output is refused, since nothing would record or publish the new text.
Logs never show the output.

`github_comment` takes its text alone, or an object with the text and the options below.

| Member | Contract |
| --- | --- |
| `text` | Required, 1 to 4096 characters: the comment's own text, posted as written |
| `include_agent_output` | Appends the agent's output: the outcome's Stage output when it has one, and otherwise its summary, in an agent Stage's outcome actions, or in `on_handoff` those of the `blocked` declaration that caused the Human Handoff |
| `include_handoff_cause` | In `on_handoff` only: appends an explanation of the Human Handoff's cause and its detail, such as the Stage whose budget was used up or the action that failed |
| `redact` | Optional, default `true`: the appended agent text is the redacted copy; `false` publishes it as written |

Omnigrex posts the [notice of every Human Handoff](#mirroring-to-the-linked-issue) itself, with its cause and the agent's output, so a `github_comment` in `on_handoff` is only for something to say beside it.
`include_agent_output` is valid in an agent Stage's outcome actions and in `on_handoff`, `include_handoff_cause` only in `on_handoff`, and `redact` only beside one of them.
A `github_checks`, `github_merge`, or `repository_publish` outcome, `on_start`, `on_limit_exhausted`, and `on_cancel` have no agent output, and a Definition that asks for it there is rejected.
An `omnigrex_event` action in an agent Stage's outcome actions carries the outcome's summary and Stage output to the prompt of the Stage it activates, redacted unless the action sets the sibling member `redact: false`, as in `{omnigrex_event: proposal.published, redact: false}`; it takes `redact` nowhere else.

The comment appends the explanation, the quoted detail, and the agent output after its text.
A summary is appended as Markdown quoted line by line: an `@` that would mention a person or a team is broken with a zero-width space, a line that would read as an `/omnigrex` command is escaped, `&` and `<` are escaped, so the text forms no HTML, and control characters are removed.
A Stage output is appended whole as ordinary Markdown, not quoted, so its headings, lists, and code blocks render, and code keeps its text as written.
A mention in it stays live only for the Issue's human participants, in whatever case it spells their login: the Issue's author, its assignees, and the GitHub Users who commented on it.
Every other `@` that might mention a person, a team, or a bot is broken with a zero-width space wherever it stands, code included, and so is a team mention that starts with a participant's login, or a login that GitHub might read as longer, as in `@alice&#45;x`.
An `@` written as an HTML character reference, such as `&#64;`, counts as an `@`, and an `@` after a letter or digit, as in an email address, is left as written, since GitHub mentions nobody there.
Every line of the output, code included, that would read as an `/omnigrex` command is escaped, every HTML comment that would read as an Omnigrex marker is removed, and control characters are removed.
Other HTML comments are removed outside code, an unterminated one to the end of the output.
Omnigrex closes a top-level fenced code block that the output leaves open, so the comment's hidden marker normally stays hidden; after some outputs that mix code with HTML or lists GitHub may still show it, which is cosmetic, since no safety depends on it.
An output that renders empty, such as one made only of an HTML comment, is replaced by the summary.
A comment with a Stage output is never cut: `complete_stage` rejects an output that would not fit, and an action whose output still does not fit fails.
Any other comment whose body with its hidden Omnigrex marker would exceed 65536 bytes, which keeps it within GitHub's limit of 65536 characters, is cut and ends with a notice that Omnigrex truncated it.

`work_item_description_update` replaces the whole description of the Work Item, as in the [planned-development Workflow](../repository-owners/planning-workflow.md).

```yaml
actions:
  - work_item_description_update: {include_agent_output: true}
```

It takes the members of `github_comment`, but its `text` is optional, so `{include_agent_output: true}` makes the description the Stage output alone, or, when the declaration has no output or one that would show nothing, such as only an HTML comment, the summary quoted.
It must write something: an object without `text` sets `include_agent_output` or `include_handoff_cause`, and an empty description, such as the agent output in `on_handoff` after a Human Handoff that no declaration caused, leaves the description as it is.
It may stand wherever `github_comment` may, with the same rules for `include_agent_output`, `include_handoff_cause`, `redact`, and `ignore_failure`, but it takes no `on`.
Omnigrex keeps every description as a revision with its author, so what the action replaces, such as an edit that a person made while the agent worked, stays in the Work Item's history.
An edit after it wins, as after any other revision, also when a retry of the action follows.
The Work Item needs no Linked Issue.
One that it has follows through [mirroring](#mirroring-to-the-linked-issue), which renders the description like a Stage output in a comment, so nothing waits for GitHub, and a write that GitHub refuses shows as a failure on the Work Item instead of a Human Handoff.
`complete_stage` sizes a Stage output under it as under a comment, less 4,096 bytes that are kept free for the marked block, and rejects one that would not fit, also without a Linked Issue.
With `redact: false` the Work Item holds the agent's text as written, while its Issue never gets the deployment's credentials.
Two exceptions change that text in the Work Item too: a quoted summary or Human Handoff detail has its mentions broken and its HTML shown as text, and a text in which this would hide a credential from the redaction is stored without the credential.

`work_item_create` creates a Work Item in the same repository, on which no Workflow runs until a person starts one.
It takes the members of `github_comment` except `on`, may stand wherever `github_comment` may, and, like `work_item_description_update`, its `text` is optional but it must write something.
It also takes `title_prefix`, literal text of 1 to 64 characters before the title of the Work Item it comes from, and `labels`, the labels of the new Work Item's Linked Issue.
The description is the action's text and the appended agent output, sized and redacted as under `work_item_description_update`, and the title is cut at 256 characters.
A retry of the action finds the Work Item that it created.
It gets [an Issue of its own](#the-issue-of-a-created-work-item) when the Work Item it comes from has one.
See [Adopt new-Issue planning](../repository-owners/new-issue-planning.md).

## Stage inputs

An agent Stage lists its `inputs`, which its Turn's prompt renders in that order under `Inputs:`, after the Stage and before the outcomes.
An input is the name of a source, a one-member object named after its source with the options `prefix` and `optional`, or a literal text.

```yaml
inputs:
  - work_item
  - change_proposal
  - {comment: {prefix: "The maintainer asks:", optional: true}}
  - {literal: Write the greeting in British English., prefix: "House style:"}
```

| Source | What the prompt carries | Supplied by |
| --- | --- | --- |
| `work_item` | The Work Item's title, who opened it, its whole description with who last wrote it, and its [conversation](#the-conversation-of-a-work-item), oldest first: the newest whole entries that fit in 16000 characters, each attributed to its author as a human, an agent, Omnigrex, or a bot | Every trigger |
| `change_proposal` | The Change Proposal at the head the Turn works on, or that the Work Item has none | A review or push trigger, a label trigger with `on: change_proposal`, an `omnigrex_action` trigger, or an event that only outcomes verifying a Change Proposal head emit |
| `event` | The triggering `omnigrex_event`, its source Stage and revision, and the producing outcome's summary and Stage output, the output quoted line by line, or, for an event that routes an exhausted budget, why the budget refused the activation; for an event from a Started Work Item, also its name and Workflow, or why a hook or a closure sent it | An `omnigrex_event` trigger |
| `comment` | The text that a person gave the triggering action, which on GitHub is the text after the `/omnigrex <name>` line, at most 4000 characters; without a text, the input says so | An `omnigrex_action` trigger, unless it declares `input: none` |
| `review` | The triggering [Review](#reviews): its author, verdict, judged commit, and text, and its inline comments, each with its file and lines, at most 16000 characters together | A `review` trigger |

A literal, `{literal: <text>}`, renders its text as the Definition writes it, 1 to 4000 characters, and takes `prefix` but not `optional`.
`prefix`, 1 to 4000 characters, renders on its own line before its input and introduces it.
`optional` defaults to `false`: a required input that a trigger of its Stage cannot supply rejects the Definition with an error that names the input and the trigger, in the binding and in `omnigrex doctor`, while an optional input that the trigger did not supply renders nothing.
A source appears at most once in a Stage's inputs.

Every text that a person or an agent wrote is reported text: the prompt quotes it as one string, attributed to its author, so it never forms a line of the prompt and is never read as a command.
A text over its bound is cut from its end, and a line of the prompt says that it was truncated and names the MCP tool that reads the rest: `list_conversation` for an entry of the conversation and a command's text, and `list_reviews` for a Review.
The description has no bound of its own: it is inlined whole, up to GitHub's maximum of 65,536 bytes.
A description is by whoever wrote its current text, and the text that the Issue has at the binding counts as its opener's, whoever edited it before: when that is not the opener, a line says who last wrote it, or that Omnigrex did, through a Workflow action such as a published plan.
The Role guidance on Omnigrex-authored text then applies, so a Stage whose agent should follow such a description names it as the requirement in its instructions.
A description that a human edited after Omnigrex wrote it is that human's description.
The older entries that do not fit their bound are left out whole, and a line says how many and names `list_conversation`.
Every entry is inlined whatever its author, and attributed as human for a GitHub User, agent for the agent of a Turn, by its Agent Profile, Omnigrex for what Omnigrex itself says, and bot for any other App or bot.
The opener is named with the same kind, so a Planned Work Item reads as opened by Omnigrex, and a [Started Work Item](#started-work-items) as opened by the agent that started it.
The built-in Role guidance tells the agent that requirements come from the description, unless an agent or Omnigrex wrote it, and from what humans say in the conversation, that what bots, agents, and Omnigrex say is context, and that an Omnigrex-authored text, which includes one that an agent wrote, such as a plan or the description of a Started Work Item, is the requirement only when the Stage instructions name it as one.
A comment that starts with `/omnigrex` is inlined like any other comment, as reported text that is never parsed, and the comments of Apps and bots never trigger anything; an answer is delivered to the Turn only through the [collaboration history](commands.md#agent-collaboration-history), and a trigger command's text through the `comment` input.

Omnigrex reads the Work Item, its conversation, and the Review from its own records when the Turn's prompt is rendered, so the prompt shows them as they are recorded when the Turn starts.
The text of a command is stored with the request that the command made, since the webhook carries it, and a literal is part of the Attempt's Definition snapshot.
A newer queued request of a Stage replaces an older one with its own inputs, and a reactivating trigger gives its new Attempt's Stage the trigger's own inputs.

`omnigrex:run` restarts the interrupted activation with the inputs that its trigger supplied, such as the command's text, as [Resume and reactivation](#resume-and-reactivation) describes, and a refused Stage with the inputs of the trigger that its budget refused.
When the restarted activation lacks a required input other than `change_proposal` that the Stage takes, because its trigger did not supply it, such as after the Definition changed the Stage to require the `comment` input, no Turn runs: the Work Item moves to Human Handoff again with a detail that names the input, and a trigger of the Stage that supplies it, such as a command with `reactivates`, can restart the Stage.
A restarted activation without an open Change Proposal works on none and can open one, as [Resume and reactivation](#resume-and-reactivation) describes, while any other activation that requires `change_proposal` without one hands off with the cause `CHANGE_PROPOSAL_CHANGED`.

### The conversation of a Work Item

Omnigrex stores one conversation per Work Item, forever, and builds the `work_item` input and the context of a resumed Turn from it.
Agents read the title and description with `get_work_item` and the conversation with `list_conversation`, and write to it with `post_message`.
Neither the prompt nor these tools read the Issue on GitHub, so an agent sees an edit or a comment once Omnigrex processed its webhook.

The conversation holds:

- what people and bots wrote in comments on the Issue and on the Work Item's Change Proposal, with the comments that the Issue already had when the Work Item was bound;
- answers, amendments, and steering, and what people did, such as starting the Workflow, asking for a Stage, resuming it, or closing the Issue;
- the messages of agents, their question rounds with the options and the recommendation of each question, and the summary of every outcome;
- a reference to every Stage output and plan revision;
- the comments that Omnigrex posts, Human Handoffs, and refusals;
- every [Review](#reviews) of the Work Item's Change Proposal.

An edited comment shows its current text, and the text of a deleted comment is gone from the prompt and the tools.
That also holds for a comment on an earlier Change Proposal, while a new comment there stays out.
A command in a comment that is older than the Work Item starts nothing.

The entry of a `github_comment` action's comment is its `text` alone: the agent output and the Human Handoff's cause that the comment includes are in the entries of the outcome, the Stage output, and the Human Handoff.
The prompt quotes what people, bots, agents, and Omnigrex wrote, and names an outcome, a Stage output, a plan, and a Human Handoff in one line with the tool that reads it: `list_conversation`, or `get_plan` for a plan.
`list_conversation` returns the newest entries whose texts fit 64,000 characters, says how many older ones it left out, and reads those with its `before` argument.
A Turn after a change of the description is told that it changed, and by whom.
What Omnigrex adds to an Issue is no part of the description that agents read: its hidden markers and the marked block that follows the description, with the `Started from`, `Planned in`, and `Depends on` lines of a created Work Item.

### Acting in Omnigrex itself

In the [Omnigrex UI](deployment-configuration.md#the-ui-listener) people create Work Items, start Workflows on them, edit their title and description, and create or link their Issue.
On the page of a Work Item they also run the [actions that its Workflow declares](#declared-actions), resume, close, reopen, and give [Reviews](#reviews), and they answer question rounds, comment, give instructions, and amend what they said.
Where this reference speaks of a person who acts in Omnigrex, it means that UI.
Everyone whom the proxy lets in may do all of it; Omnigrex checks no role on GitHub.

A new Work Item needs a repository [where the Developer App is installed](../operators/github-apps.md) and a title, and takes a description, a Workflow to start, and a new Issue.
The person who creates it is its creator.
It stays when its Workflow or its Issue is refused or GitHub cannot be reached: the page says what did not happen, and the person does it on the page of the Work Item.
A Work Item that nobody started is only in the overview's filter "Not started".

The page of a Work Item starts a Workflow on it, and says why when that is not possible now, such as while an Attempt is active.
Both pages offer only the Workflows whose [`started_by`](#started-work-items) admits a person, and the one that a Dispatcher started the Work Item into, which a person may start over.
While the Definitions of the default branch are invalid they offer none and show the reason.
The Definitions are read from GitHub, so while GitHub cannot be reached no Workflow can be started and the page says so.

An edit of the title or the description replaces only what the person changed, and the last write wins.
A credential of the deployment shows as `[REDACTED]`, so saving an edit of such a text replaces the credential.

A Work Item without a Linked Issue gets a new one, or takes an open Issue of the same repository by its number, which must belong to no other Work Item; see [mirroring](#mirroring-to-the-linked-issue).
A closed one gets none, and the page says so.
With GitHub collaboration [off](../operators/github-collaboration.md), the UI offers nothing about Issues.

Each declared action has a button with its name and its description, and a field for the text that it takes.
One that is not possible now is disabled and says why.
One whose Stage used up its [budget](#the-activation-queue) stays possible, and says beside the button whether it hands the work off or [starts another Stage](#routing-an-exhausted-budget), and which running Stage it stops.
When Omnigrex accepts an action or a Review while another Stage runs or waits for input, what it starts waits in the [activation queue](#the-activation-queue), and the page names the Stage that it waits for.
The page says before and after the click that it does not start if the work ends or stops first.
An action whose Stage evaluates the checks of the Change Proposal, and a Review, are of one commit, and the page says that they do not start either if the Change Proposal has a new commit by then.
After a Human Handoff the page shows why the work stopped, and beside that Resume, which takes an optional note for the agent.
Closing asks nothing further: it cancels an active Attempt, as closing the Linked Issue does.
When two people see the same Work Item and use the same one of these buttons, start the same Workflow, or both want its Issue, it happens once, and the second one learns who did it.
While GitHub cannot be read, only what needs it is not possible, and the page says so and why: starting a Workflow, linking an Issue that exists, resuming, reviewing, and an action whose Stage works on the pull request.
It tells the person to try again later during an outage only; when GitHub refuses Omnigrex the access, whoever runs Omnigrex has to act.
Closing, reopening, asking for a new Issue, and the other actions of an active Attempt still work.
What an action starts waits for GitHub for about two hours, and then the Work Item moves to Human Handoff.
Without an active Attempt, the default branch tells which actions there are, so the page then says that they are missing.

An open question round has its form where it stands in the timeline, with a button for each option and a field for words of your own.
One submission answers the round: before it leaves a question out, the page names the unanswered ones and asks, and the agent then learns that they are open.
It needs an answer to at least one question.
A comment is accepted in every state, and an agent reads it when its next work starts, which none does after the merge.
An instruction and an amendment do what [`/omnigrex steer` and `/omnigrex amend`](../users/clarification.md) do.
While no agent would read them, the page disables their buttons and says why.
An amendment goes to the agent that the amended input was for, and an answer to the one that asked.
When that agent does not run or wait now, Omnigrex accepts them, and the page says that the agent reads them when it next runs.
After the merge every answer, amendment, and instruction is refused, in Omnigrex and on GitHub, also while an agent runs: it reads what people send only in its next Turn, which does not start any more, so it keeps the outcome that it declares now.
Once the Attempt in which an answer was given has ended, an amendment of that answer is refused, as an answer to a question of that Attempt is.
Input for an agent that never runs again on the Work Item is refused as well, such as the amendment of an instruction after another Workflow started; after a resume of the same Workflow the agent usually is the same, and reads it.

Once an answer was accepted, the round has no form any more; when two people had it open and both send one, the agent gets both.
With a [Linked Issue](#mirroring-to-the-linked-issue), all that people do and write in Omnigrex appears there under their names, but a [Review](#reviews) goes on the pull request when there is one.

What Omnigrex refuses changes nothing, and the page says why and shows the Work Item as it is then.
The page keeps what the person wrote until Omnigrex accepted it, also answers to a round that waits for none any more, but loses it when the person leaves the page.

A Work Item stays when Omnigrex is uninstalled from its repository, but nothing on it that needs GitHub is possible then, nor a new Issue, and the page says why.
After it is installed again, the page may still say so for a moment when GitHub's message about that was lost; it corrects itself once it has read what you can do from GitHub.

### Reviews

A Review is an entry of the conversation with a verdict, `approved`, `changes_requested`, or `commented` for a review without one, the commit that it judged, a text, and inline comments, each with its file, its lines, and the side of the change it is on.
Omnigrex records every review that is submitted on the Work Item's Change Proposal, whoever submits it, and the Reviewer's own reviews once GitHub accepted them.
A person can also give a Review [in Omnigrex itself](#acting-in-omnigrex-itself), which needs no repository role, on the head of its Change Proposal; the form names that commit, and when the Change Proposal moved on before the person submitted the Review, Omnigrex refuses it, so that nobody judges a change that they did not see.
The form says of each verdict which Stage it starts, or that it starts nothing and why, or that it stops the work because the Stage used up its budget.
After the merge it says that no agent reads a Review any more, although one may still start a Stage that runs no agent, and a closed Work Item offers no form.
The form takes comments on single lines of the new file.
Omnigrex shows it on the pull request in a comment under the person's name, with the verdict, the commit, the text, and every inline comment with its file and lines; it is never a native review, so it counts for no approval that GitHub requires.
Agents read all of them with `list_reviews`, which returns the newest ones that fit 64,000 characters and reads older ones with its `before` argument, as `list_conversation` does; it reads nothing from GitHub.
A Dispatcher does not have that tool and reads them with `list_conversation`, which returns every Review too.

The record is the evidence of `review_approved` and `review_changes_requested`: the latest Review that the Reviewer submitted in the same activation of its Stage must have that verdict on the Change Proposal's current head.
An approval that somebody gave on GitHub, also one by hand as the Reviewer App, is no such evidence.

A Review keeps its verdict and its commit.
When a review is edited on GitHub, the Review shows the new text and is marked edited; when it is dismissed there, nothing changes, so the Reviewer's approval still counts.
To stop a merge after such an approval, see [New commits and Reviews](../users/workflow-and-labels.md#new-commits-and-reviews).
An inline comment stays as it was when Omnigrex recorded the Review, because GitHub sends Omnigrex no event of its later edit or deletion; `list_review_threads` shows the threads as they are on GitHub, with their replies.

### Mirroring to the Linked Issue

Omnigrex mirrors a Work Item on its Linked Issue, and the Issue on the Work Item ([decision 0106](../decisions/0106-own-work-items-in-omnigrex.md)).
Mirroring runs beside the Workflow: an entry appears in Omnigrex first and on the Issue a moment later, and a failure to mirror it neither stops the work nor fails the agent's `post_message` or `request_clarification`.
The operator can turn it off for the whole installation; [GitHub collaboration](../operators/github-collaboration.md) says what works then, and what is not caught up once it is on again.

Omnigrex posts these entries of the conversation on the Issue, each once and in their order, through the Developer App:

- what people say and do [in Omnigrex itself](#acting-in-omnigrex-itself), as "**Name** in Omnigrex:" with the text; answers to single questions show the number of each question in the comment with the round, the label of the chosen option, and what the person wrote, and name the questions left open;
- a person's Review in Omnigrex while the Work Item has no pull request; any other one goes on the pull request instead, once and in their order, also when the Work Item has no Linked Issue;
- the messages that agents post with `post_message`;
- question rounds, with the options and the recommendation of each question;
- the notice of every Human Handoff, with its cause, the detail, the output or summary of the `blocked` declaration that caused it, and how to resume; an output that does not fit in the comment beside the rest is left out whole, which the notice says, and stays in Omnigrex.

It does not post the summary of an outcome, a Stage output, or a plan; a Workflow shows those with a [`github_comment` action](#outcome-guidance-and-published-output).
It does not repeat on the Issue what GitHub already shows: comments and actions of people there, the comments that agents write with `comment_on_pull_request`, and the reviews on the pull request.
A comment shows a person's display name only.
When the deployment sets [`OMNIGREX_UI_URL`](deployment-configuration.md), a comment for a person and an Issue that Omnigrex creates link to the Work Item; the comments for agents and the notices do not.
Omnigrex leaves the deployment's credentials out of everything it mirrors, and it refuses a question round that shows a credential of its own Turn.
A credential that a person wrote on the Issue stays there until somebody removes it there or edits that text in Omnigrex.

The title and the description follow each other in both directions, each on its own.
When one of them was changed on both sides before Omnigrex could mirror it, the last write wins, and the other text stays in the Work Item's history.
An edit of the Issue that Omnigrex hears of late, after a newer text replaced it, stays there too.
The time of a change on GitHub is the time at which the Issue last changed in any way, so something else that touches the Issue meanwhile, such as a label, can let the older of the two texts win.
A title of which Omnigrex could write nothing to the Issue, such as one with control characters only, is refused in Omnigrex.
Omnigrex writes its own additions in a block of the Issue's body after the description, between two hidden markers; keep your text outside that block, since an edit inside it changes nothing in Omnigrex.
Closing or reopening the Issue does the same to the Work Item, and the other way round.
While a closing or reopening in Omnigrex waits for GitHub, it stands, and Omnigrex undoes an opposite act on the Issue.

When GitHub fails, Omnigrex tries up to eight times in all with growing pauses, from one minute up to about an hour, and holds back the later entries of the same Work Item for the same place meanwhile, so their order stays: Reviews on the pull request and entries on the Issue do not wait for each other.
When GitHub refuses an entry for good, such as on a locked or a transferred Issue, or the tries are used up, Omnigrex gives that entry up and goes on with the next one.
The failure stays on the Work Item with its cause and time until mirroring works again: its page in the [Omnigrex UI](deployment-configuration.md#the-ui-listener) shows which part does not work and what to do about it, and the operator finds it in the [log](../observability/application.md).
An entry that was given up stays off the Issue or the pull request; the conversation in Omnigrex is complete.

## Workflow triggers

Each Stage lists its `triggers`.
A trigger has exactly one kind member and, for a human trigger, the optional modifiers `actor` and `reactivates`; a `github_label` trigger also takes `on`, and an `omnigrex_action` trigger takes `description`, `input`, and `reactivates` only.

| Kind | Value | Fires when |
| --- | --- | --- |
| `omnigrex_event` | An event name | An outcome or `on_start` action emits the event, or the Attempt starts for `workflow.started`; with `from: started`, a Started Work Item sends the event to this Work Item |
| `github_label` | A label name | An actor adds the label to the Work Item's Issue, or with `on: change_proposal` to its current Change Proposal |
| `omnigrex_action` | An action name | A person runs the [declared action](#declared-actions) `<name>`, on GitHub with a new comment on the Work Item's Issue or on its current Change Proposal whose first nonblank line is exactly the words `/omnigrex <name>`, with any number of spaces between them |
| `review` | `approved` or `changes_requested` | A person gives a [Review](#reviews) with that verdict of the Work Item's Change Proposal |
| `github_push` | `change_proposal` | An actor pushes to the head branch of the Work Item's Change Proposal; the Developer App must subscribe to the [Push event](../operators/github-apps.md) |

```yaml
triggers:
  - omnigrex_event: fix.requested
  - github_label: work:redo
    actor: maintain
  - omnigrex_action: polish
    description: Polish the wording of the greeting.
  - github_label: work:fix
    on: change_proposal
  - review: changes_requested
  - github_push: change_proposal
    reactivates: [completed]
```

`actor` is the lowest repository role that may fire the trigger: `write`, the default, `maintain`, or `admin`.
Omnigrex reads the actor's repository `role_name`, and a custom repository role counts only as the legacy permission GitHub reports for it, `read`, `write`, or `admin`.
Omnigrex checks a role only for what people do on GitHub: a person who gives a [Review](#reviews) or runs an [action](#declared-actions) [in Omnigrex itself](#acting-in-omnigrex-itself) needs none.
An event that an actor below the policy causes on GitHub is ignored, and so is every event that a GitHub App, a bot, or Omnigrex itself causes, whatever the policy.
`reactivates` names the finished Attempt states from which the trigger starts a new Attempt at its Stage, as [Resume and reactivation](#resume-and-reactivation) describes: a non-empty list of unique states, `completed` and `human_handoff`, or `true` for both.
`false`, the default, reactivates from neither.
`omnigrex_event` triggers take no modifier but `from: started`, which [Events to the Source Work Item](#events-to-the-source-work-item) describes.
`on` is where the label is added: `issue`, the default, or `change_proposal`, the Work Item's current Change Proposal.

A `github_label` trigger is edge-triggered: the addition fires it, never the label's presence.
Omnigrex removes the label when its activation starts or its queued request is dropped or ends with the Attempt, through a Human Handoff or an outcome that ends the Attempt, so the label stays on the Issue or the Pull Request it was added to while the request waits in the queue, also when GitHub delivers the event again; a request that the budget refuses consumes it at once.
Its label is never a label that Omnigrex owns or an indicator of its Definition.
One occurrence activates at most one Stage, so no two triggers of a Definition name the same action, or the same label, review verdict, or push target on the same target; one Stage may subscribe a label on the Issue and another the same label on the Change Proposal.

A trigger with `on: change_proposal` fires only on the Work Item's current Change Proposal, in the Work Item's repository, and resolves it as reviews and pushes do, below; on any other Pull Request, and while the Work Item has none, the label starts nothing.
Its actor policy applies as on the Issue, and so does every report of a trigger that starts nothing, such as for a closed Issue or merged work: it is posted on the Issue, and the trigger label is removed from the Pull Request.
Unlike a label on the Issue, it provides the `change_proposal` input.

A review or push trigger fires only for the Work Item's Change Proposal: a review of that Pull Request, or a push to its head branch, in the Work Item's repository.
Before an outcome recorded the Change Proposal, it is the one open Pull Request of the Work Item's branch that the Developer App opened with the Work Item's marker; without one, reviews and pushes start nothing.
A review or push trigger carries the Change Proposal revision it saw, the review's commit or the pushed head, so its Stage may take the `change_proposal` input.
A label trigger or an action carries no revision, and no human trigger provides `event`.
Every Turn still works on the Work Item's Change Proposal: an activation's first Turn at the revision of its request, if any, and every other Turn at the head when the Turn was first submitted, so a continuation works on what an earlier Turn of the activation pushed.
A Change Proposal that was closed or merged is worked on by no Turn: the Turn's submission moves the Work Item to Human Handoff with the cause `CHANGE_PROPOSAL_CHANGED`, as a CI gate does, and so does the submission of a Stage that takes `change_proposal` when the Work Item has none, except on a resume.
A Turn of a Work Item whose Change Proposal no outcome recorded yet works on the one open Pull Request that the Developer App opened from the Work Item's branch with its marker, if there is one, at its head when the Turn was first submitted, and its prompt names that Pull Request.
When such a Turn declares the Pull Request published, the Pull Request becomes the Work Item's Change Proposal with the head branch, base branch, and base repository that Omnigrex read when the Turn first adopted it, so a CI gate verifies it as it verifies one that `open_pr` opened, and a Pull Request retargeted after that read hands the gate off with the cause `CHANGE_PROPOSAL_CHANGED`.

### Declared actions

An `omnigrex_action` trigger declares a Human Action, with which a person starts its Stage:

```yaml
triggers:
  - omnigrex_action: translate
    description: Translate the greeting into the language that you name.
    input: required
    reactivates: [completed]
```

Its name is a lowercase word of letters, digits, and inner hyphens of at most 32 characters, and never `answer`, `amend`, or `steer`, which the [collaboration commands](commands.md#work-item-collaboration-commands) keep.
`description` is required and tells the person who chooses the action what it does, in at most 300 characters, which Omnigrex shows on one line.
`input` says whether the action takes a text: `optional`, the default, `required`, or `none`.
The text reaches the Stage as its `comment` input, cut to 4000 characters, and stands whole in the action's entry of the [conversation](#the-conversation-of-a-work-item).
A Stage whose `inputs` have neither `comment` nor `work_item` does not get the text, so declare its action with `input: none`.
A text given to an action with `input: none` does not stop the action and is no input of its Stage, but its entry in the conversation keeps it.
A Stage that requires the `comment` input cannot declare an action with `input: none`.

Every way to run an action runs it, so it takes no `on`, and one action starts the same Stage wherever a person runs it.
On GitHub that is the command `/omnigrex <name>`, on the Work Item's Issue or on its current Change Proposal, with the text on the lines after it.
The command needs repository write permission; an action takes no `actor`, so use a `github_label` trigger with `actor` where only a maintainer may start the Stage.
A label carries no text, so that Stage cannot require the `comment` input.
A command on the Issue whose name no Stage declares gets the feedback of an invalid [collaboration command](commands.md#work-item-collaboration-commands), which also lists the declared actions of the Work Item's Workflow with their Stages and descriptions.
On a Pull Request, a command that no Stage declares, and every collaboration command, is ignored without feedback.

An action whose Stage requires the `change_proposal` input, or is a `github_checks` Stage on the Change Proposal, works on the Work Item's current Change Proposal while it is open.
Without an open one, or without its required text, the action starts nothing, and Omnigrex explains on the Issue why the command did not run.
Once the latest Attempt ended, an action whose `reactivates` does not name that state starts nothing either, and its command is ignored without a comment.

### The activation queue

One activation runs at a time per Work Item.
A trigger that fires while another activation is active or waiting for human input queues its request behind it, in arrival order, and a queued request uses its Stage's budget like any activation.
A newer request for a Stage replaces that Stage's queued one, which ends dropped as `SUPERSEDED` without using the budget, and the newer request takes the last position.
A queued request whose revision is no longer the live Change Proposal head when it reaches the front ends dropped as `STALE_REVISION`, without running, whoever moved the head.
A queued request also ends without running when the Attempt ends or goes to Human Handoff before its turn, such as when the Reviewer agent approves while a person's Review waits: the person then does it again, or resumes the work.
The timeline of the Work Item says of both that the Stage did not start; it says nothing of a request that a newer one replaced, nor of what waited when the Work Item was closed, since the closing ends all work.
After a CI gate, the live head is the one its last poll read from the Pull Request, also when other evidence was unavailable; a poll that could not read the Pull Request checks no queued request.
After a [Stage on the default branch](#checks-on-the-default-branch), whose polls read no Pull Request, the live head is the one Omnigrex reads from the Pull Request once the Stage decided an outcome that neither ends the Attempt nor hands off.
When that read fails, the Work Item has no Change Proposal, or its Change Proposal was replaced, there is no live head, and the outcome checks no queued request.
A human trigger over its Stage's budget moves the Work Item to Human Handoff with the cause `LIMIT_EXHAUSTED`, naming the refused Stage and the activation that was running, if any, unless the Stage's `on_limit_exhausted` routes the exhaustion, and a redelivery of the same event changes nothing more.
A Human Handoff stops the Turn that is running once the execution platform accepted its request, ahead of any effect still waiting to be retried, and after a submission still in flight, which the platform may yet accept, and Omnigrex refuses that Turn's GitHub mutations and clarification requests, such as publications, comments, reviews, and questions, from then on.
A Turn whose submission failed for good leaves nothing to stop.
A trigger that arrives while the Attempt is completing starts nothing.

### Routing an exhausted budget

A Stage's `on_limit_exhausted` may emit one `omnigrex_event` that a Stage of the same Workflow subscribes to, the handling Stage:

```yaml
    on_limit_exhausted:
      - github_label_add: work:development-limit
      - omnigrex_event: development.exhausted
```

When an event or a human trigger is refused by the Stage's used budget, the hook's actions run in order, but no Human Handoff happens: the event requests the handling Stage like any `omnigrex_event`, and the Workflow's `on_handoff` does not run.
The handling Stage may be of any kind, but keeps its kind's trigger rules: the event carries no Change Proposal head, so it cannot provide the `change_proposal` input or activate a `github_checks` Stage on the Change Proposal, while a `github_checks` Stage with `on: default_branch`, which needs no head, may handle the exhaustion of an agent Stage.
Its `event` input names the Stage whose budget was used up and why the budget refused the activation.
A Stage's `on_limit_exhausted` routes at most once per Attempt: the Stage's next exhaustion in the same Attempt runs the hook's other actions and moves the Work Item to Human Handoff, as an `on_limit_exhausted` without an event does.
The handling Stage's own budget applies, and its exhaustion moves the Work Item to Human Handoff, so its own `on_limit_exhausted` emits no event.
A Definition whose `on_limit_exhausted` emits more than one event, an event that no Stage subscribes to, or an event whose handling Stage routes its own exhaustion is rejected.

### Resume and reactivation

Adding `omnigrex:run` to the Issue of a Work Item in Human Handoff, or to its current Change Proposal, resumes it, when the actor has at least repository write permission.
On any other Pull Request, `omnigrex:run` does nothing; on the current Change Proposal it acts exactly as on the Issue, as everything below describes, its reports are posted on the Issue, and Omnigrex removes it from the Pull Request.
The resume starts a new Attempt on the latest default-branch Definition snapshot, with fresh budgets and no `workflow.started`.
Its first activation restarts the Stage of the activation the handoff interrupted: the one that declared `blocked` or ended without an outcome, even when another request was queued behind it, or else the one running, or else the first queued.
When a human trigger's budget ran out while another activation was running, the resume restarts that activation, and the refused trigger is not replayed: trigger it again in the new Attempt, whose budgets are fresh.
When an exhausted budget interrupted nothing, the resume restarts the refused Stage, and a refused human trigger gives it its own inputs, such as the text of the refused command or the refused review.
When the handoff interrupted no activation, such as after an effect of the Attempt's ending outcome failed, it restarts the Stage whose effect failed.
It continues the Agent Session of that Stage's Agent Participant.
A resumed `github_checks` Stage runs no Turn: it starts a fresh evaluation of the checks of the Change Proposal's current head, and with no open Change Proposal the resume starts nothing and explains why on the Issue.
A resumed `github_checks` Stage with `on: default_branch` needs no Change Proposal: the resume starts an Attempt whose Stage evaluates the default branch's head when the resumed activation starts, with a fresh deadline, so a commit that landed after the handoff, such as a fix of a failed deployment check, counts.
A resumed `github_merge` Stage runs no Turn either: it starts a fresh merge of the head that the Work Item's latest `review_approved` declaration verified, also when an earlier Attempt declared it, so once the repository owner fixed what refused the merge, such as a missing approvals bypass, `omnigrex:run` merges the approved head; with no open Change Proposal the resume starts nothing and explains why on the Issue.
While the Turn that the handoff, or the Issue's closure, stopped is still finishing, `omnigrex:run`, a reactivating trigger, and a binding label, of another Workflow or on a dormant Work Item, start nothing: Omnigrex explains on the Issue that the trigger can be repeated once the Turn has finished, and removes `omnigrex:run` or the trigger label.
The binding label of the Work Item's own Workflow stays on the Issue, so the explanation says to remove it and add it again.
A new Attempt carries the Work Item's Change Proposal only while its Pull Request is open.
When that Pull Request, or a Pull Request that the Developer App opened from the Work Item's branch with its marker, was merged, no resume, reactivating trigger, or start of a Workflow starts an Attempt, whatever state the latest Attempt ended in: Omnigrex explains on the Issue that the merged work needs a new Issue, and removes `omnigrex:run` or the trigger label.
When it was closed without being merged, the new Attempt works as when the Work Item has no Change Proposal, except that a reactivating review, push, label, or command on that closed Pull Request starts nothing and Omnigrex explains on the Issue that it was closed, and removes the trigger label from the Pull Request.
That explanation is posted once per closed Pull Request and Attempt for each kind of trigger, however many of them arrive, so a Pull Request closed again after a later Attempt is explained again.
A new Attempt also adopts the Change Proposal that the earlier work opened but no outcome verified yet, with the head branch, base branch, and base repository that a CI gate verifies it against.
A Turn of a Work Item without a Change Proposal whose branch `omnigrex/w-<n>` already exists, such as after its Pull Request was closed, works on that branch's head, and its prompt names the Pull Requests from it that were closed without being merged, so the agent can revert what should not be kept before it opens a new Change Proposal from the same branch.
A resumed or reactivated Stage that takes the `change_proposal` input runs without it when the Work Item has no open Change Proposal and the Stage's Role can open one with `open_pr`; when the Role cannot, as a Reviewer cannot, the trigger starts nothing and Omnigrex explains on the Issue that no Change Proposal is open, and so it does for an [action](#declared-actions), whatever the Role.
Adding `omnigrex:run` to the Issue of a Work Item whose latest Attempt completed starts a new Attempt at the Stage of `workflow.started`, from the latest default-branch Definition snapshot, with fresh budgets, in the Agent Participant of that Stage's Agent Profile, and carries the Change Proposal as a resume does.
Anywhere else `omnigrex:run` from such an actor is removed without effect, and from any other actor it is ignored.
After the latest Attempt completed, only a trigger whose `reactivates` names `completed` fires, and after it moved to Human Handoff, only a trigger whose `reactivates` names `human_handoff`.
Such a trigger starts a new Attempt at its own Stage in the same way, a `github_checks` Stage on the trigger's revision, and a `github_merge` Stage on the approved head that the Merge Stage section describes; any other trigger is ignored.
A push to a Work Item in Human Handoff that no trigger reactivates from `human_handoff` only moves the Change Proposal's head, and the resume with `omnigrex:run` works on the new head.
After the Issue's closure cancelled the latest Attempt, a trigger that reactivates from either state fires.
Such a trigger is matched on the Workflow Definition of the current default branch, the one the new Attempt would use, not on the ended Attempt's snapshot.
When the default branch has no valid Definition of the Work Item's Workflow, a trigger that reactivates from the ended Attempt's state in that Attempt's snapshot starts nothing: Omnigrex consumes its label and explains on the Issue why.
A review or push whose revision is no longer the Change Proposal's head starts no Attempt.
A Work Item that was closed and then reopened, such as with its Issue, is dormant, and three triggers start its next Attempt in the same way, each of which ends the dormancy:

- adding the Workflow's binding label `omnigrex:workflow:<name>` again starts the Stage of `workflow.started`, and adding the binding label of another Workflow binds the Work Item to that Workflow and starts its Stage of `workflow.started`; either needs the Workflow's [`started_by`](#started-work-items) to list `human`, unless a Dispatcher started the Work Item into that Workflow;
- `omnigrex:run` resumes an Attempt in Human Handoff as above, and restarts an Attempt that the closure cancelled, which has no Handoff to resume, at the Stage of `workflow.started`;
- a trigger with `reactivates` starts its own Stage.

While the Work Item is closed, such as with its Issue, `omnigrex:run`, reactivating triggers, and the binding label start nothing: Omnigrex explains on the Issue that it is closed, or that its Change Proposal was merged, after which reopening starts nothing either, and removes `omnigrex:run` or the trigger label, and explains it once for the pushes and once for the reviews, however many of them arrive.
When the Work Item and its Issue differ because GitHub collaboration was off, [One closed, the other open](../operators/github-collaboration.md#one-closed-the-other-open) says which of the two counts.
The binding label of the Work Item's own Workflow stays on the Issue, so its comment says to reopen the Issue, then remove the label and add it again.
The first effect of a new Attempt cancels the Work Item's scheduled Participant retention, so the retention is cancelled only once the Attempt is recorded.
The next retires the question rounds of the earlier Attempts, so an answer to an earlier question, or an `/omnigrex amend` of such an answer, reaches no Turn of the new Attempt.
The binding label of another Workflow starts that Workflow also without a closure, whenever no Attempt is active: after the last Attempt completed, or in Human Handoff.
While an Attempt is active, idle and waiting ones included, that label is rejected: Omnigrex removes it and names the active Attempt in a comment.
The binding label of the Work Item's own Workflow does nothing on a Work Item that is neither closed nor dormant; `omnigrex:run` starts that Workflow again.
The binding label of the Workflow that a Dispatcher started a Started Work Item into restarts it without a `started_by` check, also after another Workflow ran on it, while any other Workflow's `started_by` must list `human`, and the Started Work Item keeps its link to its Source Work Item either way.
A start of another Workflow removes the earlier Workflow's binding label from the Issue, and the new Workflow's Definition projects the states from then on, so none of the earlier Workflow's labels stays.
Its Stages run in Agent Participants of the new Workflow, one per Agent Profile, with fresh Agent Sessions; the earlier Workflow's Participants are no longer used.
When retention already collected a Participant's state, the new Attempt runs that Agent Profile as a new Agent Participant with a fresh Agent Session.
The first agent Turn after a resume from Human Handoff receives the Human Handoff's cause and detail, and what humans wrote in the [conversation](#the-conversation-of-a-work-item) since the Work Item moved to Human Handoff: the newest whole texts that fit in 16000 characters, oldest first, each quoted and attributed to its author, without what agents, Apps and bots, and Omnigrex itself wrote.
The comment of a command counts as written, and so does an action in Omnigrex that a person gave a text, while one without a text does not.
The action, the command, or the Review, in Omnigrex or on the Code Host, whose Stage had used up its budget, and which therefore moved the Work Item to Human Handoff, counts too.
What counts is the order in which Omnigrex recorded the conversation and not the times of its entries, so a comment that reached Omnigrex after the Human Handoff counts.
When the resumed Stage runs no agent, such as a `github_checks` Stage, that is the first Turn of the next agent Stage, whatever starts it.
When the Work Item moves to Human Handoff again before any agent Turn, the first one after that receives what humans wrote since the first of these Human Handoffs, with the cause and detail of the one that was resumed last.
Otherwise a reactivating trigger's Stage, and a restart after a completed Attempt, receive none of them.
On a new Agent Participant, that Turn's prompt also names the Change Proposal that the interrupted work left, since its Session holds no memory of it.

## CI gate (`github_checks` Stages)

A Stage of `kind: github_checks` gates the Workflow on the checks of the Work Item's Change Proposal, or, with `on: default_branch`, on the checks of the default branch's head, as described in [Checks on the default branch](#checks-on-the-default-branch).
It runs no Turn and holds no Participant: while it waits, it is the Attempt's one active activation, shows its optional `status` indicator, and admits no Turn.

```yaml
ci:
  kind: github_checks
  status: {github_label: omnigrex:waiting-for-ci}
  checks: required
  deadline: 2h
  triggers:
    - omnigrex_event: proposal.published
    - omnigrex_event: fix.published
  outcomes:
    passed:
      actions:
        - omnigrex_event: ci.passed
    failed:
      actions:
        - omnigrex_event: ci.failed
```

| Member | Contract |
| --- | --- |
| `on` | Optional `default_branch`: the Stage evaluates the checks of the default branch's head instead of the Change Proposal's |
| `checks` | Either `required`, the checks that the Change Proposal's base branch requires through branch protection and rulesets, read once per activation at the first poll that reads them all; `all`, only with `on: default_branch`, every check of the default branch's head; or a non-empty list of unique selectors |
| `checks[].name` | A check run name or commit status context of at most 256 characters, on one line and without leading or trailing white space |
| `checks[].source` | Optional `check` or `status`; without it, both a check run and a commit status of the name count |
| `checks[].app_id` | Optional ID, of at least 1, of the GitHub App that must produce the check run; a selector with it matches check runs only, because a commit status has no App, so it cannot have `source: status` |
| `deadline` | How long after its activation starts the Stage waits, a duration of whole seconds from `1s` to `2h`, or to `6h` with `on: default_branch`, such as `60m` or `1h30m` |
| `registration_grace` | Optional, only with `checks: required` or `checks: all`: how long the Stage waits for the required checks of a branch that requires none, or for any check of a head that has none, to appear before it passes, a positive duration of whole seconds shorter than `deadline`, such as `3m`; one minute without it |
| `outcomes` | `passed` and `failed`, and optionally `timed_out`, each with optional `actions` and `ends_attempt` and no `kind` |

A `github_checks` Stage also takes `on_start`, but no `profile`, `instructions`, `inputs`, `max_activations_per_attempt`, or `on_limit_exhausted`.
Without `on`, every trigger of the Stage must carry a Change Proposal head, so `workflow.started` and the events of hooks cannot activate it.
The Stage has no activation budget, and only the events of agent Stages may activate it, so the budgets of the agent Stages that re-trigger it, such as a CI repair Stage, bound the loop.
Budgets are per Attempt: a passing CI run does not reset the budget of a repair Stage.

The coordinator decides the outcome from its own read of GitHub with the Developer App, never from an agent.
It polls every 15 seconds the Pull Request head, the verified test merge of that head, and the check runs and commit statuses of both.
`passed` needs every selected check to conclude `success`, `neutral`, or `skipped`, or a commit status to be `success`.
`failed` follows as soon as one selected check concludes `failure`, `cancelled`, `timed_out`, `action_required`, `stale`, or `startup_failure`, or one selected commit status is `failure` or `error`, even while others are still running.
A newer pending rerun of the same producer supersedes an older result.
Checks that the selection does not name never decide the Stage, and missing results, pending checks, unknown conclusions, and evidence that cannot be read wait.
A selector without `source` waits while either the check runs or the commit statuses of the commit cannot be read.
With `checks: required` and a base branch that requires no check, every observed check is selected, and the Stage passes once its registration grace, one minute unless `registration_grace` sets it, has passed since its evaluation started.
When the Change Proposal head moves while the Stage waits, the evaluation restarts on the new head, and results of the old head no longer count; the deadline is not extended.
A move of the base branch that changes the head's base or test merge commit restarts the registration grace of a base branch that requires no check in the same way.
The required checks of `checks: required` do not change during an activation: a check that branch protection starts or stops requiring later counts only for the next activation.
The Work Item's Change Proposal records the head branch, the base branch, and the repository that the Developer opened the Pull Request with, and they never change afterwards.
When a poll finds the Pull Request closed without being merged, merged while the Workflow has `close_on_merge: false`, replaced, moved to another repository, retargeted to another base branch, or with another head branch, the Stage decides no outcome and moves the Work Item to Human Handoff with cause `CHANGE_PROPOSAL_CHANGED`, even when that happened before the Stage's first poll or during an earlier repair.
When the checks can never be read, because the Stage is missing from the Attempt's Definition snapshot, the Work Item has no Change Proposal, the Work Item's Issue or Change Proposal reference cannot be decoded, or the checks state that Omnigrex recorded for the activation cannot be decoded, the Stage moves the Work Item to Human Handoff at once with cause `CHECKS_UNREADABLE`.
A GitHub read that fails, such as a server error, only delays the decision to a later poll.
When the deadline passes first, the Stage ends with `timed_out` and runs its actions, or, without a `timed_out` outcome, moves the Work Item to Human Handoff with cause `CHECKS_TIMED_OUT`.
When a read was unavailable at the deadline, the summary of `timed_out` or the handoff detail names it instead of reporting checks that did not finish.

Without `on`, the events of the outcome carry the evaluated head, so a Stage they activate may take the `change_proposal` and `event` inputs.
Its event input names the source Stage, the head, the outcome, and a summary of at most 4000 characters: for `failed`, at most eight failing selected checks, each counted once even when it failed on the head and on the test merge, with their source, ID, commit, conclusion, and https link, each value bounded and with markup characters replaced, as many whole entries as the bound holds, followed by the number of failing checks the summary omitted; for `passed`, no check names.

### Checks on the default branch

With `on: default_branch`, the Stage evaluates the checks of the default branch's head instead of the Change Proposal's, so a Work Item without a Change Proposal, such as a milestone whose slices have merged, can wait for the CI that runs only on a push to the default branch.

```yaml
main_checks:
  kind: github_checks
  on: default_branch
  checks: all
  deadline: 4h
  triggers:
    - omnigrex_event: work.resolved
  outcomes:
    passed:
      actions:
        - omnigrex_event: main.passed
    failed:
      actions:
        - omnigrex_event: main.failed
    timed_out:
      actions:
        - omnigrex_event: main.timed_out
```

The Stage evaluates the default branch's head as it was when its activation started, and a commit that lands on the default branch afterwards does not count.
Its first poll, due when the activation starts, reads the branch's current head and GitHub's [repository activity](https://docs.github.com/en/rest/repos/repos#list-repository-activities) of the branch since the activation started, and takes the head that the branch had before the oldest change since then, or the current head when nothing changed.
A read that fails is retried at the next poll, which still takes the head as of the activation's start.
The poll that takes the head also resolves which branch is the default branch, so when the repository's default branch is switched or renamed between the activation's start and a delayed first successful read, the Stage takes the head of the new default branch, or, when GitHub's activity of that branch still refers to the old one, retries until its deadline.
Omnigrex compares GitHub's time of a change with its own clock, so the host's clock must be [synchronized](../operators/requirements.md#host-prerequisites), as a clock that is off by some seconds counts the changes within those seconds on the wrong side of the start.
GitHub records the time of a change to the second, so a change in the same second as the activation's start counts as before it, and while the activity does not yet lead to the current head, because GitHub has not recorded a change yet, the read is retried at the next poll.
When the activity records no change of the branch at all, the Stage takes the current head only when GitHub reports that head's commit as committed at or before the activation's start, and otherwise retries, since GitHub may not have recorded a recent change yet; a head committed before the start but pushed after it, while the activity records nothing yet, is the one case this cannot tell.
Its triggers need carry no Change Proposal head, so the event of any agent outcome may activate it, including one of kind `done` that verifies no head, and so may an agent Stage's `on_start` or `on_limit_exhausted` event, but still only the events of agent Stages: a Definition whose Stage on the default branch takes `workflow.started` or a human trigger, such as `github_label`, `omnigrex_action`, or `github_push`, is rejected.
Its outcomes verify no Change Proposal head, so a Stage they activate may take the `event` input, but not a required `change_proposal` input; the summary in the event input names the default branch's head that the Stage evaluated.
A request of the Stage keeps no Change Proposal revision, even when its triggering event carries one, so while it waits in the [activation queue](#the-activation-queue) a moved Change Proposal head never drops it as `STALE_REVISION`.
Its `deadline` may reach `6h`, since the default branch may run deployment checks that take longer than a Pull Request's.
`checks: required` selects the checks that the default branch requires, and a list of selectors works as for a Change Proposal; both read the head's own check runs and commit statuses, as there is no test merge.

`checks: all` waits until every check suite on the head has completed, every latest check run of a name and App has completed, and no latest commit status of a context is pending, and only then decides.
It passes when every latest check run concluded `success`, `neutral`, or `skipped`, as GitHub's branch protection counts them, and every latest commit status is `success`; otherwise it fails, so a failure is never decided while a suite is still running.
A GitHub Actions check suite is one workflow run, and it stays in progress until every job of the run has run, including the jobs that wait on others through `needs:`, whose check runs GitHub creates only once those jobs start, even while every check run the suite has so far succeeded.
A completed check suite whose conclusion is not `success`, `neutral`, or `skipped`, without a failed check run of its own, such as a workflow that never started, also fails the Stage.
The summary of `failed` names the failed check runs, commit statuses, and check suites.
The summary of `timed_out` names the check runs, commit statuses, and check suites that already failed, so the next Stage can report them too, and then the unfinished check runs and pending commit statuses, and each unfinished check suite without an unfinished check run by its App and ID, since GitHub reports no workflow name on a check suite.
Both list as many whole entries as the 4000-character bound holds, followed by the number of entries they omitted.
Without a `timed_out` outcome, the detail of the `CHECKS_TIMED_OUT` handoff of a Stage on the default branch is that summary, so it names the evaluated head, which no Change Proposal shows.
A head without any check suite, check run, or commit status passes only once the registration grace has passed since the activation started, because GitHub creates the check suites of a commit shortly after it is pushed.
Every check suite on the head counts, whichever App it belongs to: GitHub may create an empty suite that stays `queued` for an installed App that never reports a check run on the commit, and such a suite keeps the Stage waiting until its deadline, whose `timed_out` summary names it.
Use `checks: all` on a repository whose default-branch commits receive check suites only from Apps that complete them, such as GitHub Actions, or select the checks explicitly instead.

## Merge Stage (`github_merge` Stages)

A Stage of `kind: github_merge` merges the Work Item's Change Proposal into its base branch with the Developer App.
Like a CI gate, it runs no Turn and holds no Participant: while it waits, it is the Attempt's one active activation, shows its optional `status` indicator, and admits no Turn.

```yaml
merge:
  kind: github_merge
  method: squash
  deadline: 2h
  status: {github_label: omnigrex:merging}
  triggers:
    - omnigrex_event: review.approved
  outcomes:
    merged:
      ends_attempt: true
    conflicted:
      actions:
        - omnigrex_event: merge.conflicted
```

| Member | Contract |
| --- | --- |
| `method` | How the Change Proposal merges: `merge`, `squash`, or `rebase` |
| `deadline` | How long after its activation starts the Stage waits for GitHub to compute whether the Change Proposal can merge, a duration of whole seconds from `1s` to `2h`, such as `2h` |
| `outcomes` | `merged` and `conflicted`, each with optional `actions` and `ends_attempt` and no `kind` |

A `github_merge` Stage also takes `on_start`, but no `profile`, `instructions`, `inputs`, `max_activations_per_attempt`, or `on_limit_exhausted`.
The Stage has no activation budget, so, as for a CI gate, only the events of agent Stages may activate it, and human triggers may too.

The coordinator decides the outcome from its own read of GitHub, never from an agent.
The Stage merges only the head that the Work Item's latest `review_approved` declaration verified, in the current Attempt or an earlier one, unless a later `review_changes_requested` declaration superseded it, and passes that head to GitHub as the expected head, so GitHub refuses the merge if the head moved.
It polls the Pull Request every 15 seconds until GitHub has computed whether it can merge.
A Pull Request that conflicts with its base branch ends the Stage with `conflicted` and merges nothing.
Before it merges, the Stage compares the base branch with the approved head itself, whatever `mergeable_state` GitHub reports, since GitHub may report `blocked` rather than `behind`, or merge a behind head past a requirement that a bypass covers.
A head that is behind a base branch that requires branches to be up to date before merging, through branch protection or a ruleset, ends the Stage with `conflicted` and merges nothing; a read of either that finds the requirement decides, whatever the other read failed with.
Behind a base branch whose policy is readable and has no such requirement, the Stage merges.
A comparison, or a read of the policy, that fails for now, such as for a server error, a rate limit, or a timeout, waits for the next poll; one that GitHub refuses for good hands off with `MERGE_REFUSED`, as below, unless another policy read may still pass, when the Stage waits and a `MERGE_TIMED_OUT` at the deadline names the refusal.
A base branch that moves between the comparison and the merge can still let a bypass in mode `always` merge a behind head, a narrow residual.
On a base branch that requires up-to-date branches and moves often, the Stage can decide `conflicted` again after each resolution; the activation budgets of the Developer and Reviewer Stages that resolve and review bound that loop.
Otherwise it merges with `method` and deletes the head branch, and ends with `merged`.
A deletion that fails for now, such as for a server error, is retried by the next polls until the deadline.
When GitHub refuses to delete the head branch, or the deletion still fails at the deadline, the branch stays and `merged` still follows, and its summary says the branch could not be deleted.
The events of the outcome carry the head, so a Stage they activate may take the `change_proposal` and `event` inputs, and the summary of `conflicted` names the base branch to merge in.
A `conflicted` event that activates a Developer Stage of the same Agent Profile as the Stage that implemented the Change Proposal continues that Stage's Agent Session, which merges the base branch in, resolves the conflicts, and publishes the resolution for CI and review again.

Every other failure merges nothing and moves the Work Item to Human Handoff with its cause:

- `MERGE_REFUSED` when the Work Item has no `review_approved` declaration, or a later `review_changes_requested` declaration superseded it, when GitHub refuses the merge, such as for a required check or review that branch protection still misses, or denies the Developer App permission, with GitHub's message, when GitHub refuses for good, such as for a denied permission or a missing resource, the comparison of the base branch with the approved head, or the read of the branch policy of a base that a head is behind, with GitHub's refusal, and when the merge can never be tried, because the Work Item's Issue or Change Proposal reference cannot be decoded or the Change Proposal records no head or base branch;
- `CHANGE_PROPOSAL_CHANGED` when the Work Item has no Change Proposal, or a poll finds the Pull Request closed without being merged, merged at another head than the approved one while the Workflow has `close_on_merge: false`, replaced, moved to another repository, retargeted, with another head branch, or with a head that moved since the approval;
- `MERGE_TIMED_OUT` when the deadline passes while GitHub still computes whether the Pull Request can merge, while a read, the comparison, or the merge call fails for now, or while GitHub keeps refusing the merge for a reason that a later read may explain.

A Stage missing from the Attempt's Definition snapshot hands off with `CHECKS_UNREADABLE`, as for a CI gate.
A GitHub read or merge that fails for now, such as a server error or a request timeout, only delays the decision to a later poll.
So does a merge that GitHub refuses because the Pull Request became unmergeable after the poll read it, its base branch moved during the merge, or another merge of it is already in progress and may land: the next poll reads it again and merges, ends with `merged` or `conflicted`, or tries again.
A refusal that persists, such as "not mergeable" while GitHub keeps reporting the Pull Request mergeable, is tried again on every poll until the deadline hands off with `MERGE_TIMED_OUT`.
A merge that GitHub refuses because the head branch is out of date ends with `conflicted` at once, a second line of defence behind the comparison.
A Pull Request that a human, or a merge whose response was lost, merged at the approved head is found merged by the next poll, which then deletes the head branch and ends with `merged`; its summary then says that the Pull Request was merged, not by which method.

### Closing after a merge

Omnigrex closes the Work Item once its Change Proposal was merged, and then its Linked Issue, if it has one.
The optional top-level member `close_on_merge: false` of the Definition turns that off:

```yaml
version: 1
close_on_merge: false
```

The Definition that decides is the one the Attempt runs with, or the latest Attempt ran with when nothing is active any more.

- When a `github_merge` Stage ends with `merged`, the Attempt ends at once: it is COMPLETED with `ends_attempt: true`, and otherwise CANCELLED, which runs the Workflow's `on_cancel` actions.
  The actions of `merged` run first, then the ones of `on_cancel`, and then the Work Item is closed, also when an action failed for good, which is only logged.
  No Stage starts after `merged`, so a Workflow that goes on after its merge, such as with a `github_checks` Stage on the default branch, needs `close_on_merge: false`.
- When somebody else merges the Pull Request that the Work Item has recorded as its Change Proposal, GitHub's webhook tells Omnigrex, which closes the Work Item and cancels an active Attempt.
  While a `github_merge` Stage polls, its next poll, due at once, finds the merge: at the approved head it ends with `merged`, and at another head the Attempt is cancelled, as it is when a `github_checks` Stage's poll finds the merge first.
  When that webhook is lost, the Work Item stays open until a person closes it, unless a poll of a `github_merge` Stage, or of a `github_checks` Stage on the Change Proposal, finds the merge, or GitHub closes the Issue.

A Pull Request that is closed without a merge closes nothing.
With `close_on_merge: false` the Work Item and its Issue stay open, but no Workflow starts on it any more.
While its Attempt is active, an action, a Review, a label, or a push still starts a Stage that runs no agent and needs no open Change Proposal: a `repository_publish` Stage publishes the plan, and a `github_merge` Stage takes the merge in and runs the actions of `merged`.
It starts no agent, whose Turn would only move the work to Human Handoff, and no `github_checks` Stage on the Change Proposal; the reason says that the Change Proposal was merged, on the Issue once per Attempt for the pushes and once for the reviews.
For an agent Stage that used up its budget, the Stage that [starts in its place](#routing-an-exhausted-budget) decides.
A question that is still open then needs no answer, although the Attempt still counts as waiting for one, and the Work Item stays in the inbox until a person closes it.
An outcome of the active Attempt still starts the Stages that its events trigger.

The Change Proposal's body names its Work Item as `W-<n>`.
It references the Linked Issue with `Closes #<number>` when the Work Item has one and the Workflow closes after a merge, so a merge into the default branch also makes GitHub close that Issue, perhaps before Omnigrex does; GitHub closes no Issue for a merge into another branch.
With `close_on_merge: false`, an Attempt that continues an open Pull Request which an earlier Attempt opened with that line takes the line out before it does anything else, and leaves the rest of the text as it is.
When GitHub fails, Omnigrex tries that again for about two hours and then goes on.
That time counts towards the `deadline` of a Stage that waits for it.
`open_pr` refuses a title or a body that closes the Linked Issue then, and tells the agent to name the Issue without a closing keyword.
Omnigrex does not check commit messages, a text that a person edited, or what an agent wrote while an earlier Workflow closed the Issue: a closing keyword for the Issue there, such as `Fixes #12`, makes GitHub close it with the merge, which ends the Work Item.
A closure of the Issue that arrives while the Stage polls makes it poll at once, and the poll, which finds the Pull Request merged at the approved head, ends with `merged`, merging nothing again; the Work Item is closed after the actions of `merged`.
Whether GitHub's closure of the Issue or Omnigrex's closing of the Work Item comes first, `merged` is recorded once, its actions run before the Work Item is closed, and with `ends_attempt: true` the Attempt is COMPLETED.
While those actions run, only a person who closes the Work Item [in Omnigrex itself](#acting-in-omnigrex-itself) closes it earlier; an Issue that somebody reopens meanwhile is closed again with the Work Item.
With `close_on_merge: false`, a person who closes the Issue while the actions of `merged` run completes an Attempt that `merged` ends, and an action that then fails for good is only logged.
Otherwise that closure cancels the Attempt after `merged`: the actions of `merged` still run, the Workflow's `on_cancel` actions run, and no further Stage starts, as for any other closure.
The Stage reads the Issue on every poll and again right before it merges, so when a human closes the Issue while the Stage polls a Pull Request that is not merged, nothing is merged and the closure cancels the Attempt.
A human who closes the Issue between that last read and the merge cannot stop the merge, which ends with `merged`.
A human who closes the Issue and reopens it before the deferred poll runs leaves nothing to end: that poll reads the Issue open and merges.
When a Human Handoff ends the Stage before the deferred poll runs, such as for an earlier action that failed for good, Omnigrex reads the Issue again after the Handoff, and the closure ends the Work Item, which stays in Human Handoff.
When that read fails for good, because the Issue was deleted or transferred or the read kept failing through its retries, the Work Item stays open in Human Handoff on the closed Issue, and only the coordinator log `an effect of a Work Item failed for good` with `attempt_state` `HUMAN_HANDOFF` shows it; reopen the Issue and close it again, as after a `MERGE_TIMED_OUT` below.
When a read that the poll needs before it can tell the Issue closed, of the Developer App's credential, of the Definition snapshot, of the approved head, or of the Issue, fails until the deadline, the Stage hands off with `MERGE_TIMED_OUT` instead, and a closure that arrived meanwhile ends nothing: the Work Item stays in Human Handoff on the closed Issue until the Issue is reopened and closed again.
When the poll reads the Issue closed but the read of the Pull Request then fails until the deadline, the closure cancels the Attempt without `merged` and nothing hands off, even when the Pull Request was merged.
A poll whose merge landed but whose result was discarded, because the closure took over its claim, relies on that same read of the Pull Request.

On a base branch that requires approving reviews, GitHub refuses the Developer App's merge unless the Developer App may bypass that requirement; with the bypass, GitHub enforces no review for the merge, and the approved head that the Stage pins is the review gate.
Doctor reports, as a notice that does not fail it, each rule of the default branch, classic branch protection or a ruleset, that requires approving reviews the Developer App cannot bypass when a Definition has a `github_merge` Stage or a `repository_publish` Stage with `merge`, and it reports when it cannot read whether the Developer App can.
Any bypass is accepted.
The recommended setup keeps the approval requirement in a ruleset of its own, whose bypass list holds the Developer App with bypass mode pull requests only, so the Developer App can merge past the approvals but never push directly or skip the required checks of another ruleset; [Deliver a milestone](../repository-owners/deliver-a-milestone.md#merge-into-a-branch-that-requires-approving-reviews) shows the GitHub steps.
For classic branch protection, the Developer App goes on the list of apps allowed to bypass required pull requests.
A rule that requires only a code owner's approving review requires an approving review too, so doctor reports it and the Developer App needs the same bypass.
The bypass is an accepted risk: an orchestrator bug, or anyone who holds the Developer App's private key, can merge an unreviewed Pull Request into that branch, as they already can on a branch that requires no approving review.

## Publish Stage (`repository_publish` Stages)

A Stage of `kind: repository_publish` writes a plan that Omnigrex holds into the repository through a Side Pull Request, which is never the Work Item's Change Proposal.
Like a CI gate, it runs no Turn and holds no Participant: while it waits, it is the Attempt's one active activation, shows its optional `status` indicator, and admits no Turn.
Where the Definition places the Stage decides when a plan is published, for example after `/omnigrex dispatch` or before the Dispatcher starts Work Items.

```yaml
publish_plan:
  kind: repository_publish
  document: plan
  path: docs/plans/milestone-{work_item}.md
  message: "Add revision {revision} of the plan for {work_item}"
  merge: {method: squash, deadline: 2h}
  triggers:
    - omnigrex_action: publish
      description: Publish the current plan.
  outcomes:
    published:
      actions:
        - omnigrex_event: plan.published
```

| Member | Contract |
| --- | --- |
| `document` | The plan to publish: `plan`, the Work Item's own latest plan revision, or `pinned_plan`, its nearest [Pinned plan](#pinned-plans-and-get_plan) |
| `path` | The repository file the plan is written to, relative to the repository root, up to 1024 characters, with the placeholders below |
| `message` | The commit message, whose first line is also the Side Pull Request's title, up to 1024 characters, with the placeholders below |
| `merge` | Optional: `method`, `merge`, `squash`, or `rebase`, and `deadline`, how long after its activation starts the Stage waits for the required checks and the mergeability of the Side Pull Request, a duration of whole seconds from `1s` to `2h` |
| `outcomes` | `published` only, with optional `actions` and `ends_attempt` and no `kind` |

`path` and `message` take three fixed placeholders: `{work_item}`, the Work Item's reference in lower case, such as `w-12`, `{source_work_item}`, the reference of its Source Work Item, and `{revision}`, the number of the published revision, such as `2` for P2.
Quote a `message` that contains ` #`, since YAML ends a plain value at ` #`.
A placeholder outside these three, a path that leaves the repository, such as an absolute path, one with an empty, `.`, `..`, or `.git` segment, a backslash, or a control character, and a blank message reject the Definition.
A message with a GitHub closing keyword, such as `Fixes`, `Closes`, or `Resolves`, followed by an Issue reference, `#N`, `owner/repository#N`, or an Issue URL, rejects the Definition too, since that commit would close the Issue once it reaches the default branch; write `Add the plan for {work_item}` instead of `Fix #12`.
A `repository_publish` Stage also takes `on_start`, but no `profile`, `instructions`, `inputs`, `max_activations_per_attempt`, or `on_limit_exhausted`, so, as for a CI gate, only the events of agent Stages may activate it, and human triggers may too.
Its `published` outcome may emit an event within its Work Item or, in a Started Work Item, send one to its Source Work Item with `to: source`, as [Events to the Source Work Item](#events-to-the-source-work-item) describes.

The Stage writes the plan text exactly as Omnigrex holds it, without the deployment's credentials, as Omnigrex publishes Stage outputs by default.
It writes with the Developer App through GitHub's git data API onto its own branch, `omnigrex/publish/w-<n>/<stage>`, which git can hold beside the Work Item's Change Proposal branch `omnigrex/w-<n>`, and opens the Side Pull Request from it onto the default branch with its own marker, its Work Item named as `W-<n>`, and no closing reference, so merging it never closes the Issue.
A comment on the Issue links each Side Pull Request.
A later activation adds a commit to the Stage's Side Pull Request while it is still open, never force-pushing, and opens a new Side Pull Request when the earlier one was merged or closed.
The branch is then deleted and created again from the default branch's head, which drops any commit pushed to it after the Side Pull Request closed, and also replaces a branch of the same name that someone created without a pull request.
The Stage records each commit before the branch points at it, and builds on and merges only recorded heads.
It writes in two polls: the first creates the commit of the plan on the branch's head, or on the default branch's head for a new branch, without moving any branch, and records it; a later poll moves the branch to that commit without force, or creates the branch at it.
A recorded head is one that an activation of the Stage pushed, or a commit that any activation of the Stage recorded before the branch pointed at it, so a resume builds on a commit whose branch update or Side Pull Request opening GitHub lost on the poll at the deadline.
Any head that no activation of the Stage recorded hands off, whatever it holds, even a commit with exactly the plan and the Stage's message, since the Stage tells its own commits by its records, not by their content.
When someone pushes to the branch between the two polls, GitHub refuses to move it, as the move is no fast-forward, and the Stage hands off too.
After it added a commit, the Stage waits while GitHub, which updates a pull request after a push within seconds, still reports the head it wrote onto, for at most 8 polls, about 2 minutes; a head that stays there longer, as when someone reset the branch to it, hands off as a moved head.
When the file on the default branch already holds the plan and no Side Pull Request is open, the Stage opens none and ends with `published`.
A plan reaches the default branch only through a Pull Request, never through a direct push.

A Side Pull Request is never the Change Proposal: CI gates, `review` and `github_push` triggers, labels and commands on it, `github_merge`, and the rule that a merged Change Proposal stops the Work Item ignore it, and a Turn never adopts it.

Without `merge`, the Stage ends with `published` once a read of the Side Pull Request shows it open at the head the Stage pushed, or already merged at that head; a human merges an open one, and a Side Pull Request that someone merged at another head or closed while the Stage wrote hands off as below.
With `merge`, the Stage polls every 15 seconds until the required checks of the default branch pass on the head it pushed and GitHub reports the Side Pull Request mergeable, then merges only that head with `method`, deletes the branch, and ends with `published`.
A deletion that fails for now is retried by the next polls until the deadline; when GitHub refuses it, or it still fails at the deadline, the branch stays, `published` still follows, its summary says the branch could not be deleted, and the coordinator logs the [warning](../observability/application.md) that it left something undone.
A human merge of the Side Pull Request at the head the Stage pushed also ends the Stage with `published` while the activation still waits to merge.
After a handoff, nothing ends until a resume, which ends with `published` only when what was merged holds the plan unchanged, so the default branch holds it at the path.
Otherwise the resume publishes the stored plan anew in a new Side Pull Request, which replaces a change that a human made to the plan's file once it merges; to change the plan, replan instead.
With `document: plan`, the revision that `published` wrote becomes the Work Item's [current plan](#other-definition-rules); its summary names the head it pushed and the revision.
A `document: pinned_plan` publish marks no revision published, neither one of the Work Item's own nor one of the Source Work Item's, so it changes no current plan.

Every failure moves the Work Item to Human Handoff with its cause:

- `PUBLISH_REFUSED` when the Work Item holds no plan to publish, its own revision or a Pinned plan, when a placeholder has no value for the Work Item, such as `{source_work_item}` on a Work Item that no Dispatcher started, or the rendered path is invalid, when GitHub refuses the branch, the commit, the Side Pull Request, the comment that links it on the Issue, such as on a locked or deleted Issue, or the merge, with GitHub's answer, such as for a rendered path under a file of the default branch, which git cannot hold beside that file, when another branch's name blocks the Stage's branch, such as a branch named `omnigrex/publish` or `omnigrex/publish/w-<n>`, which git cannot hold beside it, when another Pull Request uses the Stage's branch, when a required check fails, when the Side Pull Request conflicts with the default branch or is behind one that requires up-to-date branches, when an open Side Pull Request is at a head that no activation of the Stage recorded, when someone pushes to the Stage's branch while the Stage writes the plan, and when someone else closes it, merges it at another head, retargets it, or pushes to it before the Stage publishes the plan through it, with or without `merge`; for a Side Pull Request the Stage cannot build on or merge, the detail says to close it and resume, which publishes the plan anew from the default branch's head, or to merge it yourself and resume, which ends with `published` when what you merged holds the plan unchanged and otherwise publishes the stored plan anew;
- `PUBLISH_TIMED_OUT` when the deadline passes while a required check has not passed, while GitHub still computes whether the Side Pull Request can merge, while GitHub still reports the head the Stage wrote onto, after the Stage created its commit but before it pointed the branch at it, or while a GitHub read or write keeps failing for now; without `merge`, the deadline is 15 minutes.

A GitHub read or write that fails for now, such as a server error, only delays the Stage to a later poll, which finds what an earlier poll whose response was lost did: the branch at the commit the Stage recorded, the open Side Pull Request, a file that already holds the plan, or a merged Side Pull Request.
A lost response to the creation of a commit leaves a commit that no branch reaches, and the next poll creates another; so does a process that stops before it records the commit.
A refusal of a write that is not temporary, such as a ruleset's or push protection's, for example with 403, 404, 409, or 422, hands off at once with GitHub's answer; only two 422 answers do not: a branch update that is no fast-forward, which builds the commit again or hands off as above, and "Reference already exists" on the branch's creation, which waits for the next poll or hands off for a name conflict as above.
When GitHub lost the response that opened a Side Pull Request and its list of pull requests does not show it yet, the next poll recreates the branch, which closes that Side Pull Request, and opens another one.
A list of pull requests that GitHub has not yet updated with the Side Pull Request's latest head makes the Stage create its commit on the earlier head; GitHub then refuses to move the branch, and since the branch is at a head that an activation of the Stage recorded, the Stage creates the commit again on that head and moves the branch to it, within the deadline.
A Stage missing from the Attempt's Definition snapshot hands off with `CHECKS_UNREADABLE`, as for a CI gate.

With `merge`, a default branch that requires approving reviews needs the Developer App's approvals bypass, as for a [merge Stage](#merge-stage-github_merge-stages), and doctor reports its absence the same way; a publish Stage without `merge` needs no bypass, since a human merges.
The Developer App needs Contents write to create the commit, its blob and tree, and the branch and to move it, and Pull requests write to open and merge the Side Pull Request.

## Environment

| Field | Contract |
| --- | --- |
| `version` | `1` |
| `image` | Exact untagged registry `@sha256:` digest |
| `platform` | Supported Linux guest platform, `linux/amd64` or `linux/arm64`; native deployment requires amd64 |
| `requirements` | Backend-supported capability names |

Docker accepts `process-isolation` and `tool-installation`.
Microsandbox additionally accepts `hardware-isolation` and `nested-containers`.
An absent file selects the deployment golden image for new Participants.
Each Turn reads the file at its Attempt's commit; a new Participant's Agent Session is provisioned on the qualified environment it requests, and an invalid file runs no Turn on any image: the binding is rejected, or the Attempt moves to Human Handoff.
Participants retain immutable exact contracts and do not rebind after edits.
A Participant records its runtime binding, the Agent Profile's `runtime` and `model` with the environment, at its first Turn.
When a later Attempt's commit changes that binding, the Agent Profile runs as a new Agent Participant with a fresh Agent Session; an unchanged binding keeps the Participant and its Session.
See [environment construction and promotion](../repository-owners/development-environments.md).

## Tool paths

`version: 1` declares `environment-paths.directories` and `environment-paths.environment`.
Each directory name matches `[a-z][a-z0-9-]{0,63}` and specifies `lifecycle: turn` or `assignment`.
Each environment entry has a unique approved `name` and references a declared `directory`.
The nonempty file is limited to 64 KiB, at most 64 directories and 128 environment entries, and exactly one YAML document.
Variable names use shell identifier syntax, at most 128 characters, and must be operator-allowlisted.

Reserved prefixes include `PI_`, `OMNIGREX_`, `MISE_`, `XDG_`, `LD_`, `DYLD_`, and `GIT_`.
Reserved individual variables include `PATH`, `HOME`, `ENV`, `BASH_ENV`, `SHELLOPTS`, `PYTHONPATH`, `PYTHONHOME`, `NODE_OPTIONS`, `BUN_OPTIONS`, `JAVA_TOOL_OPTIONS`, and `SSL_CERT_FILE`.
The exact validator is [internal/turnconfig/config.go](../../internal/turnconfig/config.go).
See [tool-path examples and lifecycle](../repository-owners/tool-paths-and-caches.md).

## Git identity and review artifacts

Workspace preparation sets repository-local `user.name=Omnigrex` and `user.email=agent@omnigrex.invalid` without changing global configuration or existing commits.
New Participant comments, reviews, and inline findings receive the visible Profile/Role signature; the hidden idempotency marker follows it.

A Turn ends its Stage by declaring an outcome through `complete_stage` with a summary; Omnigrex offers no separate handoff tool and posts no handoff summary on the Pull Request unless an outcome action of the Workflow does ([decision 0086](../decisions/0086-hand-off-between-stages-only-through-stage-outcomes.md)).
Inline findings use `submit_review.comments`, and review bodies hold findings without valid diff locations.
