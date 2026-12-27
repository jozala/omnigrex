# Troubleshoot an installation

[Operator guide](README.md) · [Health and diagnostics](health-and-diagnostics.md)

> **Legacy Workflow.** The section [Publication and terminal verification](#publication-and-terminal-verification) describes the legacy code-defined Workflow; the configurable Workflows have no terminal verification.
> See the [current status](../README.md#current-status).

Read the Human Handoff's cause in the orchestrator log `a Work Item moved to Human Handoff` ([application observability](../observability/application.md)) and identify the failed prerequisite or uncertain mutation first.
Omnigrex has no supported administrative command for editing Workflow records, requeueing internal jobs, or taking direct Session control.
Do not manually edit PostgreSQL or retained Session files.

## Recover a blocked Workflow

1. Correct App permissions/access, credentials, exact images, storage, network, provider availability, or repository configuration.
2. Recreate the orchestrator if image, environment, or mounted configuration changed.
3. Run repository doctor until every check passes.
4. Confirm that the Work Item is open.
5. Ask a user to [resume it](../users/human-handoffs.md#resume-the-work), which starts a fresh Workflow Attempt.

Budgets reset without erasing history.
Retained Sessions are reused when their exact image and state remain available.
If coordinated data restoration is necessary, stop automation and use [restore](restore.md) rather than retry against mismatched state.

## Inspect a stuck deployment

Use the installation's selected Compose files:

```sh
docker compose ps
docker compose logs --since 15m orchestrator
docker ps --filter label=io.omnigrex.runtime-process=true \
  --format '{{.ID}} {{.Names}} {{.Status}}'
```

For Microsandbox also use the native inventory constraints in [backup](backup.md#stop-writers) and [backends](backends.md).
Only exact managed identities authorize adoption or cleanup; do not add labels to unrelated containers to make them look managed.

| Symptom | Next check |
| --- | --- |
| No Developer webhook deliveries | App event subscriptions, Recent deliveries, DNS/TLS, proxy logs, firewall, exact path |
| Agents do not see a comment, an edit of the Issue, or a review by a person or a bot | Whether [GitHub collaboration](github-collaboration.md) is or was off, for what happened on the Issue: Omnigrex missed that, so ask its author to repeat it. Otherwise its webhook, such as `issue_comment`, `issues`, or `pull_request_review`, in the Developer App's Recent deliveries: Omnigrex reads these from webhooks alone, so one it missed stays missing until you redeliver it; when GitHub no longer lists it, ask its author to repeat what matters in a new comment or review |
| A message, a question, a Human Handoff notice, or a published plan is missing on the Issue, a Work Item that a Workflow created has no Issue although the one it comes from had one then, or a person's Review [in Omnigrex itself](../reference/repository-configuration.md#acting-in-omnigrex-itself) on the pull request | Whether [GitHub collaboration](github-collaboration.md) was off, for everything but the Review: nothing of that time appears on the Issue later. Otherwise the error `the mirroring of a Work Item gave something up` in the [application log](../observability/application.md), which names the cause; a temporary failure is tried again for about two hours and not logged before |
| Delivery HTTP 401 | Exact match between local and GitHub webhook secrets |
| Readiness fails | PostgreSQL, backend access, protected images/state, compatibility results, healthcheck time budget |
| Missing Runtime Profile image | Provision the exact digest in the selected backend; do not substitute a mutable tag |
| Pi startup timeout | Turn/Session startup observations, working-revision tool installation, startup budget, and overall Turn timeout |
| Repository configuration rejected | Repository owner's [configuration checks](../repository-owners/troubleshooting.md) and operator instruction validation |
| `subscription_auth` or `subscription_quota` | [Inspect and restore subscription access](provider-authentication.md#recover-access), then [resume](../users/human-handoffs.md#resume-the-work) affected Work Items |
| The UI does not open, or says that Omnigrex did not answer | `OMNIGREX_UI_ADDR` is set and the orchestrator was recreated; the proxy is on the network `omnigrex-ui`; status 401 means that the user header is missing or came twice, and 403 that a write came from another origin or, without a proxy, that the address is neither `localhost`, an IP address, nor the host of `OMNIGREX_UI_URL`; see [The Omnigrex UI](omnigrex-ui.md) |
| Pages of the UI update late or say that they do not update by themselves | Whether the proxy buffers or cuts `GET /api/events`; see [another proxy](omnigrex-ui.md#another-proxy) |
| The UI offers no repository for a new Work Item | Whether the Developer App is [installed](github-apps.md#developer-app) there |
| Usage and cost stay empty | Whether the Agent Image [reports usage](omnigrex-ui.md#usage-and-cost) |
| `subscription_configuration` | Selected model/account entitlement, supported direct Responses capabilities, and matching qualified orchestrator/Pi images |

INFO-level `Pi startup readiness started` and `Pi startup readiness completed` include Turn/Session identity, budget, duration, and safe outcome after RPC and durable Session preparation.
They do not identify a particular tool download or prove an uncertain execution stopped.
Doctor's successful shorter probe does not prove real working-revision bootstrap will complete.

## Retained Microsandbox native logs

For SDK failures, first inspect [SDK diagnostics](observability.md#microsandbox-sdk-failures) for the operation and original cause.
Before normal or recovery removal, Omnigrex attempts to copy complete available `runtime.log`, `kernel.log`, `exec.log`, and their positive-integer numeric rotations into:

```text
<OMNIGREX_RUNTIME_STATE_ROOT>/assignment-<participant-id>/runtime-logs/
  <agent-turn-id>-<execution-epoch>/<sha256-of-native-resource-id>/
```

The directory is beside the guest-mounted `runtime-state`, never mounted into the guest.
`archive.json` identifies the execution key, native resource, capture time, and copied/retained/missing/failed file inventory.
Directories are private (`0700`); archived files are private (`0600`) under the orchestrator's UID/GID.
`runtime.log` contains host runtime diagnostics, `kernel.log` the guest kernel console, and `exec.log` raw primary-execution output, not every guest command or the full Session history.
All three are retained without severity filtering or redaction; treat them as sensitive private content.

With your installation's selected Compose files, locate and copy an archive without changing it:

```sh
docker compose exec -T orchestrator find /var/lib/omnigrex/runtime-state -type f -name archive.json
docker compose cp 'orchestrator:/var/lib/omnigrex/runtime-state/assignment-<participant-id>/runtime-logs/<agent-turn-id>-<epoch>/<resource-id-sha256>' ./private-native-logs
```

Replace the angle-bracket placeholders and protect the local destination before sharing any content.
Archives survive environment removal and orchestrator recreation through the existing runtime-state volume and share [Participant retention](retention.md#session-retention).
Only ordinary Agent Turn resources with valid identity receive Participant archives; diagnostic-only and malformed resources do not.

Copying starts after confirmed stop, before native removal, with a five-second per-resource budget capped at half the remaining cleanup deadline to reserve time for removal.
`Microsandbox native log archive incomplete` warns when preservation fails, but archival failure does not block safe cleanup.
Already completed file copies survive retries; partial files are never published as complete logs.
Archive writers serialize per native resource and reclaim abandoned temporary files on retry after an orchestrator crash, without removing another active writer's staging files.
The opened source directory is pinned and revalidated against the exact native identity before copying, rather than trusting a potentially replaced sandbox name.
The copy budget is cooperative: context checks bound lock waits and work between filesystem calls, but cannot interrupt an operating-system write or `Sync` that stalls.
Missing source files are recorded rather than synthesized, and native rotation may already have discarded earlier entries.
There is no live follower: logs internally deleted by failed-create rollback or emitted during native removal may be unavailable.
An absent archive is not a readiness failure, and log contents do not establish stop, flush, or OOM receipts.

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

A definite pre-reservation handoff rejection, including pending human input, has no mutation row or backend effect and does not itself require recovery.
The agent yields by declaring its Stage's `needs_human_input` outcome with `complete_stage`, so that the coordinator delivers that input in a new Turn of the same Agent Session at once.
Unclassified reservation/database failures still require controlled recovery; a later successful tool does not clear earlier ambiguity.

Mutation-recovery diagnostics distinguish `unresolved_mutation_count` (actual UNKNOWN/RECONCILING rows), `successful_verification_count` (selected SUCCEEDED effects requiring verification), and `verification_candidate_count` (their sum).
These counts appear in recovery operation attributes and the exhausted reconciliation job result.
An all-success ledger can still exhaust reconciliation when fresh external-effect verification is unavailable, but does not imply unknown writes.
A successful, correctly scoped local default-branch refresh can complete its historical barrier from its recorded receipt, without refetching or claiming new freshness.
An interrupted refresh remains conservative even if partial refs or packs exist; do not mark it successful or repair its files manually.
This behavior does not continue any business work or authorize production ledger repair.

For `resolve_clarification`, recovery matches the reservation's mutation ID to each interpretation's orchestrator-owned `origin_operation_id`, not just its text or response IDs.
Cancellation before the interpretation commits must leave that operation unresolved even if an identical older interpretation exists.
Historical entries without an origin remain preserved but cannot prove an uncertain operation's effect; normal reconciliation retries or explicit Human Handoff handle missing proof.
Do not assign origins or mark mutations successful by matching historical content.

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
For persistent scope rejection, retain Turn/epoch and mutation identifiers and inspect the publication ledger/recovery outcome before retrying; a compatible orchestrator upgrade is required for deployments that still freeze all reads at the starting head.

## Publication and terminal verification

A later Developer Turn can reuse prior published work only after matching durable mutations and fresh GitHub state for the same Participant.
It starts at the verified head and must explicitly request review; publication alone does not schedule the Reviewer.
An unproven branch, changed head, foreign Participant, or unmatchable commit/legacy marker causes a publication-conflict Human Handoff.
Unreachable Git/GitHub follows bounded infrastructure retry instead of claiming a conflict.
Publication rejects uncommitted work and excludes ignored build artifacts.
An interrupted push that cannot be corroborated is not reconstructed from a later workspace.

If a unique terminal intent succeeded before a lost response or eligible deadline, Omnigrex may accept the Turn after corroboration, retaining the prompt failure in diagnostics.
Explicit cancellation and ineligible terminal endings do not qualify.
Fresh-read failure can defer verification under the durable window without repeating the prompt or mutation.
Recovery proves runtime stop and reconciles mutations before pending verification.

## Pending Agent Turn results

A finished or recovered Agent Turn publishes a technical result on its registered result route, and the coordinator of that route consumes it; until then the Turn keeps its Agent Session excluded from other work.
If delivery of that result keeps failing, the result stays pending and delivery keeps retrying with backoff of at most 15 minutes.
The same holds for the stop of an interrupted Turn's Runtime Process and the reconciliation of its mutations.
When such a Job first exhausts its attempts, the orchestrator logs an error `an irreversible Job of a Turn exhausted its attempts and keeps retrying; a safety report is published` with `job`, `kind` (`result_delivery`, `runtime_stop`, or `mutation_reconciliation`), `turn_request`, `diagnostic`, `work_item`, `attempt`, `activation`, and `stage`, and comments once on the Issue ([decision 0074](../decisions/0074-publish-live-turn-results-for-a-registered-consumer.md)).
The safety report changes neither the Work Item's state nor its labels; the Workflow goes on by itself once a retry of the Job succeeds.
`diagnostic` is the Job's latest failure: correct that cause, such as PostgreSQL, GitHub, Docker, or credential availability, and a later attempt completes the Job without another prompt.
A Job whose Issue was closed meanwhile is reported only in the log, as a warning `an exhausted Job of a Turn that the closure of its subject owns keeps retrying; nothing is reported`.
A safety report that cannot be published is tried again up to eight times with doubling delays, without holding up the reports of other Jobs, and is then dropped with an error `the safety report of an exhausted Job failed for good; the Job keeps retrying without a report`; a missing Issue or permission drops it at once.
Startup refuses a database holding admitted Turns or pending results on a result route that no registered coordinator consumes.
Do not edit Jobs, Turns, or result records to force progress.

## Out-of-memory evidence

`runtime_oom_killed` means Docker confirmed OOM before container removal.
The Turn's technical result carries the OOM evidence, and the coordinator retries the Turn as an infrastructure failure up to `OMNIGREX_INFRASTRUCTURE_RETRY_LIMIT` times before the Human Handoff with cause `TURN_FAILED`.
Inspect the original Turn and retry separately, including bindings, tool calls, and available logs.
EOF or exit 137 alone does not establish OOM, and removal before inspection can leave the cause unknown.
Do not mutate an immutable Runtime Profile to change memory allocation; use the supported [memory setting](retention.md#agent-turn-memory).

## Restart safely

With unchanged configuration and images:

```sh
docker compose restart orchestrator
```

Startup fences stale processes and resumes durable work under retry policy.
Use `docker compose up -d --force-recreate orchestrator` when configuration or images changed.
Inspect logs for private content and identifiers before sharing them; application redaction does not cover every operator-added proxy/platform log.

## Required CI evidence is incomplete

Inspect `required_policy.availability`, `required_policy.failures`, `required_policy.unresolved`, each target's observation failures, and `target_mapping.state` before interpreting results.
A successful empty collection on a continuation is not an empty complete policy.
For `insufficient_permissions`, confirm the exact [App and installation permissions](github-apps.md) and rerun preflight after installation approval.
Retry rate-limited or transient observations after the provider recovers; do not treat them as no requirements.
A protected branch returning inaccessible classic protection remains incomplete even if effective rules were readable.
Unknown required workflow/rule mappings remain unresolved and require direct human interpretation of GitHub policy.
A stale head/base/merge mapping grants no new test-merge diagnostic access; it does not retarget the Reviewer or require rebasing the Change Proposal.
Restart a stale continuation from the first page to observe a coherent current result set.
See the [CI read contract](../reference/ci-evidence.md) for states, bounds and target semantics.

## Default-branch snapshot acquisition

If an agent reports unavailable current-base verification, consult the [snapshot result and recovery contract](../reference/default-branch-snapshots.md#limits-failures-and-recovery).
Do not inject credentials into an active checkout or replace a live Session to bypass acquisition failures.
A stale result needs a new operation identity and local verification of the newly returned pair; ambiguous local installation is not evidence that acquisition succeeded.
Use the existing execution/storage recovery procedures on this page for infrastructure failures, preserving affected workspace evidence before replacement.

## Runtime resource qualification failures

`qualify configured Runtime Profile` now includes the inspected/bound image, platform, and SHA-256 of the expected **canonical resource inventory**, not a hash of guest output or an image digest comparison.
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

For fresh Participants, build and qualify a self-contained image against the selected bundle, then provision the exact qualified digest in the configured backend and coordinate repository image pins using [Runtime Profile upgrades](upgrades.md#runtime-profile-image-change).
No network installation or automatic Pi defaults repair an incompatible image.
For a retained Participant, the error's bound image and inventory are its original expectation, even if production selection has changed.
Restore availability of that exact historical image and canonical ledger contract using the [restore procedure](restore.md); do not delete state, reconstruct a missing inventory from current defaults, or rebind/replace a protected Participant to silence qualification.

## Clarification request rejected without publication

A successful MCP transport with `status: rejected` and `publication: not_applied` means that request did not publish a new question round and is not terminal waiting intent.
A question round is published in the Work Item's conversation; its comment on the Linked Issue follows through [mirroring](../reference/repository-configuration.md#mirroring-to-the-linked-issue), so a missing comment is no sign of a rejected request.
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
These contracts do not authorize production state edits or automatic reactivation of historical Work Items.
