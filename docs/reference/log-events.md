# Log events

[Reference](README.md) · [Collect logs, traces, and metrics](../operators/observability.md)

The orchestrator writes JSON lines to stdout.
This page lists what the Workflow coordinator logs about a Work Item, and the database columns that hold the same facts.

| You want to know | Look for |
| --- | --- |
| Why a Work Item stopped | `a Work Item moved to Human Handoff` in [Human Handoffs](#human-handoffs) |
| Why an action on GitHub did not happen | [Effects](#effects) and [Skipped GitHub actions](#skipped-github-actions) |
| Why an Issue lacks a comment or a change | `the mirroring of a Work Item gave something up` in [Mirroring to GitHub](#mirroring-to-github) |
| Why an event started no Stage | [Events between Stages and Work Items](#events-between-stages-and-work-items) |
| What a gate or a merge decided | [Checks, merges, and published plans](#checks-merges-and-published-plans) |
| What Omnigrex keeps retrying | [Turn results and Jobs that keep retrying](#turn-results-and-jobs-that-keep-retrying) |

## Find a Work Item in the log

The `work_item` attribute is the UUID of the Work Item, not its reference.
For `W-12`, look it up, and then search the log for it:

```sh
docker compose exec -T postgres psql --username=omnigrex --dbname=omnigrex \
  -Atc 'SELECT id FROM coordinator_work_items WHERE number = 12'
docker compose logs --no-log-prefix orchestrator | grep '<the UUID>'
```

The Workflow coordinator logs the decisions that it also records durably on the Work Item.

## Effects

An effect that fails for good, after its bounded retries or at once for a permanent failure, logs an error `an effect of a Work Item failed for good` with `work_item`, `attempt`, `effect`, `kind`, `tries`, `error`, and `attempt_state`, and its `coordinator_effects` row stays `FAILED` with its last error and finish time.
In an active Attempt it moves the Attempt to Human Handoff; in an Attempt that is already final it causes no second handoff, and the effects queued after it still run.
The effect worker takes the Work Items whose next effects are due first, and among those due at the same time, the one whose next effect `coordinator_effects` recorded first, by its `recorded` identity, so the Work Items that one Dispatcher Turn starts are submitted in the order it started them, unless a failure delays one; a Work Item due only for its projection or a checks poll comes after them.
The log also carries `ignore_failure`: the effect of an action that a Workflow Definition marks `ignore_failure: true` fails for good without a Human Handoff and blocks no effect queued after it.
A Participant retention that the store cannot schedule yet, because a Turn of the Work Item has not finished, is retried every minute and never fails for good.

## Events between Stages and Work Items

An emitted event whose Stage used up its activation budget in the Attempt logs a warning `an emitted event activated no Stage` with `work_item`, `event`, `name`, `refusal` (`BUDGET_EXHAUSTED`), and `sender`, and its `coordinator_events` row records the refusal.
An event that a Started Work Item sends to its Source Work Item, through an `omnigrex_event` action with `to: source` or as the built-in `work_item.closed`, is recorded on the Started Work Item with `to_source` true, activates nothing there, and queues a `deliver_event` effect in `coordinator_effects` whose value is the event's ID.
The effect records the event on the Source Work Item's latest Attempt once, with `sender_work_item_id` naming the Started Work Item and no `source_activation_id`, and `source_stage` is the sender's Stage, or empty for `work_item.closed`.
There, an event that a Stage's `from: started` trigger names and admits logs `an event from a Started Work Item activated a Stage of its Source Work Item` with `work_item`, `event`, `name`, `sender`, and `activation`.
One that no Stage subscribes to logs `an event from a Started Work Item started nothing: no Stage of its Source Work Item subscribes to it with from: started` with `work_item`, `event`, `name`, and `sender`.
One that arrives while the latest Attempt is in Human Handoff, completed, completing, or cancelled logs the warning above with `refusal` `ATTEMPT_INACTIVE` and starts nothing; one that the Stage's used budget refuses logs it with `BUDGET_EXHAUSTED` and then routes or hands off as for any event.
A Work Item that no Dispatcher started has no source: its delivery logs `an event sent to the Source Work Item starts nothing: no Dispatcher started this Work Item` with `work_item`, `event`, and `name`, and ends `DONE`.
A delivery that fails, such as on a failed write of the source, is retried like any effect.

## Human Handoffs

An Attempt that moves to Human Handoff logs a warning `a Work Item moved to Human Handoff; no Stage runs until a human resumes it` with `work_item`, `attempt`, `cause`, `activation`, `event`, `effect`, and `detail`, and its `coordinator_attempts` row records the same Handoff.
The cause is `LIMIT_EXHAUSTED`, `EFFECT_FAILED`, `NO_OUTCOME`, `STEP_BUDGET_EXHAUSTED`, `PROMPT_FAILED`, `TURN_FAILED`, `MUTATIONS_UNRECONCILED`, `BLOCKED`, `CHECKS_TIMED_OUT`, `CHANGE_PROPOSAL_CHANGED`, `CHECKS_UNREADABLE`, `MERGE_REFUSED`, `MERGE_TIMED_OUT`, `PUBLISH_REFUSED`, or `PUBLISH_TIMED_OUT`; for a Turn that ended without a declared outcome it is classified from the Turn's technical result.
`BLOCKED` names the activation whose Turn declared an outcome of kind `blocked`, and its `detail` names the Stage, the outcome, and the declared reason.

## Retried Turns

A Turn that ended without a declared outcome for an infrastructure cause (`TURN_FAILED`) is first retried in the same activation, up to `OMNIGREX_INFRASTRUCTURE_RETRY_LIMIT` times, and each retry logs a warning `a Turn failed for an infrastructure cause; its Turn request is retried` with `work_item`, `activation`, `turn_request`, `retry`, `limit`, and `cause`.
The retry's Turn request is `<request>.r<n>` and records the Turn request it retries, so its operation lineage continues the failed Turn's; only the Human Handoff after the last retry carries `TURN_FAILED`.
A Turn that failed because its prerequisites conflict, such as a frozen grant that is no longer its Role Policy, a Turn whose prompt failed for a subscription prerequisite (`SUBSCRIPTION_QUOTA`, `SUBSCRIPTION_AUTH`, or `SUBSCRIPTION_CONFIGURATION`), which hands off with `TURN_FAILED` at once, and the causes `PROMPT_FAILED`, `STEP_BUDGET_EXHAUSTED`, `NO_OUTCOME`, and `MUTATIONS_UNRECONCILED` are never retried, since a retry would meet the same cause.

## Closing, merging, and reopening

Closing the Issue of a Work Item logs `an Issue was closed; its Work Item ended` with `work_item`, `attempt`, and `cancelled`, which reports whether an ACTIVE Attempt was cancelled, and its `coordinator_work_items` row is `closed`.
When it cancelled an Attempt, its `coordinator_attempts` row is `CANCELLED` without a Handoff.
Closing a Work Item after its Change Proposal was merged logs `a Change Proposal was merged; its Work Item was closed` with `work_item`, `attempt`, and `state`, the Attempt's state: `COMPLETED` after a `merged` outcome that ends it.
After a merge Stage, a `close_work_item` effect in `coordinator_effects`, behind the actions of `merged`, closes it, also when GitHub closed the Issue first.
That closure of the Issue then logs only `an Issue was closed while the actions of a merge run; its Work Item is closed after them` with `work_item`.
A merge by somebody else while a `github_merge` activation polls logs `a Change Proposal was merged while an evaluated Stage that may merge it polls; the end of its Work Item waits for its next poll` with `work_item`.
A closure while a `github_merge` activation polls logs `an Issue was closed while an evaluated Stage that may close it polls; the end of its Work Item waits for its next poll` with `work_item` instead.
A poll that reads the Issue closed, or the Change Proposal merged other than by an approved merge of its `github_merge` Stage, then logs `an Issue was closed or a Change Proposal merged; its Work Item ended after the poll of its evaluated Stage` with `work_item`, `attempt`, `activation`, `stage`, and `state`, the Attempt's state: `COMPLETED` after a `merged` outcome that ends it, or `CANCELLED`.
A Human Handoff that ends such an activation other than by its poll queues an `apply_issue_state` effect in `coordinator_effects`, which reads the Issue again and, for a closed Issue, logs `an Issue was closed; its Work Item ended`.
A read that fails for good, at once for a deleted or transferred Issue or after the effect's retries, leaves the Work Item open in Human Handoff on the closed Issue: the effect is `FAILED`, and its only log is `an effect of a Work Item failed for good` with `kind` `apply_issue_state` and `attempt_state` `HUMAN_HANDOFF`; reopening the Issue and closing it again ends the Work Item, as after a `MERGE_TIMED_OUT` below.
When a read that the poll needs before it can tell the Issue closed, of the credential, the Definition snapshot, the approved head, or the Issue, fails until the deadline instead, the activation hands off with `MERGE_TIMED_OUT` and the closure ends nothing: the Work Item stays in Human Handoff until the Issue is reopened and closed again.
When the poll reads the Issue closed but its read of the Pull Request fails until the deadline, the closure cancels the Attempt without a `merged` outcome or a Handoff, even when the Pull Request was merged, and that poll logs `state` `CANCELLED`.
When the actions of `merged` run after the Attempt ended, one that fails for good only logs `an effect of a Work Item failed for good`, with `attempt_state` `COMPLETED` or `CANCELLED`, and hands nothing off.
Reopening the Issue logs `an Issue was reopened; its Work Item is dormant until a binding or a human trigger starts its next Attempt` with `work_item`, and the row is `dormant`.

## Skipped GitHub actions

An action of a Work Item without a Linked Issue, also one on its Change Proposal, logs `skipped an action: the Work Item has no Linked Issue`, and its effect is `DONE`, or `SKIPPED` for one on a Change Proposal that the Work Item has not recorded yet.
Its state indicators are skipped too: each change that has one to show logs `skipped the state indicators: the Work Item has no Linked Issue` with `work_item` and `attempt`.
A label, a command, or `omnigrex:run` on the Change Proposal of such a Work Item logs `ignored a trigger on the Change Proposal: the Work Item has no Linked Issue` with `work_item`, `trigger`, and `delivery`.
With [`OMNIGREX_GITHUB_COLLABORATION=off`](../operators/github-collaboration.md), the three log the same for every Work Item, with `GitHub collaboration is off` as the reason.

## Handoff causes of Stages without an agent

`CHECKS_TIMED_OUT` names the `github_checks` activation whose deadline passed while its checks were incomplete, in a Stage without a `timed_out` outcome; when a read was unavailable at the deadline, its detail names that read instead of checks that did not finish.
For a Stage on the default branch, its detail is the bounded summary that a `timed_out` outcome would carry: it names the evaluated head of the default branch, the checks that already failed, and those still unfinished, and counts the entries it omitted.
`CHANGE_PROPOSAL_CHANGED` names the `github_checks` activation whose Pull Request a poll found replaced, closed, merged while the Workflow has `close_on_merge: false`, moved to another repository, retargeted, or with another head branch than the Change Proposal association recorded at publication; its detail says which.
It also names the `github_merge` activation whose Work Item has no Change Proposal, or whose Pull Request a poll found changed in the same ways or merged at another head while the Workflow has `close_on_merge: false`, or with a head that moved since the Work Item's latest `review_approved` declaration.
`CHECKS_UNREADABLE` names the `github_checks` activation whose checks the coordinator can never read: its Stage is missing from the Attempt's Definition snapshot, the Work Item has no Change Proposal, the Work Item's Subject or Change Proposal reference does not decode or records no branches, or the provider's recorded checks state of the activation does not decode.
For a `github_merge` activation it has one cause only: its Stage is missing from the snapshot.
`MERGE_REFUSED` names the `github_merge` activation that merged nothing.
Its Work Item has no `review_approved` declaration that a later `review_changes_requested` declaration did not supersede, GitHub refused the merge or denied the Developer App permission, whose message its detail quotes, GitHub refused for good the comparison of the base branch with the approved head or the read of the branch policy of a base that the head is behind, whose status and message its detail quotes, or the merge can never be tried, because the Work Item's Subject or Change Proposal reference does not decode or records no branches.
`MERGE_TIMED_OUT` names the `github_merge` activation whose deadline passed while GitHub still computed whether the Pull Request can merge, or while a read, the comparison of the base branch with the approved head, or the merge call failed, or GitHub kept refusing the merge for a reason a later read may explain, which its detail then names with GitHub's sanitized message.
Its detail may also name a read that GitHub refused for good beside one that kept failing for now, such as a denied branch policy read, which is fixed as for `MERGE_REFUSED` before the Work Item resumes.
Each poll whose comparison or policy read failed for now also logs the failed-read warning below.
`PUBLISH_REFUSED` names the `repository_publish` activation that could not publish its plan: the Work Item holds no plan to publish, a placeholder of its path or message has no value or the rendered path is invalid, GitHub refused the branch, the commit, the Side Pull Request, the comment that links it on the Issue, or the merge, whose answer its detail quotes, such as a ruleset's or push protection's refusal, another branch's name blocks the Stage's branch, another Pull Request uses the Stage's branch, a required check failed, the Side Pull Request conflicts or is behind, its head is no head the Stage recorded, or someone else closed it, merged it at another head, retargeted it, or pushed to it before the Stage published the plan through it.
`PUBLISH_TIMED_OUT` names the `repository_publish` activation whose deadline passed while a required check had not passed, GitHub still computed whether the Side Pull Request can merge, GitHub still reported the head the Stage wrote onto, or a GitHub read or write kept failing for now.
For a `repository_publish` activation, `CHECKS_UNREADABLE` has one cause only: its Stage is missing from the snapshot.
A `CHANGE_PROPOSAL_CHANGED`, `CHECKS_UNREADABLE`, `MERGE_REFUSED`, `MERGE_TIMED_OUT`, `PUBLISH_REFUSED`, or `PUBLISH_TIMED_OUT` handoff of a polled activation is preceded by a warning `the coordinator stopped reading the checks of a Work Item` with `work_item`, `attempt`, `activation`, `stage`, and `cause`.

## Checks, merges, and published plans

When the coordinator decides the checks of a `github_checks` activation, it logs `the coordinator decided the checks of a Work Item` with `work_item`, `attempt`, `activation`, `stage`, `verdict` (`passed`, `failed`, or `timed_out`), `head`, and `failing_checks`, and the activation's `coordinator_activations` row records the outcome, its head, and its summary.
For a Stage on the default branch, `head` is the default branch's head that the Stage evaluated, empty when no read of it succeeded before the deadline, and the row's `checks_provider_head` is `true`; its outcome records no Change Proposal head.
A `github_checks` activation on the Change Proposal that a trigger without a revision, such as a command, starts in an active Attempt evaluates the Change Proposal head that the coordinator read live for its request, so its row records that head with `checks_provider_head` `false`, and a request that finds no Change Proposal is refused with a comment and records no activation; one that finds a closed Change Proposal starts and hands off with `CHANGE_PROPOSAL_CHANGED`.
A `github_merge` activation that such a trigger starts records `checks_provider_head` `true` and the head of the latest `review_approved` declaration once its provider reads it.
A `github_merge` activation logs the same lines, with `verdict` `merged` or `conflicted` and no failing checks.
A `repository_publish` activation logs them with `verdict` `published` and `head` the head it pushed, empty when the default branch already held the plan and it pushed nothing, its `checks_provider_head` is `true`, and its `checks_state` records its Side Pull Request (`pull_request`), that head (`head`), the plan revision it wrote, the base branch, whether it opened that Side Pull Request rather than adding a commit to an open one (`opened`), the plan's path (`path`), whether it posted the comment that links the Side Pull Request (`linked`), between the two polls of a write the commit it created and recorded before the branch pointed at it (`pending`) and the commit it created it on (`pending_parent`), and, after it added a commit to an open Side Pull Request, the head it wrote onto and how many polls it has waited for GitHub to report the new head.
The coordinator passes the provider the `checks_head` and `checks_state` values of the Work Item's activations of the Stage, in every Attempt whose snapshot makes the Stage a `repository_publish` Stage, as the heads the Stage pushed and the commits it recorded.
With `document: plan`, its row's `published_revision` column records the number of the Work Item's own plan revision that `published` wrote, which becomes the Work Item's current plan; it is NULL for every other activation.
When GitHub refuses to delete the head branch of a merged Pull Request, or the deletion still fails at the deadline, `merged`, or `published` for a `repository_publish` activation's Side Pull Request, still follows and the coordinator also logs a warning `the coordinator decided an evaluated Stage but left something undone` with `work_item`, `attempt`, `activation`, `stage`, and `warning`, which names the branch and GitHub's refusal, so an operator can delete the branch.
A poll whose read of GitHub fails logs a warning `a read of the checks of a Work Item failed; the next poll reads them again` with `work_item`, `activation`, and `error`; the evaluation keeps waiting until its deadline.
When a Stage on the default branch decides an outcome that neither ends the Attempt nor hands off and the coordinator cannot read the Change Proposal head for the queue, it logs a warning `the coordinator could not read the Change Proposal head for the queue after an evaluated outcome` with `work_item`, `activation`, `stage`, and `error`; that outcome then drops no queued request as `STALE_REVISION`.
A `github_merge` poll logs the same warning for a merge call or a head-branch deletion that failed for now, which the next polls retry until the deadline, and a `repository_publish` poll for a GitHub read or write of its branch, commit, Side Pull Request, or merge that failed for now.
While an activation waits, its `checks_head`, `checks_started`, `checks_deadline`, and `checks_next_poll` columns show the head it evaluates, when that evaluation started, its deadline, and its next poll.
Its `checks_state` column holds the provider's opaque evaluation state byte for byte as the provider wrote it, such as the GitHub provider's verified base and test merge commits and frozen required checks, and is NULL until the provider records one.
The state is JSON stored as `bytea`; `convert_from(checks_state, 'UTF8')` shows it as text.

## State indicators and the activation queue

A projection of the Work Item on its Issue that exhausts its retries logs an error `the projection of a Work Item on its Issue exhausted its retries; the next change of the Work Item projects it again` with `work_item`, `tries`, and `error`, and the `coordinator_work_items` row records it in its `projection_*` columns.
A queued activation that ends without running logs `a queued activation ended without running` with `work_item`, `attempt`, `activation`, `stage`, and `dropped` (`SUPERSEDED` or `STALE_REVISION`), and its `coordinator_activations` row records the same reason in `dropped`.

## Plans and created Work Items

When the coordinator records a declaration of kind `plan_published`, it logs `the coordinator recorded a plan revision of a Work Item` with `work_item`, `attempt`, `activation`, `stage`, `outcome`, `plan_revision` (`P1`, `P2`, and so on), and `investigated_commit`, the default-branch commit the Planner's Turn investigated.
The activation's `coordinator_activations` row records the same values in `plan_revision`, as a number, and `investigated_commit`.
No action shows the investigated commit on GitHub, and only a `repository_publish` Stage shows a plan revision there, in its Side Pull Request's body ("revision P2") and wherever its path or message uses `{revision}`: besides an agent's `get_plan` answer, they appear in this log and these columns, and a plan revision also in the `plan_pins` of the Work Items that pin it, described below.
When a Dispatcher's `create_work_item` creates a Started Work Item, the coordinator logs `the coordinator started a Work Item from its Source Work Item` with `work_item`, `source_work_item`, `key`, `workflow`, and `plan_pins`, its [Pinned plans](started-work-items.md#pinned-plans-and-get_plan), nearest source first, such as `P2 of <work item>, P1 of <work item>`, or `none`.
When a `work_item_create` action creates a Work Item, it logs `a Workflow created a Work Item` with `work_item` and `source_work_item` instead.
The `coordinator_started_work_items` table holds one row per Source Work Item and key, with the Workflow, the SHA-256 of the call's content, the keys that the call's `depends_on` named, in its order, and the Started Work Item, `work_item_id`.
Its `plan_pins` column holds the Pinned plans as a JSON array, nearest source first, each with the pinned Work Item's ID, `work_item`, and the number of its plan revision, `revision`, the `plan_revision` of that Work Item's activation.
The row is written together with the Work Item, its first Attempt, and an entry in both conversations, and never changes.
A `create_work_item` call that failed for another reason than a refusal logs a warning `create_work_item failed; a call again with its key finds the Work Item or creates it` with `source_work_item`, `key`, `workflow`, and `error`.
It created nothing, unless the `error` says that the outcome of the write is unknown: then the Work Item may exist, and a call again with the same key returns it.
A call that is refused because the Workflow Definitions of the default branch do not load logs `create_work_item was refused, because the Workflow Definitions of the default branch do not load` with the same attributes; `error` has the reason, which the agent does not get.
The row of a created Work Item in `work_item_issue_parents`, if any, holds the Issue of the Work Item it comes from, where [mirroring](#mirroring-to-github) adds its own Issue as a sub-issue, and that Issue's labels; `mirror_nest_waits` in `coordinator_work_items` tells that it is not a sub-issue yet.
A `list_work_items` call that cannot read the Started Work Items, such as when GitHub fails a Change Proposal read, logs a warning `list_work_items could not read the Started Work Items of a Work Item` with `work_item` and `error`.
The closure of a Work Item on which a Workflow ran queues a `report_started` effect, which comments on its Issue with its open Started Work Items and does nothing without any; its failure for good logs `an effect of a Work Item failed for good` as for any effect, and it ignores its failure, so it moves nothing to Human Handoff.

## Mirroring to GitHub

The mirroring of Work Items to GitHub runs beside the effects, and its lanes are the rows of `coordinator_mirroring`: `CONVERSATION` posts entries on the Linked Issue, with `handled` the position of the last one; `ISSUE` creates the Issue that a Work Item asks for, adds the Issue of a Work Item that a Workflow created as a sub-issue, and writes the title, description, and state, with `handled` the number of the last change (`mirror_changes` of `coordinator_work_items`); and `REVIEWS` posts the Reviews that people give [in Omnigrex itself](acting-in-omnigrex.md) on the pull request, with `handled` the position of the last one.
A Work Item without a Linked Issue has only the lane `REVIEWS`.
A row with `tries` above 0 waits for its retry at `not_before`; a failed try is not logged.
When Omnigrex gives an entry or a write up, after eight tries or at once when GitHub refuses it for good, it logs an error `the mirroring of a Work Item gave something up; the Workflow goes on` with `work_item`, `lane`, `number`, `tries`, and `error`, and keeps the cause and the time in `failure` and `failed_at` until the lane works again.
Nothing needs a repair: later entries are tried in any case, and an entry that was given up stays off the Issue or the pull request, while the next change of the title, the description, or the state writes all three as they are then.
When a question round was given up, people do not see its questions: the conversation holds only the round's ID, and the questions are in the `rounds` of `state` in the Work Item's row of `work_item_collaboration`.
An output that did not fit in the notice of a Human Handoff is in `outcome_output_redacted`, or in `outcome_output` when that is empty, of the activation's row in `coordinator_activations`.

## Resume and reactivation

A resume or reactivation logs `a Work Item started a new Attempt` with `work_item`, `attempt`, `stage`, and `activation`.
A reactivating review or push whose revision is no longer the Change Proposal head logs `a reactivation by a stale revision started no Attempt` with `work_item`, `stage`, `revision`, and `head`.
When the labels an earlier Attempt projected cannot be read, a warning `the labels an earlier Attempt projected were not read; the projection leaves them alone` names `attempt` and `error`, and the latest Attempt is projected regardless.
A Human Handoff that ends a running Turn queues a `stop_turn` effect in `coordinator_effects`, and the activation's `stopping` column stays true until the Turn's result is consumed.
Human trigger events that do not fire, because the actor is below the trigger's policy, is a GitHub App or bot, or no Stage subscribes, are ignored without a log entry; the webhook delivery records the event.
A review or push that does not concern the Work Item's Change Proposal logs at debug level `a review or push that does not concern the Work Item's Change Proposal fires no trigger` with `work_item`, `trigger`, and `delivery`.

## Turn results and Jobs that keep retrying

When the Turn submissions of a consumed Turn result cannot be made due at once, a warning `the Turn submissions of a consumed Turn result were not expedited; the effect worker retries them` names `turn_request`, `work_item`, and `error`.
When the effects of a consumed Turn result fail to run after the result was acknowledged, a warning `the effects of a consumed Turn result did not run; the effect worker runs them` names `turn_request`, `work_item`, and `error`.
An irreversible Job of a Turn that first exhausts its attempts, its result delivery, the stop of its Runtime Process, or the reconciliation of its mutations, logs an error `an irreversible Job of a Turn exhausted its attempts and keeps retrying; a safety report is published` with `job`, `kind` (`result_delivery`, `runtime_stop`, or `mutation_reconciliation`), `turn_request`, `diagnostic`, `work_item`, `attempt`, `activation`, and `stage`, once the comment on the Issue is published; the `agent_turn_job_exhaustions` row of the Job records the notice and its acknowledgment.
When the Issue's closure cancelled the Turn's Attempt, a warning `an exhausted Job of a Turn that the closure of its subject owns keeps retrying; nothing is reported` names `job`, `kind`, `turn_request`, `diagnostic`, `work_item`, and `attempt`.
A safety report that fails logs a warning `the safety report of an exhausted Job failed; it is tried again` with the same Job fields, `tries`, `error`, and `retry_at`, and the notice's `report_tries` and `report_not_before` columns record the retry.
After eight tries, or at once for a permanent failure such as a missing Issue, a missing permission, or a Turn request that no Work Item runs, an error `the safety report of an exhausted Job failed for good; the Job keeps retrying without a report` with `tries` and `error` acknowledges the notice without a report.
