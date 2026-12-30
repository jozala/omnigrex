# Project decision log

Record consequential product, engineering, operations, Workflow, and architectural decisions here.
Use the [decision-record skill](../../.agents/skills/omnigrex-decision-records/SKILL.md) for the writing process and canonical template.
An accepted decision is not a claim that its implementation has shipped; follow its linked plan or issue for delivery status.

## Decisions

| Record | Status | Date |
| --- | --- | --- |
| [0001: Keep a project-wide decision log](0001-keep-a-project-wide-decision-log.md) | Accepted | 2026-10-04 |
| [0002: Use current-deployment agent instructions](0002-use-current-deployment-agent-instructions.md) | Accepted | 2026-10-04 |
| [0003: Separate personality from platform and Workflow guidance](0003-separate-personality-from-platform-and-workflow-guidance.md) | Accepted; mergeability guidance placement amended by [0091](0091-complete-stage-inputs-and-the-resume-context.md) | 2026-10-04 |
| [0004: Publish handoff summaries before continuing](0004-publish-handoff-summaries-before-continuing.md) | Superseded by [0086](0086-hand-off-between-stages-only-through-stage-outcomes.md) | 2026-10-04 |
| [0005: Separate execution backends from coordination](0005-separate-execution-backends-from-coordination.md) | Accepted | 2026-10-07 |
| [0006: Use Pi through an agent-specific adapter](0006-use-pi-through-an-agent-specific-adapter.md) | Accepted | 2026-10-07 |
| [0007: Supply provider API keys through disposable files](0007-supply-provider-api-keys-through-disposable-files.md) | Accepted | 2026-10-07 |
| [0008: Keep workspace capture separate from publication policy](0008-keep-workspace-capture-separate-from-publication-policy.md) | Accepted; later changes noted in the record | 2026-10-07 |
| [0009: Pin Participant images and use working-revision tools](0009-pin-participant-images-and-use-working-revision-tools.md) | Accepted; later changes noted in the record | 2026-10-07 |
| [0010: Seal portable workspace evidence before publication](0010-seal-portable-workspace-evidence-before-publication.md) | Accepted; later changes noted in the record | 2026-10-08 |
| [0011: Bind retained state and validate offline Session archives](0011-bind-retained-state-and-validate-offline-session-archives.md) | Accepted | 2026-10-08 |
| [0012: Qualify repository environments without rebinding Sessions](0012-qualify-repository-environments-without-rebinding-sessions.md) | Accepted | 2026-10-08 |
| [0013: Use the Microsandbox Go SDK and POSIX-faithful local bindings](0013-use-the-microsandbox-go-sdk-and-posix-bindings.md) | Accepted | 2026-10-09 |
| [0014: Own Pi resource loading with a pinned runner](0014-own-pi-resource-loading-with-a-pinned-runner.md) | Accepted | 2026-10-09 |
| [0015: Reserve exact Pi Sessions and replay bounded append-order history](0015-reserve-exact-pi-sessions-and-replay-bounded-history.md) | Accepted | 2026-10-09 |
| [0016: Qualify Pi Agent Turns with existing settlement policy](0016-qualify-pi-turns-with-existing-settlement-policy.md) | Accepted | 2026-10-10 |
| [0017: Bind Pi qualification to backend contracts](0017-bind-pi-qualification-to-backend-contracts.md) | Accepted | 2026-10-10 |
| [0018: Gate Pi publication on both backend deployments](0018-gate-pi-publication-on-both-backend-deployments.md) | Superseded by [0020](0020-finish-pi-only-runtime-and-neutral-outcome-evidence.md); publication gates retained, amended by [0127](0127-publish-main-beside-the-qualifications.md) | 2026-10-11 |
| [0019: Separate Pi startup readiness from ordinary RPC deadlines](0019-separate-pi-startup-readiness-from-rpc-deadlines.md) | Proposed | 2026-10-12 |
| [0020: Finish Pi-only runtime selection and neutral outcome evidence](0020-finish-pi-only-runtime-and-neutral-outcome-evidence.md) | Accepted; later changes noted in the record | 2026-10-13 |
| [0021: Activate from the current Change Proposal](0021-activate-from-current-change-proposal.md) | Accepted; amended by [0108](0108-trigger-stages-by-hand-through-omnigrex-action.md) | 2026-10-04 |
| [0022: Track heads without resuming work](0022-track-heads-without-resuming-work.md) | Accepted; later changes noted in the record | 2026-10-07 |
| [0023: Expose scoped CI failure diagnostics with orchestrator-owned credentials](0023-scoped-ci-failure-diagnostics.md) | Proposed | 2026-10-06 |
| [0024: Establish a clean supported release baseline](0024-establish-a-clean-supported-release-baseline.md) | Accepted | 2026-10-16 |
| [0025: Require current Docker management ownership](0025-require-current-docker-management-ownership.md) | Accepted | 2026-10-17 |
| [0026: Use an image-local Go module source for the development environment](0026-use-an-image-local-go-module-source.md) | Accepted | 2026-10-16 |
| [0027: Use native guest scratch for development Go tests](0027-use-native-scratch-for-development-go-tests.md) | Accepted | 2026-10-16 |
| [0028: Keep an empty domain parent for guest workloads and nested containers](0028-keep-a-domain-parent-for-nested-containers.md) | Accepted | 2026-10-16 |
| [0029: Preserve historical PID budgets and size new Pi Participants for development](0029-preserve-historical-pid-budgets-and-size-new-participants.md) | Accepted; later changes noted in the record | 2026-10-16 |
| [0030: Cache immutable registry documents for offline verification](0030-cache-immutable-registry-documents-for-offline-verification.md) | Accepted | 2026-10-18 |
| [0031: Organize documentation around reader responsibilities](0031-organize-documentation-around-reader-responsibilities.md) | Accepted; amended by [0115](0115-document-current-behavior-only.md) | 2026-10-18 |
| [0032: Own ChatGPT subscription credentials in the orchestrator](0032-own-chatgpt-subscription-credentials-in-the-orchestrator.md) | Accepted | 2026-10-20 |
| [0033: Resolve orchestrator packages from signed distribution repositories](0033-resolve-orchestrator-packages-from-signed-alpine-repositories.md) | Accepted | 2026-10-20 |
| [0034: Preserve Microsandbox failure evidence without changing cleanup policy](0034-microsandbox-diagnostics.md) | Accepted | 2026-10-20 |
| [0036: Aggregate independent CI qualification behind the existing required check](0036-aggregate-parallel-ci-qualification.md) | Accepted; amended by [0105](0105-skip-code-qualification-for-documentation-and-website-pull-requests.md), [0124](0124-run-the-unit-tests-once-in-the-development-image.md), [0126](0126-run-the-microvm-tests-on-two-machines.md), and [0127](0127-publish-main-beside-the-qualifications.md) | 2026-10-21 |
| [0037: Reuse PostgreSQL test processes while isolating databases](0037-reuse-postgres-processes-with-isolated-test-databases.md) | Accepted; amended by [0121](0121-let-store-tests-copy-a-migrated-database.md) | 2026-10-21 |
| [0038: Derive publication read targets without rebinding Turn authority](0038-derive-publication-read-targets-from-the-turn-ledger.md) | Accepted; later changes noted in the record | 2026-10-24 |
| [0039: Project Pi events at the owned RPC subscription](0039-project-pi-control-events.md) | Accepted | 2026-10-25 |
| [0040: Use native Pi compaction within the existing Turn lifecycle](0040-use-native-pi-compaction-within-turn-lifecycle.md) | Accepted | 2026-10-25 |
| [0041: Separate Pi compaction and retry timestamps](0041-separate-pi-compaction-and-retry-timestamps.md) | Accepted | 2026-10-26 |
| [0042: Associate publication at Turn settlement without granting readiness](0042-associate-publication-at-turn-settlement.md) | Accepted; later changes noted in the record | 2026-10-26 |
| [0043: Coordinate Microsandbox payload and catalog upgrades](0043-coordinate-microsandbox-catalog-upgrades.md) | Accepted | 2026-10-25 |
| [0044: Retain bounded provider-failure observations](0044-retain-bounded-provider-failure-observations.md) | Accepted | 2026-10-25 |
| [0045: Enforce hidden per-Turn model-iteration ceilings](0045-enforce-hidden-per-turn-step-budgets.md) | Accepted; later changes noted in the record | 2026-10-24 |
| [0046: Classify telemetry failures without error prose](0046-classify-telemetry-failures-without-error-prose.md) | Accepted; amended by [0104](0104-log-each-failed-telemetry-export-once.md) | 2026-10-28 |
| [0047: Verify CI read provenance independently of review authority](0047-verify-ci-read-provenance.md) | Superseded in part by [0122](0122-verify-ancestor-base-ci-evidence.md); other requirements retained | 2026-10-27 |
| [0048: Retain Participant-local Human Handoff provenance](0048-retain-participant-handoff-provenance.md) | Superseded by [0082](0082-keep-one-participant-per-workflow-and-agent-profile.md) | 2026-10-27 |
| [0049: Gate Reviewer admission on CI completion](0049-gate-reviewer-admission-on-ci-completion.md) | Superseded by [0068](0068-qualify-review-admission-and-bound-ci-repair.md) | 2026-10-27 |
| [0050: Deliver default-branch snapshots as additive Git data](0050-deliver-default-branch-snapshots-as-additive-git-data.md) | Accepted | 2026-10-27 |
| [0051: Exclude execution cleanup without locking Turn leases](0051-exclude-execution-cleanup-without-locking-turn-leases.md) | Accepted | 2026-10-28 |
| [0052: Carry current Human Handoff publication across tracking revisions](0052-carry-current-handoff-publication-across-tracking-revisions.md) | Superseded by [0084](0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md) | 2026-10-28 |
| [0053: Export live budget observations in the orchestrator](0053-export-live-budget-observations-in-the-orchestrator.md) | Accepted; budget handoff counter replaced by [0088](0088-observe-the-configurable-coordinator-by-attempt-state-and-human-handoff.md) | 2026-10-27 |
| [0054: Designate manual pre-1.0 product releases](0054-manual-product-releases.md) | Accepted | 2026-10-30 |
| [0055: Serialize Work Item clarification at Turn boundaries](0055-serialize-work-item-clarification-at-turn-boundaries.md) | Accepted; later changes noted in the record | 2026-11-01 |
| [0056: Bound collaboration prompt projections without truncating history](0056-bound-collaboration-prompt-projections.md) | Accepted | 2026-11-01 |
| [0057: Fence retrieval-only input on durable read coverage](0057-fence-retrieval-only-input-on-durable-read-coverage.md) | Accepted | 2026-11-01 |
| [0058: Retain paired planning checkpoints in collaboration](0058-retain-paired-planning-checkpoints-in-collaboration.md) | Superseded by [0084](0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md) | 2026-11-03 |
| [0059: Return durable checkpoint non-publication as an expected result](0059-return-durable-checkpoint-nonpublication.md) | Superseded by [0084](0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md) and [0076](0076-continue-waiting-activations-in-the-same-session.md) | 2026-11-04 |
| [0060: Publish one Astro website with Starlight documentation](0060-publish-one-astro-website-with-starlight-documentation.md) | Accepted | 2026-11-05 |
| [0061: Confine website publication to a server-owned root](0061-confine-website-publication-to-a-server-owned-root.md) | Accepted | 2026-11-05 |
| [0062: Use permanent short references and explicit agent assessments](0062-use-short-conversation-references-and-explicit-assessments.md) | Accepted; later changes noted in the record | 2026-11-06 |
| [0062: Sample mounted storage without fleet accounting](0062-sample-mounted-storage-without-fleet-accounting.md) | Accepted; series target amended by [0103](0103-count-the-dispatcher-role-in-a-2150-series-target.md) | 2026-11-06 |
| [0063: Observe live tools and temporary filesystems without accounting state](0063-observe-live-runtime-tools-and-temporary-filesystems.md) | Accepted; later changes noted in the record | 2026-11-09 |
| [0064: Select the production Pi bundle explicitly](0064-select-production-pi-bundle-explicitly.md) | Accepted | 2026-11-10 |
| [0065: Distinguish mutation admission from recovery evidence](0065-distinguish-mutation-admission-from-recovery-evidence.md) | Accepted | 2026-11-11 |
| [0066: Return definite resolution rejection as an expected result](0066-return-definite-resolution-rejections.md) | Accepted; later changes noted in the record | 2026-11-10 |
| [0067: Admit exact-plan implementation at the first Developer Turn](0067-admit-exact-plan-implementation-at-the-first-developer-turn.md) | Superseded by [0084](0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md) | 2026-11-14 |
| [0068: Qualify Reviewer admission and bound CI repair](0068-qualify-review-admission-and-bound-ci-repair.md) | Accepted; later changes noted in the record | 2026-11-15 |
| [0069: Project human-input waiting independently of Stage](0069-project-human-input-waiting-independently.md) | Accepted; later changes noted in the record | 2026-11-19 |
| [0070: Distinguish handled request rejection from terminal intent](0070-distinguish-handled-request-rejection-from-terminal-intent.md) | Accepted; later changes noted in the record | 2026-11-19 |
| [0071: Separate Human Handoff communication from authority](0071-separate-handoff-communication-from-authority.md) | Accepted; later changes noted in the record | 2026-11-27 |
| [0072: Exclude host storage writers through their physical lifetime](0072-exclude-host-storage-writers-through-physical-lifetime.md) | Accepted | 2026-11-27 |
| [0073: Fail closed when native image reclamation cannot be qualified](0073-fail-closed-native-image-maintenance.md) | Accepted | 2026-11-27 |
| [0074: Publish live Agent Turn results for a registered result consumer](0074-publish-live-turn-results-for-a-registered-consumer.md) | Accepted; later changes noted in the record | 2026-12-06 |
| [0075: Deliver every Turn result through one consumption path, refuse busy Sessions, and drain cancelled Turns](0075-deliver-every-turn-result-through-one-consumption-path.md) | Accepted; later changes noted in the record | 2026-12-06 |
| [0076: Continue a waiting activation in the same Session, fenced by pending input](0076-continue-waiting-activations-in-the-same-session.md) | Accepted; with [0084](0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md), supersedes [0059](0059-return-durable-checkpoint-nonpublication.md) | 2026-12-09 |
| [0077: End Work Items on Issue close and retry infrastructure failures within a deployment limit](0077-end-work-items-on-issue-close-and-retry-infrastructure-failures.md) | Accepted; closure rule amended by [0099](0099-merge-change-proposals-through-a-github-merge-stage.md); amended by [0110](0110-run-workflows-one-after-another.md) | 2026-12-09 |
| [0078: Own Workflow Definitions in the repository and snapshot them per Attempt](0078-own-workflow-definitions-in-the-repository.md) | Accepted; amended by [0110](0110-run-workflows-one-after-another.md) | 2026-12-10 |
| [0079: Activate Stages only through explicit triggers and `omnigrex_event` signals](0079-activate-stages-only-through-explicit-triggers.md) | Accepted; amended by [0108](0108-trigger-stages-by-hand-through-omnigrex-action.md) and [0109](0109-own-reviews-in-omnigrex.md) | 2026-12-10 |
| [0080: Declare Stage outcomes through `complete_stage` with verified evidence](0080-declare-stage-outcomes-with-verified-evidence.md) | Accepted; amended by [0092](0092-build-the-planner-from-generic-stage-primitives.md), [0093](0093-show-a-stage-output-on-github-through-definition-actions.md), and [0109](0109-own-reviews-in-omnigrex.md); later changes noted in the record | 2026-12-10 |
| [0081: Bind agent Stages to named Agent Profiles](0081-bind-agent-stages-to-named-agent-profiles.md) | Accepted | 2026-12-10 |
| [0082: Keep one Agent Participant per Workflow and Agent Profile](0082-keep-one-participant-per-workflow-and-agent-profile.md) | Accepted; supersedes [0048](0048-retain-participant-handoff-provenance.md) | 2026-12-10 |
| [0083: Own Workflow states in the coordinator and project them on GitHub](0083-own-workflow-states-and-project-them-on-github.md) | Accepted; settings-file part superseded by [0089](0089-declare-state-indicators-in-the-workflow-definition.md); amended by [0093](0093-show-a-stage-output-on-github-through-definition-actions.md) and [0095](0095-show-an-idle-attempt-through-its-own-indicator.md); extended by [0096](0096-let-a-provider-action-kind-own-its-options-and-know-its-try.md); Human Handoff notice and the Change Proposal of an action amended by [0106](0106-own-work-items-in-omnigrex.md) | 2026-12-10 |
| [0084: Cut over to the configurable coordinator by fresh installation on a clean baseline](0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md) | Accepted; supersedes [0052](0052-carry-current-handoff-publication-across-tracking-revisions.md), [0058](0058-retain-paired-planning-checkpoints-in-collaboration.md), [0059](0059-return-durable-checkpoint-nonpublication.md), and [0067](0067-admit-exact-plan-implementation-at-the-first-developer-turn.md) | 2026-12-10 |
| [0085: Reactivate from named finished states and restart dormant Work Items with any reactivating trigger](0085-reactivate-from-named-states-and-restart-dormant-work-items.md) | Accepted; amended by [0110](0110-run-workflows-one-after-another.md) | 2026-12-10 |
| [0086: Hand off between Stages only through Stage outcomes](0086-hand-off-between-stages-only-through-stage-outcomes.md) | Accepted; supersedes [0004](0004-publish-handoff-summaries-before-continuing.md); amended by [0092](0092-build-the-planner-from-generic-stage-primitives.md) | 2026-12-11 |
| [0087: Keep the coordinator core behind a neutral provider boundary](0087-keep-the-coordinator-core-behind-a-neutral-provider-boundary.md) | Accepted; amended by [0106](0106-own-work-items-in-omnigrex.md), [0108](0108-trigger-stages-by-hand-through-omnigrex-action.md), and [0109](0109-own-reviews-in-omnigrex.md) | 2026-12-11 |
| [0088: Observe the configurable coordinator by Attempt state and Human Handoff](0088-observe-the-configurable-coordinator-by-attempt-state-and-human-handoff.md) | Accepted; amends [0053](0053-export-live-budget-observations-in-the-orchestrator.md) | 2026-12-11 |
| [0089: Declare state indicators in the Workflow Definition](0089-declare-state-indicators-in-the-workflow-definition.md) | Accepted; supersedes the settings-file part of [0083](0083-own-workflow-states-and-project-them-on-github.md); amended by [0095](0095-show-an-idle-attempt-through-its-own-indicator.md) | 2026-12-11 |
| [0090: Record the Agent Profile content hash per Turn instead of its canonical configuration](0090-record-the-agent-profile-content-hash-per-turn.md) | Accepted; amends ADR 0011 and [0081](0081-bind-agent-stages-to-named-agent-profiles.md) | 2026-12-11 |
| [0091: Inline bounded Stage inputs and the resume context, and keep Stage-independent guidance in the Roles](0091-complete-stage-inputs-and-the-resume-context.md) | Accepted; amends [0003](0003-separate-personality-from-platform-and-workflow-guidance.md); comment filter clause and Issue body bound superseded by [0094](0094-inline-every-issue-comment-with-its-author-and-kind.md); amended by [0108](0108-trigger-stages-by-hand-through-omnigrex-action.md) and [0109](0109-own-reviews-in-omnigrex.md) | 2026-12-12 |
| [0092: Build the Planner from generic Stage primitives](0092-build-the-planner-from-generic-stage-primitives.md) | Accepted; amends [0080](0080-declare-stage-outcomes-with-verified-evidence.md) and [0086](0086-hand-off-between-stages-only-through-stage-outcomes.md) | 2026-12-15 |
| [0093: Show a Stage output on GitHub through Definition actions](0093-show-a-stage-output-on-github-through-definition-actions.md) | Accepted; amends [0080](0080-declare-stage-outcomes-with-verified-evidence.md) and [0083](0083-own-workflow-states-and-project-them-on-github.md); later changes noted in the record | 2026-12-15 |
| [0094: Inline every Issue comment with its author and kind](0094-inline-every-issue-comment-with-its-author-and-kind.md) | Accepted; supersedes the comment filter clause and the Issue body bound of [0091](0091-complete-stage-inputs-and-the-resume-context.md); amended by [0107](0107-store-the-work-item-conversation.md) | 2026-12-15 |
| [0095: Show an idle Attempt through its own indicator](0095-show-an-idle-attempt-through-its-own-indicator.md) | Accepted; amends [0083](0083-own-workflow-states-and-project-them-on-github.md) and [0089](0089-declare-state-indicators-in-the-workflow-definition.md) | 2026-12-15 |
| [0096: Let a provider action kind own its options and know its try](0096-let-a-provider-action-kind-own-its-options-and-know-its-try.md) | Accepted; extends [0083](0083-own-workflow-states-and-project-them-on-github.md); later changes noted in the record | 2026-12-15 |
| [0097: Let a Dispatcher start Work Items that the started Workflow admits](0097-let-a-dispatcher-start-work-items-that-the-started-workflow-admits.md) | Accepted; extends [0093](0093-show-a-stage-output-on-github-through-definition-actions.md); later changes noted in the record | 2026-12-20 |
| [0098: Report to the Source Work Item through events and route exhausted budgets](0098-report-to-the-source-work-item-through-events.md) | Accepted; extends [0086](0086-hand-off-between-stages-only-through-stage-outcomes.md) and amends the hook rules of [0083](0083-own-workflow-states-and-project-them-on-github.md) | 2026-12-20 |
| [0099: Merge Change Proposals through a `github_merge` Stage](0099-merge-change-proposals-through-a-github-merge-stage.md) | Accepted; amends [0077](0077-end-work-items-on-issue-close-and-retry-infrastructure-failures.md); amended by [0110](0110-run-workflows-one-after-another.md); later changes noted in the record | 2026-12-20 |
| [0100: Pin plans by reference and read them through `get_plan`](0100-pin-plans-by-reference-and-read-them-through-get-plan.md) | Accepted; later changes noted in the record | 2026-12-20 |
| [0101: Publish Omnigrex-held plans through Side Pull Requests](0101-publish-omnigrex-held-plans-through-side-pull-requests.md) | Accepted; branch renamed to `omnigrex/publish/w-<n>/<stage>` by [0106](0106-own-work-items-in-omnigrex.md); later changes noted in the record | 2026-12-20 |
| [0102: Deliver a milestone through a Dispatcher and accept it by its Planner](0102-deliver-a-milestone-through-a-dispatcher-and-accept-it-by-its-planner.md) | Accepted | 2026-12-20 |
| [0103: Count the Dispatcher Role in a 2150-series target](0103-count-the-dispatcher-role-in-a-2150-series-target.md) | Accepted; amends the series target of [0062](0062-sample-mounted-storage-without-fleet-accounting.md); later changes noted in the record | 2026-12-21 |
| [0104: Log each failed telemetry export once](0104-log-each-failed-telemetry-export-once.md) | Accepted; amends [0046](0046-classify-telemetry-failures-without-error-prose.md); amended by [0113](0113-drop-the-metric-readers-own-shutdown-cancellation.md) | 2026-12-22 |
| [0105: Skip code qualification for documentation and website Pull Requests](0105-skip-code-qualification-for-documentation-and-website-pull-requests.md) | Accepted; amends [0036](0036-aggregate-parallel-ci-qualification.md) | 2026-12-22 |
| [0106: Own Work Items in Omnigrex and mirror them on an optional Linked Issue](0106-own-work-items-in-omnigrex.md) | Accepted; amends [0083](0083-own-workflow-states-and-project-them-on-github.md) and [0087](0087-keep-the-coordinator-core-behind-a-neutral-provider-boundary.md) and supersedes ADR 0001 in part; the offered repositories amended by [0117](0117-limit-the-github-accounts-of-an-installation.md); later changes noted in the record | 2026-12-23 |
| [0107: Store the Work Item conversation and build prompts from it](0107-store-the-work-item-conversation.md) | Accepted; amends [0094](0094-inline-every-issue-comment-with-its-author-and-kind.md); later changes noted in the record | 2026-12-23 |
| [0108: Trigger Stages by hand through one `omnigrex_action`](0108-trigger-stages-by-hand-through-omnigrex-action.md) | Accepted; amends [0021](0021-activate-from-current-change-proposal.md), [0079](0079-activate-stages-only-through-explicit-triggers.md), [0087](0087-keep-the-coordinator-core-behind-a-neutral-provider-boundary.md), and [0091](0091-complete-stage-inputs-and-the-resume-context.md); later changes noted in the record | 2026-12-23 |
| [0109: Own Reviews in Omnigrex](0109-own-reviews-in-omnigrex.md) | Accepted; amends [0079](0079-activate-stages-only-through-explicit-triggers.md), [0080](0080-declare-stage-outcomes-with-verified-evidence.md), [0087](0087-keep-the-coordinator-core-behind-a-neutral-provider-boundary.md), and [0091](0091-complete-stage-inputs-and-the-resume-context.md); later changes noted in the record | 2026-12-23 |
| [0110: Run Workflows one after another on a Work Item and close it after a merge](0110-run-workflows-one-after-another.md) | Accepted; amends [0077](0077-end-work-items-on-issue-close-and-retry-infrastructure-failures.md), [0078](0078-own-workflow-definitions-in-the-repository.md), [0085](0085-reactivate-from-named-states-and-restart-dormant-work-items.md), and [0099](0099-merge-change-proposals-through-a-github-merge-stage.md); later changes noted in the record | 2026-12-23 |
| [0111: Serve a REST API and the UI from the orchestrator behind an authentication proxy](0111-serve-the-ui-behind-an-authentication-proxy.md) | Accepted; later changes noted in the record | 2026-12-23 |
| [0112: Store model usage per Turn](0112-store-model-usage-per-turn.md) | Accepted; amends [0039](0039-project-pi-control-events.md); later changes noted in the record | 2026-12-23 |
| [0113: Drop the metric reader's own shutdown cancellation](0113-drop-the-metric-readers-own-shutdown-cancellation.md) | Accepted; amends [0104](0104-log-each-failed-telemetry-export-once.md) | 2026-12-23 |
| [0114: Show agents the refusals of Omnigrex](0114-show-agents-the-refusals-of-omnigrex.md) | Accepted | 2026-12-26 |
| [0115: Document current behavior only](0115-document-current-behavior-only.md) | Accepted; amends [0031](0031-organize-documentation-around-reader-responsibilities.md) | 2026-12-27 |
| [0116: Prepare an installation with a script of the release](0116-prepare-an-installation-with-a-script-of-the-release.md) | Accepted | 2026-12-27 |
| [0117: Limit the GitHub accounts of an installation](0117-limit-the-github-accounts-of-an-installation.md) | Accepted; amends [0106](0106-own-work-items-in-omnigrex.md) | 2026-12-27 |
| [0118: Build the UI from a design system on shadcn/ui](0118-build-the-ui-from-a-design-system-on-shadcn.md) | Accepted | 2026-12-27 |
| [0119: Show what needs a person on Home](0119-show-what-needs-a-person-on-home.md) | Accepted | 2026-12-27 |
| [0120: Check only the environment in the development smoke](0120-check-only-the-environment-in-the-development-smoke.md) | Accepted | 2026-12-28 |
| [0121: Let store tests copy a migrated database](0121-let-store-tests-copy-a-migrated-database.md) | Accepted; amends [0037](0037-reuse-postgres-processes-with-isolated-test-databases.md) | 2026-12-28 |
| [0122: Verify ancestor-base CI evidence through the shared verifier](0122-verify-ancestor-base-ci-evidence.md) | Accepted; supersedes the exact-tip clause of [0047](0047-verify-ci-read-provenance.md) | 2026-12-28 |
| [0123: Let only pull requests reuse what main compiled](0123-let-only-pull-requests-reuse-what-main-compiled.md) | Accepted | 2026-12-28 |
| [0124: Run the unit tests once, in the development image](0124-run-the-unit-tests-once-in-the-development-image.md) | Accepted; amends [0036](0036-aggregate-parallel-ci-qualification.md); amended by [0126](0126-run-the-microvm-tests-on-two-machines.md) | 2026-12-28 |
| [0125: Run the UI checks in their own job](0125-run-the-ui-checks-in-their-own-job.md) | Superseded by [0126](0126-run-the-microvm-tests-on-two-machines.md) | 2026-12-28 |
| [0126: Run the microVM tests on two machines](0126-run-the-microvm-tests-on-two-machines.md) | Accepted; supersedes [0125](0125-run-the-ui-checks-in-their-own-job.md); amends [0036](0036-aggregate-parallel-ci-qualification.md) and [0124](0124-run-the-unit-tests-once-in-the-development-image.md) | 2026-12-28 |
| [0127: Publish main beside the qualifications](0127-publish-main-beside-the-qualifications.md) | Accepted; amends [0018](0018-gate-pi-publication-on-both-backend-deployments.md) and [0036](0036-aggregate-parallel-ci-qualification.md) | 2026-12-28 |
| [0128: Run function-level dead-code analysis on demand locally](0128-run-function-deadcode-analysis-on-demand.md) | Accepted | 2026-12-29 |
| [0129: Display Stage results by their declared outcome kind](0129-display-stage-results-by-outcome-kind.md) | Accepted | 2026-12-28 |

## Architectural decision records

These earlier records keep their own numbers.
New decisions use the log above; do not copy an existing record into it.

| Record | Status |
| --- | --- |
| [ADR 0001: Separate visible Workflow and execution state](../adr/0001-separate-visible-workflow-and-execution-state.md) | Accepted; superseded in part by [0106](0106-own-work-items-in-omnigrex.md); later changes to Stage Assignments noted in the record |
| [ADR 0002: Runtime protocol boundary](../adr/0002-use-acp-as-the-agent-runtime-boundary.md) | Superseded by [decision 0006](0006-use-pi-through-an-agent-specific-adapter.md) |
| [ADR 0003: Orchestrator owns session control](../adr/0003-orchestrator-owns-session-control.md) | Accepted; later changes to Stage Assignments and the human-control owner noted in the record |
| [ADR 0004: Mediate agent capabilities through MCP](../adr/0004-mediate-agent-capabilities-through-mcp.md) | Accepted |
| [ADR 0005: Use separate Developer and Reviewer GitHub Apps](../adr/0005-use-separate-developer-and-reviewer-github-apps.md) | Accepted |
| [ADR 0006: Control Docker directly from the orchestrator](../adr/0006-control-docker-directly-from-the-orchestrator.md) | Superseded by [decision 0005](0005-separate-execution-backends-from-coordination.md) |
| [ADR 0007: Use code-defined Workflow Definitions and durable Attempt Stages](../adr/0007-use-code-defined-workflow-definitions-and-durable-attempt-stages.md) | Superseded by [decision 0078](0078-own-workflow-definitions-in-the-repository.md); its reducer-injection clause was earlier superseded for Agent Turn results by [decision 0074](0074-publish-live-turn-results-for-a-registered-consumer.md) |
| [ADR 0008: Separate Stage Assignments from Agent Participants](../adr/0008-separate-stage-assignments-from-agent-participants.md) | Stage Assignment and Assignment Generation parts superseded by [decision 0082](0082-keep-one-participant-per-workflow-and-agent-profile.md) |
| [ADR 0009: Select GitHub App credentials by operation](../adr/0009-select-github-app-credentials-by-operation.md) | Accepted |
| [ADR 0010: Use one provider credential bundle before proxy mediation](../adr/0010-use-one-provider-credential-bundle-before-proxy-mediation.md) | Superseded by [decision 0007](0007-supply-provider-api-keys-through-disposable-files.md) |
| [ADR 0011: Discover repository Agent Profiles and select separately](../adr/0011-discover-repository-agent-profiles-and-select-separately.md) | Singleton selector superseded by [decision 0081](0081-bind-agent-stages-to-named-agent-profiles.md); Turn provenance amended by [decision 0090](0090-record-the-agent-profile-content-hash-per-turn.md); a Profile whose Role no Stage references no longer fails discovery |
| [ADR 0012: Load repository skills from the current checkout](../adr/0012-load-repository-skills-from-the-current-checkout.md) | Accepted |
