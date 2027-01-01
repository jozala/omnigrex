# Agent Turn diagnostics

[Operator guide](README.md) · [Troubleshoot an installation](troubleshooting.md)

This page explains the logs, records, and refusals of single Agent Turns.
Start with the symptoms in [Troubleshoot an installation](troubleshooting.md#find-the-symptom).

## Query model call timing

Use an authorized read-only PostgreSQL connection to inspect `coordinator_model_calls`.
The calls survive Agent Session retention and belong to the Work Item and Stage that claimed the Turn, grouped under the reported provider/model.
For example, replace `18` with the number from the Work Item reference `W-18`:

```sql
SELECT item.number AS work_item, call.stage, call.model,
       call.turn_id, call.call_id, call.started_at, call.duration_ms
FROM coordinator_model_calls AS call
JOIN coordinator_work_items AS item ON item.id = call.work_item_id
WHERE item.number = 18
ORDER BY call.stage, call.model, call.started_at NULLS LAST, call.turn_id, call.call_id;
```

To compare measured calls by Stage and model without treating missing timing as zero:

```sql
SELECT item.number AS work_item, call.stage, call.model,
       count(*) AS calls,
       count(call.started_at) AS known_starts,
       count(call.duration_ms) AS timed_calls,
       count(*) - count(call.duration_ms) AS unknown_durations,
       sum(call.duration_ms) AS total_model_ms,
       avg(call.duration_ms) AS mean_model_ms
FROM coordinator_model_calls AS call
JOIN coordinator_work_items AS item ON item.id = call.work_item_id
WHERE item.number = 18
GROUP BY item.number, call.stage, call.model
ORDER BY item.number, call.stage, call.model;
```

`started_at` is Pi's call start time, not the event's arrival at the orchestrator.
`duration_ms` covers the whole response stream, including first-token wait; an explicit zero is a measurement, while `NULL` is unknown.
Historical records, older Pi images, and responses that Pi cannot time keep their missing values.
Compaction usage has no timing because Pi discards the individual summary responses' timestamps and durations; a compaction may contain multiple calls ([timing decision](../decisions/2027-01-01-store-model-call-timing.md)).
These are finished calls with usage, not failed or rejected requests, and a call without a report is absent rather than represented as unknown.
Impossible timing is dropped independently; malformed timing received by the adapter uses the existing once-per-Turn malformed-usage warning.
A failure to store a call is logged without failing the Turn.
No message text or tool output is stored with usage, and replay cannot fill in or replace a stored call's timing.

Timing requires a qualified and selected Pi bundle containing the timing projection; merging its source or updating only the orchestrator does not enable it.
Follow [Pi bundle updates](upgrades.md) and [Runtime Profile image change](upgrades.md#runtime-profile-image-change); retained Participants continue with their pinned image.
There is no timing UI or automatic historical backfill.

## Pending Agent Turn results

A finished or recovered Agent Turn publishes a technical result on its registered result route, and the coordinator of that route consumes it; until then the Turn keeps its Agent Session excluded from other work.
If delivery of that result keeps failing, the result stays pending and delivery keeps retrying with backoff of at most 15 minutes.
The same holds for the stop of an interrupted Turn's Runtime Process and the reconciliation of its mutations.
When such a Job first exhausts its attempts, the orchestrator logs an error `an irreversible Job of a Turn exhausted its attempts and keeps retrying; a safety report is published` with `job`, `kind` (`result_delivery`, `runtime_stop`, or `mutation_reconciliation`), `turn_request`, `diagnostic`, `work_item`, `attempt`, `activation`, and `stage`, and says so once in the conversation of the Work Item, and on its Linked Issue if it has one ([decision 0074](../decisions/0074-publish-live-turn-results-for-a-registered-consumer.md)).
The safety report changes neither the Work Item's state nor its labels; the Workflow goes on by itself once a retry of the Job succeeds.
`diagnostic` is the Job's latest failure: correct that cause, such as PostgreSQL, GitHub, Docker, or credential availability, and a later attempt completes the Job without another prompt.
A Job whose Work Item was closed meanwhile is reported only in the log, as a warning `an exhausted Job of a Turn that the closure of its subject owns keeps retrying; nothing is reported`.
A safety report that cannot be published is tried again up to eight times with doubling delays, without holding up the reports of other Jobs, and is then dropped with an error `the safety report of an exhausted Job failed for good; the Job keeps retrying without a report`; a missing Issue or permission drops it at once.
Startup refuses a database holding admitted Turns or pending results on a result route that no registered coordinator consumes.
Do not edit Jobs, Turns, or result records to force progress.

## Out-of-memory evidence

`runtime_oom_killed` means Docker confirmed OOM before container removal.
The Turn's technical result carries the OOM evidence, and the coordinator retries the Turn as an infrastructure failure up to `OMNIGREX_INFRASTRUCTURE_RETRY_LIMIT` times before the Human Handoff with cause `TURN_FAILED`.
Inspect the original Turn and retry separately, including bindings, tool calls, and available logs.
EOF or exit 137 alone does not establish OOM, and removal before inspection can leave the cause unknown.
Do not mutate an immutable Runtime Profile to change memory allocation; use the supported [memory setting](retention.md#agent-turn-memory).

## Read MCP diagnostics

`MCP mutation failed` supplies a safe `failure_code`, operation/mutation identifiers, and allowlisted GitHub status/request ID or expected/observed commit IDs.
Definite failures place safe details in `tool_invocations.last_error`; unknown outcomes remain under reconciliation.

For `resolve_clarification`, an ordinary tool result with `recorded: false` and `application: not_applied` is a definite validation rejection of the entire batch, not a recorded interpretation.
The canonical reason and one-based resolution/response positions identify the internal request mistake without exposing human text.
The agent should correct its evidence selection under a fresh operation identity, using the current explicit answer for revised questions rather than indiscriminately citing older answers to replaced questions.
It need not ask the human to repeat a sufficient answer or request Human Handoff solely for this rejection.
Identical-operation replay returns the same rejection; changed arguments do not repair the old invocation.
A committed operation-specific rejection receipt also permits recovery after a lost acknowledgment; absent receipts or frozen history do not prove non-application.
Unknown outcomes still require exact-operation reconciliation, not a new-ID retry.

Publication rejects uncommitted work and excludes ignored build artifacts.

A definite pre-reservation handoff rejection, including pending human input, has no mutation row or backend effect and does not itself require recovery.
The agent yields by declaring its Stage's `needs_human_input` outcome with `complete_stage`, so that the coordinator delivers that input in a new Turn of the same Agent Session at once.
Unclassified reservation/database failures still require controlled recovery; a later successful tool does not clear earlier ambiguity.

Mutation-recovery diagnostics distinguish `unresolved_mutation_count` (actual UNKNOWN/RECONCILING rows), `successful_verification_count` (selected SUCCEEDED effects requiring verification), and `verification_candidate_count` (their sum).
These counts appear in recovery operation attributes and the exhausted reconciliation job result.
An all-success ledger can still exhaust reconciliation when fresh external-effect verification is unavailable, but does not imply unknown writes.
A successful, correctly scoped local default-branch refresh can complete its barrier from its recorded receipt, without refetching or claiming new freshness.
An interrupted refresh remains conservative even if partial refs or packs exist; do not mark it successful or repair its files manually.
This behavior does not continue any business work or authorize production ledger repair.

For `resolve_clarification`, recovery matches the reservation's mutation ID to each interpretation's orchestrator-owned `origin_operation_id`, not just its text or response IDs.
Cancellation before the interpretation commits must leave that operation unresolved even if an identical older interpretation exists.
An entry without an origin cannot prove an uncertain operation's effect; normal reconciliation retries or explicit Human Handoff handle missing proof.
Do not assign origins or mark mutations successful by matching content.

For reads, look for `MCP read failed` with `agent_turn_id` and `tool_name`.
`failure_stage`, `failure_reason`, and optional `validation_field` narrow the failure beyond `failure_code`.
Detailed validation initially covers issue lookup and review-thread reads; other failures can remain `unclassified`.
For example, `github_invalid_response`, `review_threads_validation`, `missing_field`, and `review_thread.originalLine` indicate a missing field without exposing content.
Cancellation/deadline classification precedes credential or GitHub sanitization.

`github_http_status` belongs to the response exposing the failure; HTTP 200 does not imply GraphQL or tool success.
Missing status means unavailable metadata, not status zero or proof of no request.
A missing request ID can mean it was absent or failed strict validation.
Continuation failures use the failing response, while aggregate mismatches use the last contributing response.
A backend scoped-issue identity mismatch can have precise validation diagnostics without response metadata because that interface does not carry it.

Authenticated gateway rejections emit `MCP request rejected` for envelope, initialization, argument, authorization, and fence failures.
Pre-dispatch failures can lack a tool name, and arbitrary submitted names are never logged.
Join repeated calls by Turn and `diagnostic_call_id`.
One rejection emits one entry; a failed read emits one execution entry and, if recording fails too, a `read_recording` entry sharing the ID.
The tool error that the agent gets adds no duplicate rejection entry.
`duration_ms` measures from authentication to each event, so the later entry can be larger.

`tool_invocations.last_error` is generic for every read, and so is what the agent sees of a failed GitHub read, except a CI diagnostic; `get_plan` and `list_work_items` tell the agent what to do ([decision 0114](../decisions/0114-show-agents-the-refusals-of-omnigrex.md)).
Diagnostics exclude arguments, response bodies, review text, and raw dependency errors.
Runtime-local calls and gateway diagnostic IDs have no guaranteed mapping.
Calls never reaching the gateway and authentication failures without trusted registration scope remain blind spots.
Stale-authority logs cover post-authentication checks, not every expired registration.
Mutation planning/reservation/replay/detached execution retain their separate diagnostics.

Developer PR and CI reads use the latest durably published head in the same Turn, not necessarily the starting SHA in its envelope.
Compare the returned head metadata to the publication result; `get_check_runs` includes `head_sha` even when `check_runs` is empty.
After another publication advances the target, restart pagination rather than reusing a prior-head continuation.
An external push does not become authorized: PR metadata and collaboration reads reject a mismatched head, while CI reads remain at the published SHA.
If a publication is still unknown or being reconciled, it grants no new read access until successful durable evidence exists.
Do not substitute starting-commit checks for current-head verification or bypass MCP with direct GitHub credentials.
For persistent scope rejection, retain Turn/epoch and mutation identifiers and inspect the publication ledger/recovery outcome before retrying.

## Required CI evidence is incomplete

Inspect `required_policy.availability`, `required_policy.failures`, `required_policy.unresolved`, each target's observation failures, and `target_mapping.state` before interpreting results.
A successful empty collection on a continuation is not an empty complete policy.
For `insufficient_permissions`, confirm the exact [App and installation permissions](github-apps.md) and rerun preflight after installation approval.
Retry rate-limited or transient observations after the provider recovers; do not treat them as no requirements.
A protected branch returning inaccessible classic protection remains incomplete even if effective rules were readable.
Unknown required workflow/rule mappings remain unresolved and require direct human interpretation of GitHub policy.
A verified mapping may use an earlier-base test merge: `base_sha` is the independently observed live base tip, while `test_merge_base_sha` is the merge's actual first parent, freshly proven to be an ancestor of that tip.
Only the live PR's exact reported two-parent merge is authorized, with the current head second; this does not assert testing against the newest base or permission to merge.
A stale or unverified head/base/merge mapping grants no new test-merge diagnostic access; it does not retarget the Reviewer or require rebasing the Change Proposal.
For a waiting CI Stage, inspect the coordinator's `waiting_reason` log with its Work Item, activation, Stage, and head context.
It reports mapping state and a safe structured reason, such as `base_ancestry_mismatch`, `ancestry_unavailable`, `ancestry_malformed`, `mapping_changed`, or `mergeability_pending`, without raw GitHub error bodies.
The initial blocker and reason changes are logged, and a blocker still present at the absolute deadline is included in the `CHECKS_TIMED_OUT` handoff or the defined `timed_out` outcome summary alongside other unread sources.
A mapping rejection is not by itself proof of a real merge conflict; restore read permissions or retry pending/transient evidence as appropriate, and inspect live PR/history changes for ancestry mismatches.
Recovery uses fresh verification of the retained merge, not a mandatory branch update; independent merge requirements still apply.
Restart a stale continuation from the first page to observe a coherent current result set.
See the [CI read contract](../contributors/ci-evidence.md) for states, bounds and target semantics.

## Default-branch snapshot acquisition

If an agent reports unavailable current-base verification, consult the [snapshot result and recovery contract](../contributors/default-branch-snapshots.md#limits-failures-and-recovery).
Do not inject credentials into an active checkout or replace a live Session to bypass acquisition failures.
A stale result needs a new operation identity and local verification of the newly returned pair; ambiguous local installation is not evidence that acquisition succeeded.
Use the existing execution/storage recovery procedures of [Troubleshoot an installation](troubleshooting.md#recover-a-blocked-workflow) for infrastructure failures, preserving affected workspace evidence before replacement.

## Clarification request rejected without publication

A successful MCP transport with `status: rejected` and `publication: not_applied` means that request did not publish a new question round and is not terminal waiting intent.
A question round is published in the Work Item's conversation; its comment on the Linked Issue follows through [mirroring](../reference/work-item-conversation.md#mirroring-to-the-linked-issue), so a missing comment is no sign of a rejected request.
The durable operation-specific receipt contains a canonical reason and bounded structural position, not human source bodies.
For `correct_arguments_new_operation`, the agent should repair its arguments using the existing conversation, preserving the exact bodies, options, and recommendations of its questions or using explicit replacement identities.
For `question_shows_credential`, the agent should instead remove the credential from the question at `question_index`, with its options, or from the introduction when that is 0; the question may keep its identity unless the identity shows it.
`option_limit_exceeded`, `invalid_option_id`, `invalid_option_label`, `duplicate_option`, and `unknown_recommended_option` name what is wrong with the options of the question at `question_index`, counted from 1.
Do not request another sufficient human answer, approve a technical retry, or repair the database for this condition.
Identical-operation replay returns the same rejection, not a corrected publication attempt.

`earlier_publication_unsettled` with `reconcile_prior_operation` is different: only the new request is proven not applied; the earlier operation still needs exact-operation reconciliation.
An absent comment on the Issue or omitted history does not settle it, and a fresh request cannot bypass the fence.
Use the existing [Human Handoff recovery procedure](../users/human-handoffs.md) when normal recovery cannot establish the earlier outcome.
Unexpected tool errors and ambiguous commits are not rejection receipts and retain conservative recovery behavior.
These contracts do not authorize production state edits.

## Runtime resource qualification failures

`qualify configured Runtime Profile` includes the inspected/bound image, platform, and SHA-256 of the expected **canonical resource inventory**, not a hash of guest output or an image digest comparison.
Fresh/default admission also identifies the selected production Pi bundle image and source.
Setting `OMNIGREX_PI_IMAGE` chooses an image to inspect; it does not adopt a published candidate or change `agent/pi/selected-bundle.json`.
A derived image with a different digest is compatible if its actual approved resources match exactly.

A `guest-reported failed check` identifies an allowlisted check reached before an observed nonzero exit: required executable, bootstrap identity, Node version, mise checksum, owned directory/file/checksum, or locked package integrity.
An `owned checksum runner.mjs` failure, for example, means the bound runner check failed; it is not permission to install a replacement at startup.
Package integrity failures identify the locked-package check, not an unverified package name or digest copied from arbitrary output.
`unknown stage (diagnostic unavailable or untrusted)` means no trustworthy complete bounded label was captured, or execution did not establish a nonzero exit; it must not be interpreted as a specific hash mismatch.
Native/cleanup failures, image availability errors, cancellation, deadlines, and unknown execution effects remain separate underlying errors; a diagnostic label does not prove cleanup succeeded or an uncertain command stopped.
Qualification does not forward arbitrary stdout/stderr; excessive, malformed, conflicting, or truncated diagnostic capture loses check detail rather than exposing raw output.
For native SDK failures use the existing restricted [SDK diagnostics](observability.md#microsandbox-sdk-failures); review sensitive logs privately before sharing.

For fresh Participants, build and qualify a self-contained image against the selected bundle, then provision the exact qualified digest in the configured backend and coordinate repository image pins using [Runtime Profile image change](upgrades.md#runtime-profile-image-change).
No network installation or automatic Pi defaults repair an incompatible image.
For a retained Participant, the error's bound image and inventory are its original expectation, even if production selection has changed.
Restore availability of that exact image and canonical ledger contract using the [restore procedure](restore.md); do not delete state, reconstruct a missing inventory from current defaults, or rebind/replace a protected Participant to silence qualification.
