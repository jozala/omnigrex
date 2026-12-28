# Architecture overview

[Contributor guide](README.md) · [Domain language](../../CONTEXT.md)

Omnigrex separates durable Workflow coordination from runtime-specific agent execution.
PostgreSQL holds the Work Items with their conversations, and the operational ledger, jobs, identities, and mutation/recovery state.
GitHub is the Code Host with the repositories and pull requests, and mirrors a Work Item on its Linked Issue, if it has one.
People use Omnigrex on GitHub and in its own UI.

```text
GitHub webhooks -> durable intake -> Workflow coordination -> Agent Turn
      ^                                      |                  |
      |                                      v                  v
GitHub Apps <- trusted MCP capabilities <- scoped gateway <- Pi runtime
                                             |
                              Docker or Microsandbox backend

Browser -> authentication proxy -> UI listener -> Workflow coordination
```

The orchestrator has three HTTP listeners: one for webhooks and health, one for the agents' MCP gateway, and one for the UI and its API, which is off by default.
The authentication proxy is not part of Omnigrex: it signs people in and names them in headers, which Omnigrex believes ([decision 0111](../decisions/0111-serve-the-ui-behind-an-authentication-proxy.md)).

## Main boundaries

| Area | Responsibility |
| --- | --- |
| `cmd/omnigrex/` | Process composition, lifecycle, and operational commands |
| `internal/store/` | PostgreSQL ledger, jobs, leases, and forward-only migrations from one clean baseline; the PostgreSQL bindings of the execution platform ports, whose tables are keyed by an opaque owner (owner kind and owner id) rather than by Workflow |
| `internal/ui/` | The UI's listener: who makes a request, the protection against other origins, the REST API over the coordinator with its event stream, and the embedded application |
| `api/openapi.yaml` | The contract of that API, from which the client of the application is generated |
| `ui/` | The React application, whose build the images embed in the binary: `src/overview/` is the overview, `src/inbox/` the inbox, `src/workItem/` the page of a Work Item, `src/starting/` the forms that create, edit, start, and mirror one, `src/usage/` what the agents used, `src/live/` the event stream and the reads that follow it, and `src/Markdown.tsx` the one place that renders Markdown |
| `internal/github/` | Apps, webhook intake behind a coordinator port, reads, and external mutations |
| `internal/coordinator/` | The Workflow coordinator core: Workflow Definitions (`definition`), the neutral provider contracts (`integration`), the Work Item repositories (`repository`, bound to PostgreSQL in `internal/store`), the `complete_stage` capability (`completestage`), the `create_work_item` capability (`createworkitem`), the `get_plan` capability (`getplan`), the `list_work_items` capability (`listworkitems`), binding, Turn requests, and result consumption; it imports no provider package |
| `internal/provider/github/` | The GitHub provider behind the core's contracts: intake and trigger decoding, the `github_*` Definition kinds, actions and state projection, `github_checks`, `github_merge`, and `repository_publish` evaluation, outcome evidence, Work Item and Change Proposal reads, the collaboration channel, Turn preparation and prompt content, and the agents' MCP tools (`Capabilities`), scopes, ports, and recovery |
| `internal/turnexecution/` | Technical Agent Turn execution: idempotent Turn requests and cancellation, launch, prompt, Session coordination, stop and cleanup, technical result publication and delivery, and startup and periodic fencing of expired or unauthorized Runtime Processes, and reconciliation of the unknown mutations of fenced executions behind neutral ports; `internal/turnexecution/memory` is the neutral memory binding used by tests |
| `internal/runtime/` | Runtime Profiles, neutral Session coordination (`session`), checked per-launch inputs (`turnlaunch`), the Pi adapter, and backend contracts/implementations |
| `internal/mcp/` | Generic MCP gateway: transport, authentication, explicit grant enforcement, per-Session mutation serialization, the neutral mutation ledger port, admission and drain, the per-tool hook contract, and the mutation reconciliation hook through which each capability resolves its own unknown mutations |
| `internal/mcp/github/`, `internal/mcp/clarification/` | Reusable capability groups: GitHub provider operations, and Work Item clarification over `internal/collaboration`; `internal/mcp/memoryledger` is the neutral memory ledger binding |
| `internal/workspace/` | Repository preparation, captures, and publication |
| `agent/pi/` | Owned non-root runner, configuration/resource boundary, and fixtures |
| `.omnigrex/team/` | Repository Agent Profiles for Omnigrex dogfooding |

Durable Agent Participants own their Agent Sessions and immutable Runtime Profiles.
An Execution Backend creates disposable environments; it does not own the business Workflow or durable conversation identity.
Repository code runs without GitHub credentials and reaches business capabilities through authenticated, scoped MCP.

## The UI and its event stream

`ui/` is a React application that only talks to the REST API, whose contract `api/openapi.yaml` comes first: the client of the application is generated from it, and the scenarios hold what `internal/ui` answers against it.
The binary embeds the built application, and one listener serves both ([decision 0111](../decisions/0111-serve-the-ui-behind-an-authentication-proxy.md)).
`internal/ui` holds no rules of its own: it takes the person from the headers, refuses writes of other origins, and calls the coordinator, which decides.

A page learns what changed from one event stream, and then reads it again from the API:

```text
write to a Work Item -> repository.Announcing --+
claim of a queued Turn -> Coordinator.BindTurn -+
                                                +-> Coordinator.Listen -> GET /api/events -> page -> GET /api/...
Agent Events of a running Turn -----------------+
```

The stream names the Work Items that changed, and says for each running Turn its Stage, its last tool, and its steps.
It carries no text of a Work Item, and nothing in it is stored: a page that lost it connects again and reads everything anew.
So a page works without the stream, too, but does not update by itself.
The API tells what the active Stage of a running Work Item waits for (`stage_waits`): checks of the Code Host, or a free agent, while the Stage's Turn request is queued on the execution platform (`TurnRequests.Queued`).
The Stage in the Attempt's Definition tells whether it waits for checks (`Stage.WaitsForChecks`): a `github_checks` Stage does, and a `repository_publish` Stage with `merge`, for as long as it is active, while a `github_merge` Stage and a `repository_publish` Stage without `merge` do not.
An agent that takes a queued Turn writes nothing to the Work Item, so `Coordinator.BindTurn` tells the stream of it, before the Runtime Process is launched.
[Live updates](../reference/omnigrex-ui.md#live-updates) has the times and limits, and `ui/src/live/` the application's side.

## Execution platform and Workflow coordination

The Workflow coordinator decides which Agent Turn should run, interprets its outcome, charges budgets, and chooses continuation.
The core reaches GitHub only through the neutral contracts of `internal/coordinator/integration`, which the GitHub provider implements, and keeps the provider's references and state, such as a Work Item's Change Proposal reference, opaque ([decision 0087](../decisions/0087-keep-the-coordinator-core-behind-a-neutral-provider-boundary.md)).
A Work Item is Omnigrex's own record: a random UUID, a number from one installation-wide sequence that its reference `W-<n>` renders, one repository, and its title and description as revisions, the first of which intake writes from the Issue with whoever opened it as the author ([decision 0106](../decisions/0106-own-work-items-in-omnigrex.md)).
What each finished model call of its Turns used is kept beside it and added up when somebody reads it ([decision 0112](../decisions/0112-store-model-usage-per-turn.md)).
Every later edit of the Issue or in Omnigrex, and every description that a Workflow action writes, appends a revision with who wrote it.
Its conversation is one ordered list of entries in `work_item_conversation`, which the prompts, the context of a resumed Turn, `get_work_item`, `list_conversation`, and `list_reviews` read instead of GitHub ([decision 0107](../decisions/0107-store-the-work-item-conversation.md)).
Intake writes the Issue's existing comments with the Work Item, webhooks add, edit, and delete the entries of comments, the save of the aggregate that records a declaration or a Human Handoff adds their entries, and a question round, an answer, an outcome, a Stage output, and a Human Handoff reference their record instead of copying its text.
An entry has one identity, its comment or its kind and operation, so a redelivered or reordered webhook changes nothing that a newer one wrote.
A comment by an Omnigrex App with the Work Item's marker is never ingested, so whatever posts such a comment records its entry itself (`recordPosted`, `recordRefusal`).
Every write to a Work Item goes through the ports of `internal/coordinator/repository`, and `repository.Announcing` tells each one after its commit, whoever made it; a new method of a port joins it or the list of silent ones in `TestEveryWriteIsAnnounced` ([decision 0111](../decisions/0111-serve-the-ui-behind-an-authentication-proxy.md)).
`Coordinator.Listen` gives the event stream of the UI these changes, the claims of queued Turns, and what the agent of each running Turn does, which the coordinator keeps in memory from the Turn's Agent Events until its execution or its activation ends.
Mirroring to the Linked Issue is a worker of its own beside the effect worker (`Coordinator.Mirror`), so a failure of the Code Host never holds up a Workflow.
Its lanes are in `coordinator_mirroring`, apart from the aggregate, and fail and are retried apart from each other: one posts the entries of the conversation on the Linked Issue in their order, one creates the Issue and writes the title, description, and state, and one posts the Reviews that people give in Omnigrex on the pull request.
A Work Item has the lane of the Reviews from its creation, because it needs no Linked Issue, and the other two once it has a Linked Issue or gets one.
The kind and the origin of an entry alone decide whether it is posted, and by which lane (`laneOf`), so a new source of entries needs no code for mirroring.
The title, description, and state are written as they are now and not as a queue of changes; the aggregate holds which revision the Issue has and since when (`repository.Mirror`), by which an edit on the Issue is told from Omnigrex's own write and from an older one.
It also holds whether a closing or reopening in Omnigrex waits to be seen on the Issue (`Mirror.StateWaits`); until then that act stands, and the poll of a `github_merge` Stage and a binding take an Issue that waits for its reopening as open (`WorkItem.Reopening`).
While GitHub collaboration is off (`Config.CollaborationOff`), `issueOf` answers that no Work Item has a Linked Issue, and the worker hands every lane to an Issue as handled (`Mirroring.Retire`).
What stays of a closing or reopening from that time is only that the two differ (`Mirror.LeftApart`), which asks for no write: a poll and a deferred state change nothing by it, and a person's closing or reopening of the Issue, and a label, a command, or `omnigrex:run` on the Issue or the pull request that starts an Attempt (`closedTo`), go by the state that the Issue has then.
Such a start reopens a closed Work Item in a save of its own before the one of the start, because no closed Work Item changes its Workflow.
A comment and a created Issue carry a marker by which a try after a lost response finds them.
What people do in Omnigrex is in `operations.go` (edit, close, reopen, and create or link an Issue) and in `human_actions.go` (messages, resuming, and the actions of a Workflow): both store the change and its entry, and the lanes bring them to the Issue.
Its Linked Issue is a row of its own, `work_item_linked_issues`, unique by Work Item and by Issue; a provider names an event's Issue, or the number that a pushed branch carries, and the core finds the Work Item by it.
A Work Item that a Workflow creates, by `work_item_create` or `create_work_item`, is stored in one write with its entries in both conversations and, for a Started Work Item, its link and first Attempt (`created.go`); its Issue is mirrored like any other.
Production composes the Workflow coordinator in `internal/coordinator`.
It receives normalized webhook events from the webhook Processor, binds an Issue to a repository Workflow by the label `omnigrex:workflow:<name>`, or starts one directly on the Work Item that a Dispatcher's `create_work_item` creates, starts an Attempt on the Workflow's Definition snapshot, requests the Turn of the Stage that `workflow.started` activates, records the outcome that the Turn declares through `complete_stage`, and labels the Issue with the Definition's `completed` indicator, if it declares one, when the Attempt completes.
Ending an activation, emitting the events of its outcome's `omnigrex_event` actions, creating the activations they trigger, and queuing its GitHub actions commit in one write of the Work Item aggregate.
The aggregate holds an ordered queue of effects (label, comment, description, and Work Item creation actions, Turn submissions, and Attempt completions), each with a deterministic idempotency key, which run strictly in order with bounded retries.
An outcome with `ends_attempt` completes its Attempt only after its actions took effect, except `merged` of a Workflow that closes after a merge: it ends the Attempt at once, and the Work Item is closed after the actions.
The activation records the declaration's summary and optional Stage output, each with its redacted copy, and for a `plan_published` outcome the plan revision number and the default-branch commit its Turn investigated ([decision 0092](../decisions/0092-build-the-planner-from-generic-stage-primitives.md)).
Its projection job, apart from the queue, has the provider present the latest Attempt level-based through the indicators of the Attempt's own Definition snapshot: the active Stage's `status`, the `waiting_for_input` indicator while an activation of the ACTIVE Attempt waits for a human answer, the `idle` indicator while the ACTIVE Attempt has no activation active or queued and no ending outcome completing it, and the `completed` or `human_handoff` indicator; the GitHub provider shows them as Issue labels and has them presented again when a person removes a label from the Issue.
The binding and the result consumption run the projection and the effects they queue at once, and the effect worker runs due retries.
Each Stage has an activation budget per Attempt, `max_activations_per_attempt`, 1 by default; an event that would activate a Stage past it records its refusal and moves the Attempt to Human Handoff, unless the Stage's `on_limit_exhausted` emits an event, which routes the Stage's first exhaustion in the Attempt to the Stage that subscribes to it instead; a routed human trigger records its occurrence on that event.
Human Handoff is a final Attempt state with an immutable record of its cause: an exhausted limit, an effect that failed for good, an outcome of kind `blocked`, a CI deadline that passed without a `timed_out` outcome, a Change Proposal that changed under a CI gate or a merge Stage, checks that can never be read, a merge Stage that cannot merge (`MERGE_REFUSED`) or whose deadline passed first (`MERGE_TIMED_OUT`), a publish Stage that cannot publish its plan (`PUBLISH_REFUSED`) or whose deadline passed first (`PUBLISH_TIMED_OUT`), or an activation that ended without a declared outcome, classified from the Turn's technical result.
A Turn that ended without an outcome for an infrastructure cause is first retried in its activation, up to the deployment's infrastructure retry limit, as a new Turn request `<request>.r<n>` in the same Participant and Agent Session whose `RetryOf` names the request it retries; the platform continues the retried Turn's mutation lineage, so its admitted mutations replay instead of running twice.
A retry is given the whole batch of human input delivered to the Turns of the requests it retries, along its `RetryOf` chain: the collaboration records the request of every Turn it prepares, and a retry's preparation moves the batch of those Turns to the retry's Turn, idempotently and never with a retired input, so the retry receives the answers of a continuation, a routed steering message, and input admitted before the retried Turn's first preparation.
An effect of an action with `ignore_failure` that fails for good is recorded and blocks nothing.
A failed effect skips the effects queued after it, and the Stage's `on_limit_exhausted` hook and the Workflow's `on_handoff` hook then run once each.
An event that a Started Work Item sends to its Source Work Item, through `to: source` or as the built-in `work_item.closed`, is recorded with its outcome, hook, or closure, and a `deliver_event` effect, which neither a failed effect nor a cancellation skips, records it once on the Source Work Item's latest Attempt in the source's own write, where a `from: started` trigger requests its Stage like any event.
An effect that fails once its Attempt is already in Human Handoff stays recorded and logged but blocks nothing, so the hooks and any later Attempt's effects still run in order.
The Reviewer is a second Participant of the Work Item, works on the Work Item's persisted Change Proposal at the head its triggering event carries, and its `review_approved` or `review_changes_requested` evidence is the Reviews that its own activation recorded of the associated Change Proposal, compared with the head that the coordinator reads from the Code Host ([decision 0109](../decisions/0109-own-reviews-in-omnigrex.md)).
`submit_review` posts the native review with the Reviewer App and records the Review before it reports success; when the record fails or the response is lost, the outcome of the call is unknown, and recovery finds the native review of the Reviewer App, also a dismissed one, and records it before it settles the call.
Every other review reaches the record through its `pull_request_review` webhook, which the collaboration intake handles before the trigger, so a Review that starts a Stage is always recorded.
`Coordinator.SubmitReview` is the core operation for a Review that a person gives in Omnigrex: it records the Review of the commit that the person saw, if that is still the head, and requests the Stage of its verdict in one save of the Work Item; the UI calls it.
The mirroring worker posts that Review as a comment on the pull request, or on the Linked Issue when it judged no Change Proposal; the Reviews of agents and of people on GitHub are on the pull request already.
A Stage that reuses the Developer Profile, such as `review_fix`, continues in the Developer's Agent Session, and the result consumption acknowledges a result before it submits the next Turn, so the Session is never busy with it.
A Turn submission freezes the Role Policy grant on its activation, so a retry requests the same grant.
Each Work Item is the platform owner (kind `coordinator`) of all its Participants, and its Work Items, Attempts, activations, Participants, and Definition snapshots are stored in coordinator tables of the clean baseline.
A `github_checks` Stage runs no Turn and holds no Participant: its activation evaluates the checks of the Change Proposal head that its triggering event carries, and the GitHub provider decides its outcome from its own read of GitHub (`Provider.Evaluate`).
A `github_checks` Stage with `on: default_branch` evaluates the default branch's head instead and needs no Change Proposal: its activation starts without a head and marks the evaluation as provider-read (`ChecksEvaluation.ProviderHead`), the provider's first successful poll reads the head that the branch had when the activation started from the branch's current head and its repository activity, and the core then keeps that head for the activation; its outcomes verify no Change Proposal head, so their events carry none.
The core keeps only the neutral poll fields of the evaluation and the provider's opaque state of it, which it stores byte for byte.
The effect worker polls the active `github_checks` activation as a durable, leased job of the Work Item, which `DueEffects` returns beside due effects and projections: a claim on the activation holds the poll, the reads run outside any repository write, and only the claim's holder records the result.
Each poll reads the Pull Request head, the required checks of the base branch for `checks: required`, the verified test merge, and the check runs and commit statuses of the head and the test merge with the Developer App, and evaluates them in the GitHub provider (`internal/provider/github/checks.go`).
Each poll first verifies the Pull Request against the head branch, base branch, and base repository that the Change Proposal association recorded at publication (`open_pr`) and that never change once recorded, and verifies the test merge against those branches; a Pull Request that changed hands the Attempt off with cause `CHANGE_PROPOSAL_CHANGED`.
The required checks are frozen in the provider's state of the activation at their first fully available read.
A head that moves restarts the evaluation on the new head, and a base or test merge commit that moves restarts it on the same head, with the registration grace anchored anew and the deadline kept; waiting reads repeat every 15 seconds and never later than the deadline.
A GitHub read that fails waits for the next poll, and a deadline reached while reads fail names the unavailable read; a read that can never succeed hands the Attempt off at once with cause `CHECKS_UNREADABLE`.
A decided evaluation ends the activation with its outcome in the same write, and the events of the outcome carry the evaluated head and a bounded, sanitized summary of the failing selected checks, which the next Stage gets through its `event` input.
A deadline that passes ends the activation with `timed_out` when the Stage defines it, and otherwise moves the Attempt to Human Handoff with cause `CHECKS_TIMED_OUT`.
A `github_checks` Stage has no activation budget: the Definition validator lets only the events of agent Stages activate it, so their budgets bound the CI repair loop.
A `github_merge` Stage is evaluated and polled the same way ([decision 0099](../decisions/0099-merge-change-proposals-through-a-github-merge-stage.md)): the core passes the provider the head of the Work Item's latest `review_approved` declaration in any Attempt, unless a later `review_changes_requested` declaration superseded it, and the provider waits for GitHub's mergeability, decides `conflicted` for a conflict or for a head that the comparison of the base branch with it finds behind a base that requires up-to-date branches, hands off with `MERGE_REFUSED` when it cannot merge, such as for no approval, a merge GitHub refused, or a comparison or policy read GitHub refused for good, or merges that head with the Developer App as the expected head and deletes the head branch, deciding `merged`; a merge whose response was lost is found merged at that head by the next poll.
A `repository_publish` Stage is evaluated and polled the same way ([decision 0101](../decisions/0101-publish-omnigrex-held-plans-through-side-pull-requests.md)): on each poll the core passes the provider the plan the Stage publishes (`EvaluationRequest.Publication`), the Work Item's own latest revision or its nearest pin, redacted as Omnigrex publishes Stage outputs, and the provider writes it with the Developer App onto the Stage's own branch in two polls, creating the commit through the git data API and recording it in its state before a later poll moves the branch to it without force or creates the branch at it, opens or adds a commit to the Side Pull Request, links it from the Issue, and, with `merge`, waits for the default branch's required checks on the head it pushed and for mergeability, merges that head, and deletes the branch.
Its head is a provider head (`ChecksEvaluation.ProviderHead`), the head it pushed, recorded once the branch points at it, and its opaque state records the Side Pull Request, that head, the revision, the base branch, and, between the two polls of a write, the commit it created (`PublishState.Pending`), so a poll after a lost response finds what an earlier poll did.
The Publication also carries `Pushed`, the heads that the Work Item's activations of the Stage recorded in every Attempt whose snapshot makes it a publishing Stage, and `States`, the opaque states those activations recorded, which the core passes on without decoding: the Stage records each commit before the branch points at it, and builds on and merges only recorded heads, those in `Pushed` and the pending commits of its own and earlier activations, which the provider finds in `States`, so a resume trusts a commit whose branch update or Side Pull Request opening GitHub lost on the poll at the deadline.
Any other head hands off with `PUBLISH_REFUSED`, whatever it holds, and so does a branch that moved to such a head between the two polls, which GitHub reports as no fast-forward; a branch that moved to a recorded head, as a stale list of pull requests hides, gets the commit created again on that head.
A lost response leaves at most a commit that no branch reaches, or the branch at the recorded commit, which the next poll finds.
A refusal of a write that is not temporary, for example with 403, 404, 409, or 422, such as a ruleset's or push protection's, hands off at once with GitHub's answer, except two 422 answers: a branch update that is no fast-forward, which builds the commit again or hands off as above, and "Reference already exists" on the branch's creation, which waits or hands off for a name conflict; every handoff after the Stage's own write records the head it pushed.
Without `merge`, the Stage decides `published` only once a read of the Side Pull Request shows it open at the head it pushed, or merged at that head, so one merged at another head or closed during the write is never decided published.
Every poll records the activation's head again, even one that waits for a read the coordinator could not make, so an unread poll never drops it from `Pushed`.
An activation that found the plan on the default branch pushed nothing and records no head.
Its `published` outcome records the own plan revision it wrote (`Activation.PublishedRevision`), which makes that revision the Work Item's current plan for pins and `get_plan`.
The Side Pull Request's branch, `omnigrex/publish/w-<n>/<stage>`, is never the Work Item's branch nor under it, since git cannot hold a branch under another, and its marker names its own operation, so Change Proposal reads, review and push triggers, adoption, and `github_merge` never find it.
Since the merge closes the Issue that the Change Proposal references, the Issue's closure defers to an active activation of a Stage kind with outcomes that may close the subject (`definition.StageKind.ClosingOutcomes`): it makes the poll due at once and takes over its claim, and the poll, which reads the Issue closed while no reopening of it waits, decides `merged` only for a Pull Request already merged at the approved head and reports `Evaluation.SubjectClosed`, so the core ends the Work Item after that outcome, completing an Attempt that it ends, or cancels the Attempt.
A Human Handoff that ends that activation other than by its poll queues an `apply_issue_state` effect, which reads the Issue again and applies its state, so a closure that waited for the poll still ends the Work Item.
With `close_on_merge: false`, a closure after `merged` completes the Attempt in its own write; a cancellation never skips the actions of such an outcome.
Otherwise `merged` itself ends the Attempt in the write that records it ([decision 0110](../decisions/0110-run-workflows-one-after-another.md)).
A `close_work_item` effect behind its actions, the events that they send to the source, and the `on_cancel` actions closes the Work Item in the write that records the effect.
The Attempt is final then, so an action that failed for good neither hands off nor holds the effect back.
Until the effect ran, `admit` refuses every start because of the merge.
An Attempt after the first whose Definition has `close_on_merge: false` begins with a `keep_open` effect (`integration.ActionKeepOpen`) when it continues an open Change Proposal of a Work Item with a Linked Issue: the provider takes its own closing line out of the Pull Request's body.
The effect ignores its failure.
The first Turn waits for it because effects run in order, and the poll of an evaluated Stage, which may merge, is not due while it is `PENDING` (`repository.WorkItem.ChecksDue`).
The provider turns the `closed` event of a merged Pull Request into the trigger `integration.TriggerChangeProposal`, which closes the Work Item that recorded it, or defers to the poll of an active `github_merge` activation; one of an Omnigrex App is handled alike, so a merge whose response was lost is found at once.
The same trigger comes from a Pull Request that was closed without a merge or reopened, and the Work Item records the end of its Change Proposal from it (`repository.ChangeProposalEnd`), which decides whether a completed Work Item is in the Inbox.
`Coordinator.Inbox` reads the listed Work Items and what each needs of a person (`WorkItems.Needs`) in a fixed number of queries, however many Work Items there are.
A Turn that declares a `needs_human_input` outcome ends without ending its activation, which waits; human input admitted for its Participant continues it in a new Turn request of the same activation, Participant, and Agent Session, after the asking Turn's result is acknowledged, and a continuation uses no activation budget ([decision 0076](../decisions/0076-continue-waiting-activations-in-the-same-session.md)).
Human input is admitted only while the Work Item has an ACTIVE Attempt, and a Human Handoff closes an open wait.
The coordinator reads an Issue's state through the provider on every `issues` closed or reopened delivery, so redelivery and reordering are harmless; while GitHub collaboration is off, it reads none and only records whether the Issue and the Work Item differ.
Closing the Issue ends the Work Item, after the deferral and the completion above ([decision 0099](../decisions/0099-merge-change-proposals-through-a-github-merge-stage.md) amends [decision 0077](../decisions/0077-end-work-items-on-issue-close-and-retry-infrastructure-failures.md) for them): an ACTIVE Attempt that the closure does not complete becomes `CANCELLED` without a Handoff, its running Turn is stopped, its open waits close, its pending effects are skipped except the kinds below, and the Workflow's `on_cancel` actions run; the Participant retention of the Work Item is scheduled through the coordinator's retention port, once per closure, when it can succeed.
A cancellation never skips a stop, a delivery of an event to the Source Work Item, a trigger label's consumption, a Turn submission whose claim holds, a release of the retention that was tried, as every claimed one was, which may have cancelled the retention, or an effect of an activation whose outcome closed the subject, such as the actions of `merged`: they run to their end.
It skips every other pending effect of the cancelled Attempt: a release that was never tried, a Turn submission whose claim lapsed, tried or not, and every other GitHub action, such as a comment or a label, whether it was tried or not.
Reopening leaves the Work Item dormant; a binding, `omnigrex:run`, or a reactivating trigger then starts its next Attempt through the one new-Attempt path of a resume, which clears the dormancy: a binding, and `omnigrex:run` of an Attempt the closure cancelled, start the Stage of `workflow.started`.
`admitStart` decides every start of a Workflow by a person, by a binding or through `StartWorkflow`: on a Work Item without a Workflow, after an Attempt ended, and on a dormant one, but never beside an active Attempt; another Workflow supersedes the earlier one's Participants and queues the removal of its binding label.
That path carries the open association, adopts the branch's marked open Pull Request, or scopes the Turn on the branch head, refuses merged work with a comment, and queues the release of the Participant retention and the retirement of the earlier Attempts' clarification rounds, with their inputs that no Turn received yet, in the save that starts the Attempt; an `/omnigrex amend` of an input of a retired round is admitted retired and never reaches a Turn.
While the Work Item is closed, also when its closing in Omnigrex is not on the Issue yet, or while the Issue is closed and no reopening of it waits, every human trigger that would start an Attempt, the binding label included, is refused with a comment; the refused binding label of the Work Item's own Workflow stays on the Issue, so its refusal says to reopen the Issue, then remove the label and add it again.
A Work Item and an Issue that were left apart follow [One closed, the other open](../operators/github-collaboration.md#one-closed-the-other-open) instead.
A closure queues its retention only while the Work Item has a live Participant, one that a tried or DONE Turn submission of an activation running it provisioned and that is not retired as collected, and no live retention, and the retention, which runs after any release queued before it, schedules nothing when that no longer holds once those effects ended: a release that failed for good leaves the retention live, and one that retired every Participant as collected leaves nothing to retain.
Only an untried release, which a later closure skipped, never took effect, so that closure schedules no second retention beside the live one.
A recovered Turn's mutation recovery scope carries the Change Proposal of its persisted intent at its pinned head, with the head and base branches its Turn request froze, so a lost `submit_review` response reconciles.
The webhook Processor also normalizes every added Issue label, `/omnigrex <name>` comments on Issues and Pull Requests, native reviews, and branch pushes, and the coordinator matches them against the human triggers (`github_label`, `omnigrex_action`, `review`, `github_push`) of the latest Attempt's Definition while it is ACTIVE, and of the default branch's Definition once it finished, after checking the actor's repository `role_name` against the trigger's actor policy, which is `write` for an action, and ignoring every event that a GitHub App or bot causes.
One function, `admit` in `internal/coordinator/triggers.go`, decides what such an event does and changes nothing; the GitHub path, the coordinator's operations for people who act in Omnigrex (`StartWorkflow`, `RunAction`, `ResumeWork`, `SubmitReview`), and its query of the admissible actions (`AvailableActions`) all use it, so they cannot disagree ([decision 0108](../decisions/0108-trigger-stages-by-hand-through-omnigrex-action.md)).
Those operations, with `Comment` and `GiveInput`, check no role of the person, which is their caller's decision, and take an idempotency key: the entry that an accepted action leaves in the conversation holds the key and the person who acted first.
The operations of `operations.go` take a key too, which their entry holds; an edit, which leaves no entry, keeps it with its revision.
An answer through `GiveInput` has either one text for the whole question round or answers to single questions ([decision 0055](../decisions/0055-serialize-work-item-clarification-at-turn-boundaries.md)).
An event on a Pull Request finds its Work Item by the recorded Change Proposal, and by the marker in the Pull Request's body only while no Work Item has recorded it.
One activation is active per Work Item at a time; later requests wait PENDING in a FIFO queue of the Attempt, a newer request for a Stage drops its queued one as `SUPERSEDED` before the budget is charged, and a request whose revision is no longer the Change Proposal head when it reaches the front is dropped as `STALE_REVISION`.
A triggered label is consumed, and the occurrence's delivery identity keeps a redelivered event from requesting twice.
The resume label `omnigrex:run` resumes a Human Handoff, and a trigger whose `reactivates` names the final Attempt's state, `completed` or `human_handoff`, restarts it, in a new Attempt on a fresh default-branch snapshot, whose first activation restarts the interrupted or refused Stage without `workflow.started`; a dormant Work Item, whose latest Attempt the closure cancelled, is restarted by any trigger whose `reactivates` names a state ([decision 0085](../decisions/0085-reactivate-from-named-states-and-restart-dormant-work-items.md)).
A new Attempt's first effect cancels the Work Item owner's scheduled Participant retention through the `Retention` port, so the cancellation takes effect only with a recorded Attempt; a Participant whose state was already collected is retired, and its Agent Profile runs as a new Participant identity with a fresh Session that receives the sanitized Handoff record as a Turn input.
A Human Handoff records the activation it interrupted, which a resume restarts, the blocked one for a `blocked` outcome, stops a running Turn with a `stop_turn` effect, and refuses the Turn's further GitHub mutations and clarification requests through the gateway's mutation admission.
`stop_turn` effects run in their own FIFO lane ahead of the effect queue, so a stop never waits behind an effect that is backing off, and a Turn whose submission failed for good gets no stop.
A stop is not claimable while a submission of its activation holds an unexpired claim, on memory and PostgreSQL alike, and a cancellation that finds no request clears the stopping mark only once no submission can still be accepted.
A new Attempt carries the association only while its Pull Request is open, refuses a resume or reactivation on merged work, an associated or a branch Pull Request whose list entry reports `merged_at`, and refuses a reactivating review or push of a closed association.
A Turn without an association adopts the open marked Pull Request of the Work Item's branch, or else works on the branch head that it reads live at each launch.
The adoption is frozen with the Turn request's head, and the adopted reference in the Turn intent carries the refs of the read that adopted it; the bound Pull Request's `complete_stage` evidence, which the GitHub provider observes, takes them from the Turn intent's reference, so the association it records carries them as `open_pr`'s does.
A refused reactivating review or push of a closed association is reported once per Pull Request and trigger kind, not once per delivery.
Review and push triggers match only the Work Item's Change Proposal, the recorded association or else the Pull Request a resume would adopt, and a new Attempt's adopted association records the branches and base repository the CI gate verifies.
A new Attempt that starts at a `github_checks`, `github_merge`, or `repository_publish` Stage holds no Participant and submits no Turn: its activation starts a fresh evaluation of the trigger's revision, or for a resume the live Change Proposal head, except that a `github_checks` Stage on the default branch needs no Change Proposal and its provider reads the default branch's head at the activation's start, a `github_merge` Stage merges the head of the Work Item's latest `review_approved` declaration, which an earlier Attempt may have recorded, and a `repository_publish` Stage evaluates neither the trigger's revision nor the live Change Proposal head: it writes the Work Item's plan, and its provider reads the head of the Side Pull Request it pushed.
In an active Attempt, a trigger without a revision, such as a command, gives a head-verifying evaluated Stage the live Change Proposal head as its revision and is refused when the Work Item has none, except that a `github_merge` Stage takes the approved head.
A Turn submission on a closed or merged Change Proposal hands the Attempt off with cause `CHANGE_PROPOSAL_CHANGED`.
Triggers of a finished Attempt are matched on the default branch's Definition, and the collaboration intake asks the coordinator which `/omnigrex <name>` commands are subscribed.
The Change Proposal head a Turn request works on is frozen at the request's first submission, and a consumed result makes the Work Item's pending Turn submissions due at once, so a chained Turn does not wait out a busy-Session retry.
The execution platform in `internal/turnexecution` runs an already-authorized Agent Turn and reports technical facts; it never selects a Stage, reduces a Workflow, or starts another Turn because a result was unsuccessful.
The platform, `internal/runtime/session`, the Pi adapter, and the generic MCP gateway do not import a coordinator, the concrete Store, GitHub clients, Role Policy, or application Profile and instruction composition; dependency tests in `internal/runtime/execution` enforce this.
Composition in `cmd/omnigrex` binds their neutral ports to PostgreSQL adapters in `internal/store`, and tests bind them to the memory bindings.

A **Turn request** is an idempotent durable request to execute an already-authorized Agent Turn in a specific Agent Participant and Agent Session.
The same request identity with the same canonical request returns the existing acceptance, a different request under that identity is a conflict, and a new request on a Session that still has an unfinished Turn is refused as busy.
Cancellation is a recorded request, not proof that execution stopped.
Turn requests and the platform tables that serve them are keyed by an opaque owner, so a coordinator admits Turns without the platform knowing its Workflow model.

The platform calls two application hooks on every launch, including retained-Session continuation: `LaunchMaterializer.Materialize` before Pi initialization returns checked Session and runtime inputs with current deployment guidance, and `PromptPreparer.Refresh` after runtime readiness returns a fresh fenced prompt context.
Pi consumes only the checked inputs in `internal/runtime/turnlaunch`.

## Result protocol

An **execution-result checkpoint** is the immutable technical record of one Agent Turn and execution epoch: its prompt ending or error, closed mutation evidence, capture and stop references, and original execution authority.
It is not a Workflow outcome and does not release the Session or Workflow exclusion of its Turn.
Its identity is the Turn and execution epoch; there is no separate result identity.

When live execution has stopped, drained, and cleaned up, one transaction publishes the checkpoint with a result-ready Job on the Turn's registered result route, completes the execution Job, releases the execution slot, and transfers ownership out of the execution worker.
The Turn stays `SETTLING` and active until its result is consumed, so no other writer can bypass interpretation.
After expired-execution recovery, the stop or mutation-reconciliation acknowledgment that closes the last recovery barrier publishes the recovered result in the same way and reduces nothing.
Technical stop, recovery, and delivery acknowledgments never choose business continuation.
An exhausted stale-runtime stop or result-delivery Job, and a stop or mutation-reconciliation Job whose final attempt's lease expires, keeps retrying with a backoff that doubles up to 15 minutes.
Its first exhaustion records one exhaustion notice for the Turn's result route, and the coordinator publishes it as the safety report of [decision 0074](../decisions/0074-publish-live-turn-results-for-a-registered-consumer.md): one message in the conversation of the Work Item, and one comment on its Linked Issue if it has one, keyed by the source Job, with the Job's diagnostic in the coordinator log, which leaves the Attempt unchanged and is skipped while the closure of the Work Item owns the Turn.
A mutation-reconciliation Job is claimable only once its stale Runtime Process stop is durable, so no worker waits in-process for a stop that keeps failing.
An acknowledged mutation-reconciliation exhaustion instead records the unknowable mutations `FAILED`, completes the Job, and publishes that fact with the recovered result for the coordinator to interpret.

Every Turn result reaches its coordinator through one delivery path: a published technical result is claimed, heartbeated, released, and acknowledged through the neutral result delivery of its registered route, and every consumption records one receipt under the delivery lease.
Interpreting a result belongs to the coordinator that consumes it, not to execution publication, recovery acknowledgments, or the generic MCP gateway.
Startup refuses to run while active or pending work uses an unregistered route.
See [decision 0074](../decisions/0074-publish-live-turn-results-for-a-registered-consumer.md) and [decision 0075](../decisions/0075-deliver-every-turn-result-through-one-consumption-path.md).

## MCP gateway and capability groups

The generic gateway in `internal/mcp` authenticates each registration, enforces its explicit compiled tool grant, serializes mutations per Session, and reserves, completes, and replays mutations and records durable read evidence through the neutral `Ledger` port.
An empty grant never expands to a Role's full tool set; the registering coordinator supplies an explicit grant.
Tool meaning lives in capabilities that implement the fixed hook contract in `internal/mcp/capability.go`: scope authorization, argument preparation and signing before reservation, mutation planning, execution, replay restoration, and rejection mapping.
An agent reads the text of a refused call, so a capability quotes no error, answer, or file of anybody else in it ([decision 0114](../decisions/0114-show-agents-the-refusals-of-omnigrex.md)).
Capabilities are grouped by who reuses them.
The coordinator composes the GitHub providers and the clarification group.
The clarification group reaches its channel only through a bound port.
The GitHub provider's channel publishes a question round in the Work Item's conversation, without a request to GitHub, and only checks that a comment could hold the round; the mirroring worker posts it on the Linked Issue.
Both reusable groups reach collaboration and publication state through registration-bound ports backed by PostgreSQL.

## Publication-derived MCP reads

Turn token authority and mutation expected-head fences remain immutable.
Developer PR metadata, reviews/threads, checks, and Actions diagnostics instead use a separate read target derived from successful publication/open-PR mutations in the exact live Turn/epoch ledger.
The target advances after each durable publication and can include the PR opened during that Turn; it never follows an unrelated external push.
Acknowledged ancestor replays contribute ordered evidence unless publication recovery has already bound a verified starting head.
Each publication is validated against its own expected head; only a matching predecessor advances the read target.
Other fully validated rows leave the target unchanged, including older publications replayed after verified preparation repaired an existing Change Proposal to a later head.
Reviewer reads, handoff lookup, and mutation actions retain their original targeting rules.
See [decision 0038](../decisions/0038-derive-publication-read-targets-from-the-turn-ledger.md) for the authority boundary.

Collection responses identify the queried commit even when empty: `get_check_runs` retains `{head_sha, check_runs}` and extends it with bounded [required-CI evidence and target provenance](ci-evidence.md), and `list_review_threads` returns `{head_sha, threads}`.
PR metadata identifies it in `head.sha`; existing CI diagnostic responses retain their head metadata.
Consumers must read the named collection field.

## Read the decisions behind a change

- [Visible versus execution state](../adr/0001-separate-visible-workflow-and-execution-state.md).
- [Orchestrator-owned Session control](../adr/0003-orchestrator-owns-session-control.md).
- [MCP-mediated capabilities](../adr/0004-mediate-agent-capabilities-through-mcp.md).
- [Independent GitHub App identities](../adr/0005-use-separate-developer-and-reviewer-github-apps.md) and [operation-selected credentials](../adr/0009-select-github-app-credentials-by-operation.md).
- [Repository-owned Workflow Definitions](../decisions/0078-own-workflow-definitions-in-the-repository.md), [explicit triggers](../decisions/0079-activate-stages-only-through-explicit-triggers.md), [verified outcomes](../decisions/0080-declare-stage-outcomes-with-verified-evidence.md), [named Profiles](../decisions/0081-bind-agent-stages-to-named-agent-profiles.md), [one Participant per Workflow and Profile](../decisions/0082-keep-one-participant-per-workflow-and-agent-profile.md), and [projected states](../decisions/0083-own-workflow-states-and-project-them-on-github.md), which supersede [ADR 0007](../adr/0007-use-code-defined-workflow-definitions-and-durable-attempt-stages.md) and parts of [ADR 0008](../adr/0008-separate-stage-assignments-from-agent-participants.md).
- [Technical result publication](../decisions/0074-publish-live-turn-results-for-a-registered-consumer.md) and [one result consumption path](../decisions/0075-deliver-every-turn-result-through-one-consumption-path.md).
- [Execution backend boundary](../decisions/0005-separate-execution-backends-from-coordination.md) and [Pi adapter](../decisions/0006-use-pi-through-an-agent-specific-adapter.md).
- [Repository Profile discovery](../adr/0011-discover-repository-agent-profiles-and-select-separately.md) and [working-checkout skills](../adr/0012-load-repository-skills-from-the-current-checkout.md).

Use the [decision index](../decisions/README.md) for status and supersession, and [plans](../plans/README.md) for accepted intent and delivery evidence.
