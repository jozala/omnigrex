# Application Observability Contract and Deployment Handoff

## Application Contract

Use the [operator observability guide](../operators/observability.md#application-metrics) for configuration and lifecycle behavior.
The application uses OpenTelemetry and OTLP/HTTP; backend-specific configuration belongs outside this repository.
Logs remain JSON on stdout and use the existing Docker collection route.

Operation instrumentation scope is `github.com/jozala/omnigrex/operations`.
Fixed operation names are `agent_turn.execute`, `runtime_process.launch`, `mcp.tool.execute`, `webhook.process`, `mutation.recover`, `runtime_process.cleanup`, `coordinator.submit_turn`, `coordinator.consume_result`, and `coordinator.process_effect`.
Other operation names, including the operations of the legacy coordinator that the [legacy series mapping](#legacy-coordinator-series) lists, export nothing.
Only claimed/admitted work creates these spans; idle claims, readiness checks, heartbeats, and individual Agent Events do not.

The configurable coordinator reports its operations through a neutral telemetry port of its core, which imports no telemetry provider.
`coordinator.process_effect` is one run of one claimed effect, whichever worker runs it, the drain after a binding or a consumed result included; a failed try ends with its error, so every try of a retried effect counts.
`coordinator.submit_turn` is one run of a Turn submission, nested in the `coordinator.process_effect` of its `submit_turn` effect; a submission refused because the Session is still busy is a failure that the effect retries.
`coordinator.consume_result` is one consumption of one claimed Turn result, up to its acknowledgement; a consumption whose write fails, so that the result is released for a retry, ends with its error.
An idle poll that claims no result and finds no due effect starts no operation.
Coordinator operations carry no Workflow, Stage, repository, Issue, or Work Item attribute; use the coordinator's logs, which name the Work Item, for those.
The `work_item` attribute of these logs is the Work Item's UUID, not its reference: for `W-12`, find it with `SELECT id FROM coordinator_work_items WHERE number = 12`.

Operation-start and completion logs expose available domain IDs, Role, and Stage without fetching extra state for telemetry.
Context-aware diagnostics and operation logs include `trace_id` and `span_id` only for valid contexts, including unsampled contexts.
Normal `slog.WithGroup` behavior applies to appended correlation fields; the production logger uses no group around these fields.
Do not put trace/span IDs or domain IDs into log stream labels.

Execution finalization retains execution trace identity while keeping its independent lease-cancellation semantics.
Admitted MCP mutation spans outlive HTTP disconnection and end after actual execution and durable finalization.
Execution, runtime-originated MCP requests, and later recovery can belong to separate traces; join investigations using domain IDs.
Sampling or delivery loss can leave a log's trace link without a stored trace.
Long execution spans are exported only when they end.

The Workflow coordinator logs the decisions that it also records durably on the Work Item.
An effect that fails for good, after its bounded retries or at once for a permanent failure, logs an error `an effect of a Work Item failed for good` with `work_item`, `attempt`, `effect`, `kind`, `tries`, `error`, and `attempt_state`, and its `coordinator_effects` row stays `FAILED` with its last error and finish time.
In an active Attempt it moves the Attempt to Human Handoff; in an Attempt that is already final it causes no second handoff, and the effects queued after it still run.
The effect worker takes the Work Items whose next effects are due first, and among those due at the same time, the one whose next effect `coordinator_effects` recorded first, by its `recorded` identity, so the Work Items that one Dispatcher Turn starts are submitted in the order it started them, unless a failure delays one; a Work Item due only for its projection or a checks poll comes after them.
The log also carries `ignore_failure`: the effect of an action that a Workflow Definition marks `ignore_failure: true` fails for good without a Human Handoff and blocks no effect queued after it.
A Participant retention that the store cannot schedule yet, because a Turn of the Work Item has not finished, is retried every minute and never fails for good.
An emitted event whose Stage used up its activation budget in the Attempt, or that an outcome completing the Attempt emits, logs a warning `an emitted event activated no Stage` with `work_item`, `event`, `name`, `refusal` (`BUDGET_EXHAUSTED` or `ATTEMPT_COMPLETED`), and `sender`, and its `coordinator_events` row records the refusal.
`ATTEMPT_COMPLETED` comes only from a Definition snapshot stored before validation refused an event in an ending outcome.
An event that a Started Work Item sends to its Source Work Item, through an `omnigrex_event` action with `to: source` or as the built-in `work_item.closed`, is recorded on the Started Work Item with `to_source` true, activates nothing there, and queues a `deliver_event` effect in `coordinator_effects` whose value is the event's ID.
The effect records the event on the Source Work Item's latest Attempt once, with `sender_work_item_id` naming the Started Work Item and no `source_activation_id`, and `source_stage` is the sender's Stage, or empty for `work_item.closed`.
There, an event that a Stage's `from: started` trigger names and admits logs `an event from a Started Work Item activated a Stage of its Source Work Item` with `work_item`, `event`, `name`, `sender`, and `activation`.
One that no Stage subscribes to logs `an event from a Started Work Item started nothing: no Stage of its Source Work Item subscribes to it with from: started` with `work_item`, `event`, `name`, and `sender`.
One that arrives while the latest Attempt is in Human Handoff, completed, completing, or cancelled logs the warning above with `refusal` `ATTEMPT_INACTIVE` and starts nothing; one that the Stage's used budget refuses logs it with `BUDGET_EXHAUSTED` and then routes or hands off as for any event.
A Work Item that no Dispatcher started has no source: its delivery logs `an event sent to the Source Work Item starts nothing: no Dispatcher started this Work Item` with `work_item`, `event`, and `name`, and ends `DONE`.
A delivery that fails, such as on a failed write of the source, is retried like any effect.
An Attempt that moves to Human Handoff logs a warning `a Work Item moved to Human Handoff; no Stage runs until a human resumes it` with `work_item`, `attempt`, `cause`, `activation`, `event`, `effect`, and `detail`, and its `coordinator_attempts` row records the same Handoff.
The cause is `LIMIT_EXHAUSTED`, `EFFECT_FAILED`, `NO_OUTCOME`, `STEP_BUDGET_EXHAUSTED`, `PROMPT_FAILED`, `TURN_FAILED`, `MUTATIONS_UNRECONCILED`, `BLOCKED`, `CHECKS_TIMED_OUT`, `CHANGE_PROPOSAL_CHANGED`, `CHECKS_UNREADABLE`, `MERGE_REFUSED`, `MERGE_TIMED_OUT`, `PUBLISH_REFUSED`, or `PUBLISH_TIMED_OUT`; for a Turn that ended without a declared outcome it is classified from the Turn's technical result, which replaces the earlier no-outcome warning.
`BLOCKED` names the activation whose Turn declared an outcome of kind `blocked`, and its `detail` names the Stage, the outcome, and the declared reason.
A Turn that ended without a declared outcome for an infrastructure cause (`TURN_FAILED`) is first retried in the same activation, up to `OMNIGREX_INFRASTRUCTURE_RETRY_LIMIT` times, and each retry logs a warning `a Turn failed for an infrastructure cause; its Turn request is retried` with `work_item`, `activation`, `turn_request`, `retry`, `limit`, and `cause`.
The retry's Turn request is `<request>.r<n>` and records the Turn request it retries, so its operation lineage continues the failed Turn's; only the Human Handoff after the last retry carries `TURN_FAILED`.
A Turn that failed because its prerequisites conflict, such as a frozen grant that is no longer its Role Policy, a Turn whose prompt failed for a subscription prerequisite (`SUBSCRIPTION_QUOTA`, `SUBSCRIPTION_AUTH`, or `SUBSCRIPTION_CONFIGURATION`), which hands off with `TURN_FAILED` at once, and the causes `PROMPT_FAILED`, `STEP_BUDGET_EXHAUSTED`, `NO_OUTCOME`, and `MUTATIONS_UNRECONCILED` are never retried, since a retry would meet the same cause.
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
An action of a Work Item without a Linked Issue, also one on its Change Proposal, logs `skipped an action: the Work Item has no Linked Issue`, and its effect is `DONE`, or `SKIPPED` for one on a Change Proposal that the Work Item has not recorded yet.
Its state indicators are skipped too: each change that has one to show logs `skipped the state indicators: the Work Item has no Linked Issue` with `work_item` and `attempt`.
A label, a command, or `omnigrex:run` on the Change Proposal of such a Work Item logs `ignored a trigger on the Change Proposal: the Work Item has no Linked Issue` with `work_item`, `trigger`, and `delivery`.
Reopening it logs `an Issue was reopened; its Work Item is dormant until a binding or a human trigger starts its next Attempt` with `work_item`, and the row is `dormant`.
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
A projection of the Work Item on its Issue that exhausts its retries logs an error `the projection of a Work Item on its Issue exhausted its retries; the next change of the Work Item projects it again` with `work_item`, `tries`, and `error`, and the `coordinator_work_items` row records it in its `projection_*` columns.
A queued activation that ends without running logs `a queued activation ended without running` with `work_item`, `attempt`, `activation`, `stage`, and `dropped` (`SUPERSEDED` or `STALE_REVISION`), and its `coordinator_activations` row records the same reason in `dropped`.
When the coordinator records a declaration of kind `plan_published`, it logs `the coordinator recorded a plan revision of a Work Item` with `work_item`, `attempt`, `activation`, `stage`, `outcome`, `plan_revision` (`P1`, `P2`, and so on), and `investigated_commit`, the default-branch commit the Planner's Turn investigated.
The activation's `coordinator_activations` row records the same values in `plan_revision`, as a number, and `investigated_commit`.
No action shows the investigated commit on GitHub, and only a `repository_publish` Stage shows a plan revision there, in its Side Pull Request's body ("revision P2") and wherever its path or message uses `{revision}`: besides an agent's `get_plan` answer, they appear in this log and these columns, and a plan revision also in the `plan_pins` of the Work Items that pin it, described below.
When a Dispatcher's `create_work_item` or the effect worker binds a Started Work Item, the coordinator logs `the coordinator started a Work Item from its Source Work Item` with `work_item`, `source_work_item`, `key`, `workflow`, and `plan_pins`, its [Pinned plans](../reference/repository-configuration.md#pinned-plans-and-get_plan), nearest source first, such as `P2 of <work item>, P1 of <work item>`, or `none`.
The `coordinator_started_work_items` table holds one row per Source Work Item and key, with the Workflow, the title, the SHA-256 of the call's content, the reservation time `reserved_at`, and `called_at`, the start of the latest call that may create its Issue, which a call again moves forward before it creates anything.
Its `plan_pins` column holds the Pinned plans as a JSON array, nearest source first, each with the pinned Work Item's ID, `work_item`, and the number of its plan revision, `revision`, the `plan_revision` of that Work Item's activation; the row records them with the reservation, each call again replaces them before it creates anything while `work_item_id` is NULL, the table's trigger refuses any change of them once the row records its Started Work Item.
A reserved key whose Issue was not yet recorded has a NULL `work_item_id`; the row records it once, when the call or the effect worker records the Started Work Item, and never changes it after that.
The Issue itself is in the row of `work_item_linked_issues` with the same `work_item_id`, as `issue_id` and `issue_number`; that row is written together with `work_item_id`, so it can exist before the Work Item does.
A NULL `work_item_id` means that no linking comment was posted yet, since Omnigrex posts it only after it records the Issue.
Its `settled` and `settled_at` columns record why and when the row stopped needing a binding by the effect worker: `BOUND` once its Work Item is bound, `CLOSED` when its Issue was closed when the call's binding or the effect worker would have bound it, or gone, deleted or transferred, at two reads by the effect worker after the call can no longer be running, and `RETIRED` when no Issue of its reserved key was found once no call of the key could still create it.
`CLOSED` means only "settled because the Issue was closed or gone when the binding looked", not that no Work Item exists; the call's binding or the effect worker settles a closed Issue, and only the effect worker settles a gone one, since the call never does: a human's binding label after a reopening, or a binding that raced the settlement, can bind it, so a reader of the links, such as `list_work_items`, which shows a Dispatcher its Started Work Items, looks `work_item_id` up in `coordinator_work_items` rather than inferring it from `settled`.
`BOUND` and `CLOSED` never change, while a call again with a `RETIRED` key, or the record of its Started Work Item, clears its settlement.
Its `linked` column records the linking comment on the Source Work Item's Issue: `POSTED`, or `ABANDONED` after a failure that no retry cures, such as a deleted, transferred, or locked Issue.
It stays NULL on a `RETIRED` row, and on a recorded row until the comment is posted or abandoned, so a recorded row may lack the comment after a transient failure and is `ABANDONED` without it after a permanent one.
The effect worker reads only rows whose `settled` is NULL, that are `CLOSED` with `reported` false, or that record a Started Work Item with NULL `linked`, through a partial index.
A row with NULL `settled` whose `work_item_id` names no row of `coordinator_work_items` is a Started Work Item whose binding its call did not finish; the effect worker binds it after the next consumed Turn result, or within a minute.
When the effect worker completes such a Started Work Item, or finds the Issue of a reserved key whose call can no longer be running and binds it, it logs `the coordinator completed a Started Work Item that its create_work_item call left unbound` with `source_work_item`, `key`, `workflow`, and `work_item`.
When the Issue is closed before the binding, it logs `the Issue of a Started Work Item was closed before its binding; it starts no work` with `work_item`, `source_work_item`, `key`, and `workflow` instead.
Once it settles such a row, or a gone one below, `CLOSED`, Omnigrex records `work_item.closed` on the Source Work Item, with the row's `work_item_id` as `sender_work_item_id`, and then sets the row's `reported` column true.
When that fails, it logs a warning `the closure of a Started Work Item that was never bound did not reach its Source Work Item; the effect worker delivers it` with `work_item`, `source_work_item`, `key`, `name`, and `error`, and leaves `reported` false, so the effect worker delivers the event again without reading the Issue, which may have been reopened meanwhile.
A failed write of `reported` after the delivery logs a warning `the report of a closed Started Work Item was not recorded; the effect worker records it` with `work_item`, `source_work_item`, `key`, and `error`; the delivery made again records nothing more on the source.
`reported` is true only on a `CLOSED` row and never changes back.
When GitHub answers the call's binding that the Issue is gone, with 404 or 410 or an Issue number that names another Issue, the call logs a warning `the Issue of a Started Work Item was not found for its binding; the effect worker binds it later` with the same attributes and `error`, settles nothing, and fails as unavailable.
When GitHub answers the effect worker so, it logs a warning `the Issue of a Started Work Item was not found; the coordinator reads it again before it gives up` with `source_work_item`, `key`, `workflow`, `work_item`, `called`, and `error`, until the call can no longer be running and a second read since then finds the Issue gone too.
It then settles the row `CLOSED` and logs a warning once, `the Issue of a Started Work Item is gone; it starts no work`, with `source_work_item`, `key`, `workflow`, `work_item`, and `error`.
When the call or the effect worker cannot comment on the Source Work Item's Issue for good, as for a deleted, transferred, or locked Issue, it logs a warning `a Started Work Item cannot be linked from its Source Work Item; the coordinator stops trying` with `source_work_item`, `key`, `workflow`, `work_item`, and `error`.
When the call's comment fails otherwise, it logs a warning `the linking comment of a Started Work Item failed; the effect worker tries again` with `source_work_item`, `key`, `work_item`, and `error`, and binds the Started Work Item anyway.
When a second lookup since the latest call finds no Issue of a reserved key either, it retires the key and logs a warning once, `a reserved Started Work Item has no subject; the coordinator stops looking, and a create_work_item call again with the same key still starts it`, with `source_work_item`, `key`, `workflow`, `reserved`, and `called`.
Before it settles a row `BOUND`, the call or the effect worker reads the Issue again with its comments, records the comments that changed meanwhile and, while the Issue is open, its title and description, and ends the Work Item if the Issue was closed, as for any closure.
A failure of any of these reads, records, or the closure logs a warning `the state of a bound Started Work Item's Issue was not applied; the effect worker applies it before it settles the link` with `work_item`, `source_work_item`, `key`, and `error`, and leaves `settled` NULL, so the effect worker reads the Issue again.
An Issue that GitHub answers as gone to that read is the exception: its Work Item exists and nothing is left to bind, so the row is settled `BOUND` with a warning `the Issue of a bound Started Work Item is gone; the coordinator settles its link as bound` with `work_item`, `source_work_item`, `key`, and `error`.
A Started Work Item whose Definitions are invalid or whose Workflow the default branch no longer defines logs a warning `a Started Work Item that its create_work_item call left unbound cannot be bound now; the coordinator tries again` with `source_work_item`, `key`, `workflow`, `work_item`, and `reason`.
Any other failure, such as a GitHub failure of the lookup or the comment, logs a warning `the coordinator could not finish a Started Work Item; it tries again later` with `source_work_item`, `key`, `workflow`, `work_item`, and `error`; either way the effect worker tries again with a growing delay of up to an hour, and the effects of other Work Items go on meanwhile.
A failed write of the settlement logs a warning `the link of a Started Work Item was not settled; the effect worker settles it` with `source_work_item`, `key`, `settlement`, and `error`.
The row's `depends_on` holds the keys that the call's `depends_on` named, in the call's order, an empty array for none, and never changes; `reservation_order`, an identity that never changes, orders the rows of one Source Work Item for `list_work_items`, the one reserved last first.
The call or the effect worker whose write records the linking comment's state then adds the Started Work Item's Issue as a sub-issue of the Source Work Item's Issue, at most once, so a coordinator that stops between the two leaves it no sub-issue; a failure logs a warning `a Started Work Item was not shown as a sub-issue of its Source Work Item; the link stays recorded and nothing hands off` with `source_work_item`, `key`, `workflow`, `work_item`, and `error`, and is not tried again.
A `list_work_items` call that cannot read the Started Work Items, such as when GitHub fails a Change Proposal read, logs a warning `list_work_items could not read the Started Work Items of a Work Item` with `work_item` and `error`.
The closure of a Source Work Item's Issue queues a `report_started` effect, which comments on that Issue with its open Started Work Items; its failure for good logs `an effect of a Work Item failed for good` as for any effect, and it ignores its failure, so it moves nothing to Human Handoff.
The mirroring of Work Items to GitHub runs beside the effects, and its lanes are the rows of `coordinator_mirroring`: `CONVERSATION` posts entries on the Linked Issue, with `handled` the position of the last one; `ISSUE` writes the title, description, and state, with `handled` the number of the last change (`mirror_changes` of `coordinator_work_items`); and `REVIEWS` posts the Reviews that people give in Omnigrex, once a later release brings its UI, on the pull request, with `handled` the position of the last one.
A Work Item without a Linked Issue has only the lane `REVIEWS`.
A row with `tries` above 0 waits for its retry at `not_before`; a failed try is not logged.
When Omnigrex gives an entry or a write up, after eight tries or at once when GitHub refuses it for good, it logs an error `the mirroring of a Work Item gave something up; the Workflow goes on` with `work_item`, `lane`, `number`, `tries`, and `error`, and keeps the cause and the time in `failure` and `failed_at` until the lane works again.
Nothing needs a repair: later entries are tried in any case, and an entry that was given up stays off the Issue or the pull request, while the next change of the title, the description, or the state writes all three as they are then.
When a question round was given up, people do not see its questions: the conversation holds only the round's ID, and the questions are in the `rounds` of `state` in the Work Item's row of `work_item_collaboration`.
An output that did not fit in the notice of a Human Handoff is in `outcome_output_redacted`, or in `outcome_output` when that is empty, of the activation's row in `coordinator_activations`.
A resume or reactivation logs `a Work Item started a new Attempt` with `work_item`, `attempt`, `stage`, and `activation`.
A reactivating review or push whose revision is no longer the Change Proposal head logs `a reactivation by a stale revision started no Attempt` with `work_item`, `stage`, `revision`, and `head`.
When the labels an earlier Attempt projected cannot be read, a warning `the labels an earlier Attempt projected were not read; the projection leaves them alone` names `attempt` and `error`, and the latest Attempt is projected regardless.
A Human Handoff that ends a running Turn queues a `stop_turn` effect in `coordinator_effects`, and the activation's `stopping` column stays true until the Turn's result is consumed.
Human trigger events that do not fire, because the actor is below the trigger's policy, is a GitHub App or bot, or no Stage subscribes, are ignored without a log entry; the webhook delivery records the event.
A review or push that does not concern the Work Item's Change Proposal logs at debug level `a review or push that does not concern the Work Item's Change Proposal fires no trigger` with `work_item`, `trigger`, and `delivery`.
When the Turn submissions of a consumed Turn result cannot be made due at once, a warning `the Turn submissions of a consumed Turn result were not expedited; the effect worker retries them` names `turn_request`, `work_item`, and `error`.
When the effects of a consumed Turn result fail to run after the result was acknowledged, a warning `the effects of a consumed Turn result did not run; the effect worker runs them` names `turn_request`, `work_item`, and `error`.
An irreversible Job of a Turn that first exhausts its attempts, its result delivery, the stop of its Runtime Process, or the reconciliation of its mutations, logs an error `an irreversible Job of a Turn exhausted its attempts and keeps retrying; a safety report is published` with `job`, `kind` (`result_delivery`, `runtime_stop`, or `mutation_reconciliation`), `turn_request`, `diagnostic`, `work_item`, `attempt`, `activation`, and `stage`, once the comment on the Issue is published; the `agent_turn_job_exhaustions` row of the Job records the notice and its acknowledgment.
When the Issue's closure cancelled the Turn's Attempt, a warning `an exhausted Job of a Turn that the closure of its subject owns keeps retrying; nothing is reported` names `job`, `kind`, `turn_request`, `diagnostic`, `work_item`, and `attempt`.
A safety report that fails logs a warning `the safety report of an exhausted Job failed; it is tried again` with the same Job fields, `tries`, `error`, and `retry_at`, and the notice's `report_tries` and `report_not_before` columns record the retry.
After eight tries, or at once for a permanent failure such as a missing Issue, a missing permission, or a Turn request that no Work Item runs, an error `the safety report of an exhausted Job failed for good; the Job keeps retrying without a report` with `tries` and `error` acknowledges the notice without a report.

## Metrics

These are OpenTelemetry instrument names, before backend translation.
Only the listed attributes are exported; resource metadata is additional.
Each instrument exports its declared unit, such as `s` or `{attempt}`, which backend translation may turn into a name suffix.

| Instrument | Kind / unit | Attributes | Semantics |
| --- | --- | --- | --- |
| `omnigrex.agent_turn.active` | Observable gauge / turns | None | Turns in `STARTING`, `RUNNING`, `CANCELLING`, `SETTLING`, or `RECONCILING`; excludes queued and terminal turns. |
| `omnigrex.work.pending` | Observable gauge / items | `queue_category` | Due, durably unleased, domain-eligible work in the table below. |
| `omnigrex.work.oldest_pending_age` | Observable gauge / seconds | `queue_category` | Time since the oldest eligible item's availability; zero when empty. |
| `omnigrex.mutation.unresolved` | Observable gauge / mutations | None | Mutation rows in `UNKNOWN` or `RECONCILING`, including retained history of finished owners until actually resolved. |
| `omnigrex.mutation.oldest_unresolved_age` | Observable gauge / seconds | None | Conservative upper bound from mutation `started_at`, falling back to `admitted_at`; zero when empty. |
| `omnigrex.operation.attempts` | Counter / attempts | `operation`, `outcome` | Completed observed logical attempts, independent of trace sampling. |
| `omnigrex.operation.duration` | Histogram / seconds | `operation` | Wall-clock duration including internal retry waits and finalization. |
| `omnigrex.observation.failures` | Counter / collections | None | One increment per failed durable snapshot or collection-gate timeout. |
| `omnigrex.coordinator.attempts` | Observable gauge / attempts | `state` | The latest Attempt of each configurable coordinator Work Item by its state: `ACTIVE`, `COMPLETED`, `HUMAN_HANDOFF`, or `CANCELLED`; closed Work Items count, earlier Attempts and Work Items without an Attempt do not. |
| `omnigrex.coordinator.handoffs` | Counter / handoffs | `cause`, `role` | Human Handoffs the coordinator recorded, counted once each after the write that recorded it is durable. |

The Human Handoff `cause` is one of the causes the coordinator records on the Attempt, listed in the [application contract](#application-contract); the step budget is `STEP_BUDGET_EXHAUSTED`.
The `role` is the Role bound to the Handoff's Stage: the Stage whose activation budget a `LIMIT_EXHAUSTED` Handoff names, and otherwise the Stage of the activation the Handoff names.
An Attempt records the Role of each agent Stage's Agent Profile at its commit when it starts, so counting a Handoff reads nothing from GitHub.
The value is `DEVELOPER`, `REVIEWER`, `PLANNER`, or `DISPATCHER`, `none` for a Stage that runs no Turn, such as a `github_checks` Stage, and `unknown` for any other Role.
A duplicate delivery of a Turn result never counts a Handoff again, a write that failed counts nothing until its retry, and a write whose commit outcome is unknown may lose its count but never counts it twice.
Workflow and Stage names, repositories, Issues, and Work Items are never metric attributes; the Human Handoff warning log names the Work Item and its activation.

The unresolved-mutation age is not a precise first-UNKNOWN age: the schema does not persist that transition timestamp.
It includes execution time before ambiguity and does not reset when reconciliation changes `updated_at`.
Normal `RESERVED`/`IN_FLIGHT` work is not recovery backlog; its later transition to `UNKNOWN`/`RECONCILING` makes it eligible.
An unresolved mutation remains visible until recovery actually resolves it.

Active turns describe durable lifecycle, not live containers or occupied execution slots.

Counters reset on restart, may miss abrupt process death, and are not exactly-once durable completion counts.
One logical operation records one attempt and one duration; cleanup's bounded internal retries share that operation and expose `retry_count` on the span.
Later claimed retries count separately.
Nested operation durations overlap and must not be summed into total execution time.
Outcome values are `success`, `domain_outcome`, `failure`, `cancelled`, and `timeout`.
Expected domain results, such as an ignored webhook delivery or a Turn's own reported outcome, are domain outcomes; infrastructure errors remain failures even if their retry was acknowledged successfully.

### Queue Categories

This release observes the following explicit allowlist, not every internal job kind.
Participant retention and collection jobs are outside these pending gauges; use their existing diagnostics when investigating those actions.
The legacy coordinator's categories were removed with it; the [legacy series mapping](#legacy-coordinator-series) names their replacements.

| Category | Source and eligibility | Age origin | Threshold guidance |
| --- | --- | --- | --- |
| `execution` | Due `AVAILABLE` execution jobs with remaining attempts, a retained Participant, an automation-controlled `ACTIVE` or `CREATING` Session, and a matching queued/starting unowned Turn and control revision. | `available_at` | Configured concurrency, turn timeout, and representative queue length; capacity does not remove pending work. |
| `runtime_cleanup` | Due `AVAILABLE` registered stop jobs for the matching inactive interrupted/reconciling Turn epoch with unsettled recovery. | `available_at` | Stop timeout, cleanup retries, and recovery polling. |
| `mutation_recovery` | Due `AVAILABLE` registered reconciliation jobs for the matching inactive interrupted/reconciling Turn epoch with unsettled recovery, a recorded runtime stop, and successful stop job. | `available_at` | External-read timeout and recovery retry configuration, accounting for time previously spent awaiting cleanup. |
| `webhooks` | Due `PENDING` deliveries with remaining attempts. | `retry_at`, falling back to `received_at` | Ingress volume, processing time, and retry backoff. |
| `coordinator_results` | Due `AVAILABLE` result-ready jobs of the configurable coordinator's result route with remaining attempts: published Turn results awaiting their consumption. | `available_at` | Result consumption polling and its 30-second retry delay after a released consumption. |
| `coordinator_effects` | Due, unclaimed `PENDING` coordinator effects that the effect worker would run now: the next effect of its Work Item's queue, never one queued behind a `PENDING` effect or behind a `FAILED` effect that blocks its active Attempt, and never a Turn stop while the Turn's submission is claimed. | `not_before`, falling back to `queued_at` | Effect worker polling, GitHub latency, and effect retry backoff, which doubles from one minute. |

Claimed rows are excluded even after lease expiry until existing recovery reclaims them; telemetry never reclaims leases.
Availability-age timestamps do not persist when a separate domain prerequisite became eligible, so ages can include time spent behind that prerequisite.
Counts and ages use one database snapshot and one statement timestamp, with negative ages clamped to zero.
Successful snapshots emit stable zero-valued categories; failed snapshots emit no durable gauges.
The aggregate query is tested with 20,000 retained rows in each of the job, mutation, and webhook-delivery history tables and 20,000 closed coordinator Work Items with their Attempts, activations, and effects, without a new index; production growth remains subject to the observation deadline.

### Legacy coordinator series

The configurable coordinator replaced the legacy coordinator without backward compatibility, so dashboards and alerts built on the legacy series need these replacements.

| Removed series, operation, or category | Replacement | Notes |
| --- | --- | --- |
| `omnigrex.workflow.count` | `omnigrex.coordinator.attempts` | Counts the latest Attempt of each Work Item by `state`; a Human Handoff is `HUMAN_HANDOFF`. |
| `omnigrex.agent_turn.budget_handoffs` | `omnigrex.coordinator.handoffs` | Filter `cause="STEP_BUDGET_EXHAUSTED"`; the counter also counts every other Human Handoff cause. |
| `agent_turn.prepare` | `coordinator.submit_turn` | The coordinator submits a Turn request; the platform prepares the Turn at launch within `agent_turn.execute`. |
| `agent_turn.reconcile_outcome` | `coordinator.consume_result` | The coordinator settles a Turn's outcome when it consumes the Turn's result. |
| `preparation` | `coordinator_effects` | A Turn submission is a `submit_turn` effect of the Work Item's queue. |
| `historical_events` | none | Webhook deliveries are processed directly from the inbox; their backlog is the `webhooks` category. |
| `corroboration` | none | The configurable coordinator corroborates nothing in the background. |
| `label_provisioning` | none | The coordinator provisions no labels in the background; the projection of a Work Item on its Issue is a retried job that logs its exhaustion. |

Every instrument now exports its declared unit; earlier releases exported none.
A backend that adds unit suffixes when it translates OTLP into Prometheus-style names, as the Prometheus and Mimir OTLP receivers do by default, renames these series, including their `_bucket`, `_sum`, and `_count` series:

| Earlier exported name | Exported name with its unit |
| --- | --- |
| `omnigrex_operation_duration` | `omnigrex_operation_duration_seconds` |
| `omnigrex_work_oldest_pending_age` | `omnigrex_work_oldest_pending_age_seconds` |
| `omnigrex_mutation_oldest_unresolved_age` | `omnigrex_mutation_oldest_unresolved_age_seconds` |
| `omnigrex_agent_turn_prompt_duration` | `omnigrex_agent_turn_prompt_duration_seconds` |
| `omnigrex_tool_duration` | `omnigrex_tool_duration_seconds` |
| `omnigrex_storage_allocated` | `omnigrex_storage_allocated_bytes` |
| `omnigrex_storage_filesystem_capacity` | `omnigrex_storage_filesystem_capacity_bytes` |
| `omnigrex_storage_filesystem_used` | `omnigrex_storage_filesystem_used_bytes` |
| `omnigrex_storage_filesystem_free` | `omnigrex_storage_filesystem_free_bytes` |
| `omnigrex_storage_filesystem_available` | `omnigrex_storage_filesystem_available_bytes` |

Annotation units such as `{turn}` or `{inode}`, and the unit `1` of the `omnigrex.agent_turn.budget_utilization` histogram, add no suffix, so the other series keep their names; counters keep their `_total` suffix.

### Series Budget

Histogram finite boundaries in seconds are `0.1, 0.5, 1, 5, 15, 60, 300, 900, 3600, 7200`.
For one resource identity and classic histogram translation:

| Component | Maximum series |
| --- | ---: |
| 9 operations × 5 outcomes | 45 |
| 9 histograms × (10 finite buckets + infinity bucket + sum + count) | 117 |
| 6 pending categories × count and age | 12 |
| Active turns and two unresolved-mutation gauges | 3 |
| 4 Attempt states | 4 |
| 15 Human Handoff causes × 6 roles | 90 |
| Observation failures | 1 |
| **Application subtotal** | **272** |

The calculation includes all possible outcome combinations even though attempt series appear only after observation.
Durable categories and the observation-failure counter emit zeros when healthy and empty.
This baseline originally targeted 200 series including backend metadata, with 120 series before the configurable coordinator's series; the [step-budget extension](#extended-series-budget) defines the current combined target.
Inspect actual translation, histogram format, and metadata before accepting deployment.
Resource-label changes, including build versions, can temporarily retain multiple sets of series across upgrades.
The 60-second interval reduces sample volume, not cardinality.

## Deployment Handoff

Status: application configuration and tests are local; backend configuration and live acceptance remain pending.
Use an authorized deployment agent to perform and record the following work outside this repository.

1. Preserve stdout JSON fields through the existing Docker log collection path.
   Configure log-to-trace linking using `trace_id` and trace-to-log lookup scoped to the orchestrator and exact trace ID.
   Confirm no second log-ingestion route and no high-cardinality stream labels.
2. Discover actual exported names, units, resource labels, histogram translation, and metadata.
   Create one application health dashboard with active turns, Attempts by state, Human Handoffs by cause and Role, queue count/age, unresolved mutation count/age, operation outcome rates/increases, duration distributions, and domain-ID log/trace links.
   Keep infrastructure panels in the existing infrastructure dashboards.
3. Configure three alerts with deployment-specific thresholds and sustained observation windows.
   Alert on eligible pending age beyond the category's waiting threshold, unresolved mutations beyond the recovery window adjusted for the conservative age definition, and repeated launch/cleanup/reconciliation failures.
   Unrelated operation successes must not suppress queue alerts.
   Include `failure` and relevant `timeout` outcomes, not ordinary `domain_outcome` or one expected retry.
4. Treat missing durable gauges as unavailable observations, never zero backlog or successful recovery.
   A positive increase in `omnigrex.observation.failures` distinguishes exported database-observation failures from total application/export/collector outage.
   Use continuously emitted expected gauges and existing infrastructure health signals to detect total absence after an interval allowing collection and ingestion delay.
   Configure explicit unknown/no-data handling for each application alert; never silently resolve an existing alert because collection stopped.
   Set notification destinations only with deployment authorization.
5. Run one operator-approved real Agent Turn plus a failure/retry example.
   Confirm build/resource identity, parent relationships, detached mutation lifetime, domain-ID searches across independent traces, bidirectional navigation, dashboard values, and alert behavior.
   Verify idle and busy ingestion, actual added series, and upgrade churn, allowing for reporting delay rather than using month-to-date cost as an immediate signal.

Record dashboard and alert identifiers, thresholds and their rationale, observed series/ingestion, tested workloads, and any remaining live verification in the deployment's own records.

## Agent Turn step-budget metrics

The orchestrator consumes runtime-neutral Agent Events from the existing live Pi RPC path through the same optional OpenTelemetry provider.
Pi contains no exporter or telemetry credentials.
The owned budget module remains the only iteration counter; failed/cancelled requests and the reserved summary iteration retain the [step-budget accounting semantics](../reference/agent-step-budgets.md).

| Instrument | Kind / unit | Dimensions | Meaning |
| --- | --- | --- | --- |
| `omnigrex.agent_turn.step_limit` | Histogram / `{iteration}` | `role` | Effective finite ceiling, once per observed prompt ending; never a label. |
| `omnigrex.agent_turn.model_iterations` | Histogram / `{iteration}` | `role`, `budget_mode`, `completeness` | Admitted iterations including summary; partial counts are lower bounds. |
| `omnigrex.agent_turn.budget_utilization` | Histogram / `1` | Same | Per-Turn consumed/limit ratio, finite budgets only. |
| `omnigrex.agent_turn.budget_observations` | Counter / `{turn}` | Same plus `termination` | Usage coverage and runtime ending, including unknown usage. |
| `omnigrex.agent_turn.budget_summary` | Counter / `{turn}` | `role` | Summary-only entry, independent of completion verdict. |

Role is `DEVELOPER`, `REVIEWER`, `PLANNER`, `DISPATCHER`, or `unknown`, never a Profile name.
Budget mode is `finite`, `unlimited`, or `unknown`; completeness is `complete`, `partial`, or `unknown`.
Unknown usage produces a coverage counter but no synthetic zero usage or ratio; known finite configuration can still produce a ceiling value.
Unlimited budgets expose actual usage without a fabricated ceiling or utilization.
Termination is `completed`, `failed`, `cancelled` (including caller deadline), `transport`, or `unknown`; this is the runtime prompt ending, not the Work Item verdict.
Missing final observation leaves a partial lower bound even when the last known value is zero.
An orchestrator crash can prevent even the coverage counter: compare with durable active Turns and diagnostics, not an assumed complete usage ledger.

Usage/limit histogram boundaries are `1, 2, 5, 10, 20, 50, 100, 200, 500, 1000` iterations.
Utilization boundaries are `0.1, 0.25, 0.5, 0.75, 0.9, 1`.
The utilization histogram aggregates equally weighted per-Turn ratios; sum/count is mean per-Turn utilization, not total consumed divided by total allowance.
Filter `completeness=complete` for exact usage distributions and inspect partial distributions separately.
High complete utilization and rising summary entry indicate pressure; ordinary low-utilization early completion does not imply a constraining ceiling.
Compare summary entry and correlated settlement logs before increasing ceilings; rising `transport`/`failed` endings call for a different investigation.
Use correlated logs for individual configuration values and Turn/Session/Participant identities.
No raw provider/tool content, arbitrary metadata, credentials, summaries, Profile names, repository names, or domain IDs are metric attributes.

### Delivery and retention

Delivery is best-effort live observation, not durable or exactly-once accounting.
The adapter validates the existing six-field schema (1024-byte data bound, closed fields, safe integer ranges and monotonic lifecycle); the full control-frame bound remains 1 MiB.
Critical completion/exhaustion evidence remains independent in the adapter's outcome snapshot and existing settlement evidence.
A separate one-slot coalescing observation queue cannot displace critical events; consumers may lose intermediate observations without changing enforcement.
The orchestrator uses the final critical snapshot to recover missed summary pressure and usage.
Each per-prompt consumer retains only two flags, deduplicates summary and final usage within that lifetime, and records SDK aggregates without network export waits.
Disabled or failing export does not change settlement or enforcement.
Ordinary downstream event-sink failures retain their existing behavior; the metric consumer introduces no exporter into that critical path.
History Replay emits separate `history_*` events, never live budget observations; it neither reconstructs the counter nor duplicates metrics.
No observations are appended to Pi Session history, avoiding per-iteration persistence and additional retained volume.
Future observation kinds can use the same transport-to-neutral-event boundary and orchestrator consumers without another service.
Abrupt orchestrator death, exporter failure, and uncertain settlement acknowledgement can lose samples, including summary counts.

### Extended series budget

The 272-series subtotal is the non-budget baseline; it was 120 series before the configurable coordinator's series, 237 before the `github_merge` Stage's two Human Handoff causes, 247 before the `DISPATCHER` role, and 260 before the `repository_publish` Stage's two Human Handoff causes.
This extension adds at most 595 classic series per resource: 175 coverage categories (5 Role categories × 7 mode/completeness combinations × 5 terminations), 260 usage series (20 combinations × 13), 65 finite-ceiling series (5 × 13), 90 ratio series (10 × 9), and 5 summary counters.
The seven coverage combinations are finite/unlimited with complete/partial/unknown usage, plus unknown mode and unknown usage.
The step-budget subtotal is **867** (272 + 595); the 750-series target replaced the earlier 200-series target and was itself replaced by the 2050 target and then the 2150 target below.
The [prompt/tool/storage extension](#revised-bounded-series-budget) defines the current combined target.
Termination is deliberately excluded from histogram dimensions; compare ending-category counts and correlated logs rather than individually joining aggregate histogram samples.
Resource identity churn still multiplies retained backend series.

## Prompt, tool, and storage observations

These extend the existing exporter; recording is synchronous SDK aggregation, independent of trace sampling and without network waits in prompt processing, lease handling, settlement, or cleanup.
No Pi exporter, credentials, public scrape endpoint, OTel log route, or new service identity is added.
Like budget observations, these are best-effort samples, not durable accounting; process death and failed export lose observations without recovery or replay-derived metrics.

### Prompt boundary and provenance

`omnigrex.agent_turn.prompt_duration` is a histogram in seconds with the operation duration buckets.
It surrounds only the existing `Prompt` call: submission through the returned terminal outcome includes model work, tools, compaction, and internal waits, but excludes launch and subsequent finalization/cleanup.
Its only dimension is `boundary`: `runtime_terminal` when a terminal outcome is returned without a transport/caller error, otherwise `caller_return`.
A cancellation/error return does **not** establish when guest execution stopped.
This does not change durable `started_at` or `agent_turn.execute`, which still measures the acquired execution attempt including launch, cleanup, and finalization.
These nested/overlapping durations are not additive.

Execution traces and correlated completion logs include the Turn's original Profile source commit and retained source SHA-256, exact Participant Runtime Profile name/version/content hash/image, Role, Stage, and purpose.
The original source hash is **not** recalculated from decoded snapshot JSON.
Pi preparation adds `configured_model` and `configured_thinking`; successful existing model validation adds `effective_model` and allowlisted `effective_thinking` without an extra runtime request.
Prompt processing also records the retained configured step-budget value when available, not as a metric label.
Runtime launch adds backend family, configured memory bytes and PID limit; these are configuration, not observed usage or proof of enforced effective resources.
There is no instruction-read manifest, payload inspection, historical instruction authority, or hash of credential-bearing launch configuration.
These allowlisted fields and identities belong only in correlated traces/logs, never metric or Loki stream labels.
The existing typed failure diagnostics from decision 0046 remain unchanged.

### Shared tool producer contract

| Instrument | Kind / unit | Dimensions |
| --- | --- | --- |
| `omnigrex.tool.calls` | Counter / `{call}` | `layer`, `tool`, `outcome` |
| `omnigrex.tool.duration` | Histogram / seconds | `layer`, `tool` |

`telemetry.RecordTool(ctx, layer, name, outcome, duration)` records **one observed ending**, not a start/end pair or exactly-once call ledger.
`duration` is an optional `*time.Duration`; nil or negative omits the duration sample, never substitutes zero.
Observed interrupted calls can contribute cancelled/timeout counts with missing duration; do not fabricate success for calls without terminal evidence.
The producer owns event validation and when it has enough evidence to record; there are no per-call pairing maps or recovery of missed events.
Outcomes use the existing five bounded operation values.
Duration uses the existing ten finite operation buckets and omits outcome to avoid the histogram cross-product.

Layers are `mcp_server` (orchestrator admitted execution including gate waits and durable finalization), `mcp_client` (runtime-observed client waiting), and `native` (runtime native tools).
They are independent populations: server execution may outlive client waiting, and neither counts nor durations should be summed/merged across layers as one population.
Server recording reuses `mcp.tool.execute` completion without changing admission, authorization, validation, cancellation, detached mutation lifetime, or finalization; pre-admission rejections remain excluded.
Existing aggregate operation instruments remain intact.
`KnownMCPToolName(name)` checks the fixed 24-name MCP vocabulary, tested against the authorized catalog; native names are only `read`, `edit`, `write`, `bash`, `grep`, `find`, `ls`.
Unknown external/model-supplied names, layers, or outcomes are discarded, not normalized into new series.
The [live runtime producers](#live-runtime-producers) supply client/native events through the existing live boundary.

### Mounted-storage sampling and runtime seam

| Instrument | Kind / unit | Dimensions | Meaning |
| --- | --- | --- | --- |
| `omnigrex.storage.observations` | Counter / `{observation}` | `resource`, `status` | Observed collection attempts, not a completeness ledger. |
| `omnigrex.storage.allocated` | Histogram / bytes | `resource`, `status` | Allocated directory blocks observed, including directory metadata; complete/partial samples only. |
| `omnigrex.storage.filesystem.capacity` | Histogram / bytes | None | Backing filesystem block capacity samples. |
| `omnigrex.storage.filesystem.used` | Histogram / bytes | None | Observed filesystem block consumption from the live runtime; not directory allocation. |
| `omnigrex.storage.filesystem.free` | Histogram / bytes | None | Free blocks, including reserved blocks. |
| `omnigrex.storage.filesystem.available` | Histogram / bytes | None | Blocks available to an unprivileged caller. |
| `omnigrex.storage.filesystem.inodes` | Histogram / `{inode}` | None | Backing filesystem inode capacity samples. |
| `omnigrex.storage.filesystem.free_inodes` | Histogram / `{inode}` | None | Free inode samples. |

Storage histogram finite boundaries are `0, 1048576, 16777216, 268435456, 1073741824, 17179869184, 274877906944, 1099511627776`.
These broad shared buckets bound cost, not precise capacity quantiles; sum/count gives the mean sampled value, **not a current fleet total**.
Directory allocation and filesystem block use differ, especially for open-but-unlinked files.
Filesystem capacity is shared, not exclusive Participant capacity or a quota; never sum capacity samples across Participants or polls.

The background cache monitor initially retains its five-minute configured cadence.
Discovery unions configured workspace, runtime-state and mise backing roots, including idle retained Participant directories without starting an environment or invoking cleanup/inventory APIs.
Each backing root is discovered independently: a failed root records its resource categories as `unavailable` without discarding IDs from healthy roots or preventing later roots from being discovered.
Enumeration errors and non-`ENOENT` child-lookup failures also make discovery incomplete, while retaining IDs already discovered successfully; a readable but non-searchable root must not appear empty.
Absence-based pruning of retained scans and cache-warning state requires complete discovery; incomplete discovery does not establish that an undiscovered Participant was removed.
For both supplied Docker and Microsandbox mappings, exact `assignment-<Participant UUID>` directories map to `workspace`, `runtime-state`, `mise`, and `tool-data` under those roots.
The four persistent categories are `workspace`, `state`, `mise`, and `tool-data`; the latter includes assignment caches **and** Turn scratch, while mise covers the whole mounted installation tree.
No default path or Docker-daemon host path is used and no Participant is rebound.
Backend capacity is sampled from safely opened descriptors, once per device per poll, without Participant/category labels; independent polls and instances can still repeat samples.
A failed statfs omits capacity samples; it does not become zero free space.

The scanner reuses metadata-only descriptor-relative no-follow traversal, ownership/device checks, bounded depth/hardlink tracking, 500,000-entry steps, 30-second per-Participant budgets, and at most four retained mounted-tree scans in addition to the independent four cache-warning scans.
Discovery retains the existing 2,000-Participant rotating poll budget.
It never reads file contents or exports filenames, repairs permissions, pauses agents, captures workspaces, reclaims leases, or performs retention/eviction.
Filesystem syscalls cannot be preempted by context cancellation; observations remain off the Agent Turn critical path.
Existing retained tool-cache threshold/suppression semantics and scratch/retention cleanup remain independent and unchanged.

Statuses are `complete`, `partial`, `missing`, or `unavailable` (including inaccessible/unsafe roots and exhausted concurrent-scan capacity).
A completed empty tree contributes an actual allocation sample (directory metadata may use blocks); missing/unavailable observations contribute **no usage sample**.
Partial samples are cumulative progress from a resumable traversal and can overlap across polls; do not sum them.
Completed concurrent traversals are neither atomic snapshots nor necessarily lower bounds at completion; replacement invalidates retained scan state on the next root check.
There is no exact fleet-total, collection-percentage, per-Turn peak/growth, retained measurement ledger, or measurement recovery protocol.
There is no per-owner observation-age gauge: the status counter indicates sampled collections but cannot establish freshness of every retained Participant; collection/export absence must remain unknown.

The runtime companion may call `RecordStorage(ctx, resource, status, allocated)` for fixed `tmp` and `run-pi-agent` categories only; host scans never measure those temporary mounts.
Nil allocation is required when unavailable/missing; only observed complete/partial values may be supplied, including actual zero.
`RecordFilesystem` accepts optional nonnegative finite numeric samples, independently omitting unavailable values; producers must avoid duplicate shared-capacity samples within one collection.
The live runtime producer uses small typed neutral observations, not a universal telemetry abstraction.
VM-root space including `/var/tmp`, host-only Workspace Captures/native log archives, and whole-host monitoring are excluded.

### Revised bounded series budget

The existing 867 application series remain compatible.
This extension adds at most **1274** classic series: 57 authorized layer/tool pairs (at most 25 MCP tools on the `mcp_server` and `mcp_client` layers, of which the current vocabulary has 25, `complete_stage`, `create_work_item`, `get_plan`, and `list_work_items` included, and 7 native tools) × (5 counters + 13 histogram series) = 1026; two prompt boundaries × 13 = 26; six resources × four statuses = 24; six resources × two usable statuses × 11 allocation histogram series = 132; six filesystem histograms × 11 = 66 (including the live runtime used-byte extension).
The combined application ceiling is **2141** (867 + 1274), with the reviewed **2150 total target** of [decision 0103](../decisions/0103-count-the-dispatcher-role-in-a-2150-series-target.md) allowing 9 backend metadata series, as its amendments for `get_plan`, `list_work_items`, and the `repository_publish` Stage record; it replaced the 2050 target, which replaced the preceding 750 target.
The current vocabulary of 25 MCP tools makes the enumerated total 2141 (867 + 1274), the ceiling.
Executable tests enumerate all combinations and exercise SDK view/filter retention; arbitrary labels remain disallowed.
Resource identity churn and backend translation can multiply retained series and must be inspected during deployment.

Deployment dashboards and authorized live verification remain #185, after runtime producer qualification in #184.
Inspect actual units/names/buckets/metadata, distinguish layers and partial/missing storage, and verify stdout log/trace navigation without adding labels or another logging route.
Local code tests and any existing received signals do not establish live backend acceptance, dashboard correctness, or notification activation.

### Live runtime producers

The owned Pi runner preserves each observed `tool_execution_end` as bounded native/client evidence in the existing activity Agent Event.
The orchestrator's per-prompt observer calls the shared tool recorder; no start/end pairing, deduplication, new open spans, or trace-header propagation is introduced.
Native tools are the seven fixed names above; registered `omnigrex_` MCP wrappers map to the same fixed MCP vocabulary with `layer=mcp_client`.
Unknown names or missing/non-boolean final error flags omit the observation.
Pi's final `isError` maps only to `success` or `failure`, not an inferred cancellation, validation, or transport cause.
Bounded call IDs (ASCII alphanumeric, underscore or hyphen, at most 128 bytes) are diagnostic metadata only, never metric attributes.
Duplicate endings can count twice, unmatched endings count independently, and missing endings count nothing; none require a recovery ledger.
Each prompt has its own consumer and queues; History Replay does not emit live tool/storage observations.

The inspected pinned Pi 1.4.0 SDK supplies optional monotonic `durationMs` around `tool.execute()`.
This excludes preflight/validation, waiting before execute, post-hooks, and transport delivery.
Only finite numeric values from zero through 86,400,000 ms are accepted, independently of the final error flag.
Missing, null, negative, oversized or malformed timing omits the duration sample, never supplies a zero or uses `AgentEvent.ObservedAt` as execution timing.
Older 1.0.4 images lack native durations, and older projections may omit them even with a newer package; exact retained resources, not package version alone, determine coverage.
Native/client measurements and admitted MCP server measurements are separate populations and must not be summed; detached server work can outlive client waiting.

One asynchronous sampler calls Node's `statfs` for `/tmp` and `/run/pi-agent` sequentially, at startup and approximately every 60 seconds while the owned RPC process lives.
At most one collection is outstanding; a slow or hung syscall skips subsequent collections without blocking JavaScript input/cancellation or launching helper processes.
It never enumerates paths or reads credential bodies and never runs monitoring through prompt RPC commands or backend exec APIs.
A small optional frame is skipped under stdout backpressure; a separate one-slot coalescing adapter queue cannot displace critical events or the independent budget queue/snapshot.
Malformed optional data is dropped, and unavailable fields remain absent.
No terminal sample, acknowledgement, restart recovery, or measurement-driven settlement is required.
Filesystem sink delivery is independently single-flight across the connection lifetime, not just its queue or one prompt.
The adapter never waits for a filesystem sink callback or treats its rejection as backpressure; later optional samples are dropped while that callback is outstanding.
Prompt exit cancels the delivery context without joining the callback, so a sink ignoring cancellation can retain at most one optional callback per connection, even across later prompts or connection close.
Sinks must support concurrent optional/critical callbacks and preserve the event's original correlation; a late optional callback must not be relabeled as another Turn.
The orchestrator skips filesystem recording/forwarding when its delivery context is already cancelled.
Critical and budget events still use their original serial emitter and rejection/deadline semantics; ordinary critical framing/backpressure remains unchanged.

Temporary samples record fixed `tmp`/`run-pi-agent` collection statuses through `RecordStorage`, **without** directory allocation values.
Filesystem histograms receive actual block capacity, used (`blocks - bfree`), free, available, inode capacity and free inode values, where supported.
`omnigrex.storage.filesystem.used` is an additional byte histogram with the same storage buckets and no dimensions, adding 11 classic series, which the revised bounded series budget above includes.
Like the prerequisite's capacity histograms, these distributions have no mount/Participant labels and cannot be interpreted as current per-mount gauges or added across collections.
The two temporary mounts are separate filesystems in the owned Docker and Microsandbox contracts; the runtime never samples host backing directories or configured mount sizes as substitutes.
Open-but-unlinked allocations remain visible in filesystem usage even though directory listings would miss them.
Unsupported statistics are unavailable, not zero; failed collection contributes no filesystem sample.

`AgentEvent.ObservedAt` is transport arrival time for diagnostics; exported histogram points follow SDK collection timestamps.
There is no retained last-value gauge to leave looking current after process termination.
Treat collection/export silence as unavailable coverage after allowing for the sampling/export cadence and ingestion delay, not as zero use/free space.
No inactive environment is launched to collect temporary statistics, and no Session capability or immutable image/resource binding is changed to obtain coverage.
Token/provider usage, first-token timing, VM-root `/var/tmp`, per-file measurement, and live deployment acceptance remain excluded.

The selected production bundle is Pi 1.10.0; retained Participants continue using their original exact images and resource inventories.
Using the new selection requires coordinated provisioning of the new Pi and matching repository images, not merely an orchestrator restart.
The existing compaction/timestamp, subscription-auth, step-budget, and event-projection boundaries remain in place.
See [runtime qualification](../contributors/runtime-qualification.md#source-upgrade-and-production-selection) and [operator upgrades](../operators/upgrades.md).
