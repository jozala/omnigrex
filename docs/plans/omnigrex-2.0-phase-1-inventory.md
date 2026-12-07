# Omnigrex 2.0 phase one: behavior coverage map and lifecycle inventory

## Status and purpose

This document is the delivery record of slice S1 "Safety net and inventory" of the phase-one execution-platform plan (`omnigrex-2.0-phase-1-execution-platform.md`, sections 9, 10 WP1, and 11.1).
It maps every legacy behavior listed in section 11.1 to the named tests that protect it, records the gap tests added by S1, inventories every legacy reducer and settlement-policy call and every `role.PolicyCatalog` use on lifecycle paths, and proposes the minimal shared contracts that S3 and S5 both need.
Line references describe the S1 baseline (`main` at `1341bb9`) and must be rechecked after edits.
Boundary scenarios for the new result protocol (live result delivery, recovery publication, pending-result closure, duplicate delivery, delivery exhaustion) are not part of S1; they are the red tests of S6 to S8.
Later slices record their progress in the Slice column of sections 3 and 4.
Section 6 is the lifecycle acknowledgment audit of slice S11 (WP6); its line references describe `main` at `07b7ef7`.

## 1. Behavior coverage map

Test names are `package: TestName` or `package: TestName/subtest`.
`store` means `internal/store` integration tests (`-tags=integration`, run by `mise run test-integration`).
`workflow`, `workflowaction`, `collaboration`, and `agentturn` are unit tests run by `mise run check`.
`Pi gate` means a test that runs only under `mise run test-pi-workflow` or `mise run test-pi-recovery`.

### 1.1 Direct activation through accepted review

An `omnigrex:run` trigger starts implementation directly, the Developer hands off a Change Proposal, and an accepted Reviewer approval makes the Workflow `PR_READY`.

| Step | Tests |
| --- | --- |
| Trigger creates the first Workflow and Attempt | `store: TestCompleteWebhookTransitionCreatesFirstWorkflowWithoutConcreteAssignments`, `store: TestConcurrentFirstTriggersCreateOnlyOneActiveAttempt`, `workflow: TestTriggerEmitsDeclarativeDeveloperIntentWithoutAllocatingTurn` |
| Pull Request label activation | `store: TestPRActivationResolvesAssociatedIssue`, `store: TestPRActivationMatchesIssueReactivationFromNeedsHuman`, `store: TestPRActivationPreservesHead` |
| Developer handoff to Reviewer | `store: TestSettleAgentTurnDurableBoundary/Developer_initial_Pull_Request_transitions_to_Reviewing_and_is_idempotent`, `store: TestPromptEOFAfterDurableDeveloperHandoffSchedulesReviewerWithoutRetry`, `store: TestTerminalCorroborationWorkerSettlesOriginalDeveloperWithoutAnotherPrompt`, `workflow: TestDeveloperOutcomeWithChangeProposalEnqueuesReviewerIntent` |
| Accepted approval to `PR_READY` | `store: TestSettleAgentTurnDurableBoundary/Reviewer_approval_stores_ready_head_and_settlement_review_provenance`, `store: TestExecutionWorkerSettlesReviewerTurnWithRefreshedCredential/approve`, `store: TestGatewaySignedReviewerReviewReconcilesToWorkflowOutcome`, `store: TestTerminalCorroborationWorkerAcceptsExistingReviewerReviewOnce`, `workflow: TestAcceptedApprovalSetsReadyForSHA` |
| Complete chain through a real Runtime Process | Pi gate `store: TestPiControlledWorkflow/ci-repair` (trigger to `PR_READY`), `store: TestPiControlledWorkflow/no-pr-target` |

### 1.2 Changes requested and Developer continuation

| Step | Tests |
| --- | --- |
| Requested changes consume the review budget and queue the Developer | `store: TestSettleAgentTurnDurableBoundary/requested_changes_consumes_budget_and_creates_Developer_successor`, `store: TestExecutionWorkerSettlesReviewerTurnWithRefreshedCredential/request_changes`, `workflow: TestAcceptedChangesRequestReturnsToDeveloper` |
| Continuation reuses the Developer Participant and retained Session | `store: TestWaitingDeveloperContinuesAfterReviewerOnlyAttempts`, `store: TestStageAssignmentsReuseParticipantAndSessionForSameProfile`, `store: TestPrepareAgentTurnReusesReturningAndRetainedSessionsAndReplacesNewGeneration` |
| Review-cycle exhaustion | `workflow: TestThirdAcceptedChangesRequestCreatesHumanHandoff`, `workflow: TestSynchronizationAfterThirdReviewClearsReadinessAndCreatesHumanHandoff` |

### 1.3 Stale review without consuming the accepted-review budget

| Step | Tests |
| --- | --- |
| Stale head at settlement | `store: TestSettleAgentTurnDurableBoundary/stale_review_head_does_not_consume_budget`, `workflow: TestStaleHeadReviewIsAppliedWithoutConsumingReviewUsage`, `workflow: TestPendingSynchronizedHeadMakesReviewStaleWithoutConsumingBudget` |
| Same head is not stale | `store: TestSettleAgentTurnDurableBoundary/same-head_review_webhook_does_not_make_settlement_stale`, `workflow: TestSameHeadPendingSynchronizationDoesNotMakeReviewStale` |
| Review observation without an active Turn | `store: TestReviewObservationWithoutActiveTurnIsUnrelatedWithoutConsumingBudget`, `workflow: TestReviewWebhookWithoutActiveTurnIsUnrelated` |
| Revalidation does not consume another cycle | `store: TestTerminalReviewerRevalidationAfterHumanTriggerCountsOneCycle`, `workflow: TestPreviouslyAcceptedReviewRevalidationDoesNotConsumeAnotherCycle` |

### 1.4 CI wait with no Reviewer allocation, failure repair, successful reset, and exhaustion

| Step | Tests |
| --- | --- |
| No Reviewer Turn without CI admission | `store: TestReviewerAllocationRequiresOrchestratorAdmission` |
| CI wait, shared observer, deadline | `store: TestReviewGateSharedObserverPersistsAndFencesTargets`, `store: TestReviewGateTimeoutAndImmediateUseActualPromptContext`, `store: TestReviewAdmissionRetryReusesSnapshotAndDeadline`, `store: TestReviewGateRetriesUnavailableDiscoveryThenFreezesInventory`, `store: TestReviewGateLaggingPRBaseWithSuccessfulHeadChecks` |
| Failure repair routes one Developer successor and one charge | `store: TestCIRepairRoutingCommitsOneSuccessorAndCharge/0`, `store: TestCIRepairRoutingCommitsOneSuccessorAndCharge/2`, `store: TestCIRepairConcurrentObserversCommitOnce`, `store: TestCIAdmissionRejectsOlderObservationAndLegacyRelease` |
| Successful reset only at allocation | `store: TestCIAdmissionResetOnlyOnLiteralSuccessAtAllocation` |
| Exhaustion creates a Human Handoff | `store: TestCIRepairRoutingCommitsOneSuccessorAndCharge/3`, `workflow: TestCIAdmissionRepairBudgetIsSeparateFromReviewCycles` |
| Stopped work cannot be reactivated | `store: TestCIRepairCannotReactivateStoppedWork`, `store: TestReviewAdmissionCoalescesSynchronizationAndCancelsOnClosure` |
| Complete chain | Pi gate `store: TestPiControlledWorkflow/ci-repair` |

### 1.5 Planning confirmation versus exact implementation authorization

| Step | Tests |
| --- | --- |
| Planning-only entry, confirmation, `PLAN_READY` | `workflow: TestPlanningOnlyEntryWaitingCompletionAndClosure`, `collaboration: TestPlanningConfirmationAndFinalInputFences`, `collaboration: TestMaterialRevisionNeedsRenewedConfirmation`, Pi gate `store: TestPiControlledWorkflow/planning` |
| Implementation requires exact, validated authorization | `workflow: TestImplementationQueueRequiresValidatedAuthorizationAndPreservesBudgetUntilAdmission`, `collaboration: TestUnpublishedAndUnauthorizedCannotAuthorize`, `store: TestImplementationAcceptedPairRequiresCompleteLosslessDelivery`, `store: TestImplementationFreshConsentQueuesDespiteEarlierAssessment` |
| One implementation start boundary | `store: TestImplementationClosureAndFirstAdmissionHaveOneStartBoundary`, `store: TestImplementationAdmissionSerializesWithdrawalSteeringAndRestart` |
| Planning recovery | `store: TestPlanningRecordedTerminalRecovery`, `store: TestPlanningNonPublicationRecovery`, `store: TestInitialPlanningPreparationSupportsOriginalReadAndCheckpoint` |

### 1.6 Late human input, withdrawal, and planning reopening

| Step | Tests |
| --- | --- |
| Late input fences a handoff or settlement | `store: TestHumanInputAcceptedBeforeStageCommitFencesSuccessfulHandoff`, `store: TestHumanSteeringRoutesAfterCommittedStageBeforeParticipantAllocation`, `store: TestRetrievalOnlyInputFencesHandoffUntilEveryChunkIsRecorded`, `store: TestLateSteeringRejectedReviewYieldsAndDeliversToRetainedSession` |
| Withdrawal | `store: TestImplementationWithdrawalBeforeAdmissionRequiresFreshConsentButNotNewDocuments`, `store: TestImplementationLateWithdrawalDoesNotCancelNewerQueuedConsent`, `store: TestImplementationUnusedWithdrawalDuringPreparationHumanHandoff`, `collaboration: TestDelayedEarlierAuthorizationCannotUndoWithdrawal`, `collaboration: TestQualifiedWithdrawalAndRenewedExactConfirmation` |
| Planning reopening | `store: TestImplementationAdmissionSerializesWithdrawalSteeringAndRestart/steer-1`, `store: TestImplementationRepositoryMovementReopensValidationWithoutRevokingGrant`, `store: TestPlanningRetrySurvivesDeferredReopenedEvent`, `workflow: TestCompletedPlanningOperationalRecoveryDoesNotReopenDiscovery` |

### 1.7 Clarification and continuation in the retained Session

| Step | Tests |
| --- | --- |
| Durable clarification wait and input fences | `store: TestClarificationDurableWaitAndInputFences`, `store: TestKnownFailedQuestionPublicationDoesNotStrandClarificationRecovery`, `store: TestRequestRejectionGatewayConversationAndCorrection` |
| Answer continues in the same Participant and Session | `store: TestHumanInputPresentationRacesRetainContinuation`, `store: TestRetrievalOnlyInputAlsoFencesSettlementAndReachesRetainedSession`, `store: TestLateSteeringRejectedReviewYieldsAndDeliversToRetainedSession` |
| Clarification recovery | `store: TestClarificationRecordedPromptRecovery`, `store: TestClarificationRevalidationAfterExplicitHumanHandoffRecovery`, `store: TestClarificationResolutionRecoveryRequiresThisOperationsEffect`, Pi gate `store: TestPiFailureRecovery/clarification-restart` |

### 1.8 Cancellation and closure while execution or mutation recovery is pending

| Step | Tests |
| --- | --- |
| Closure of a live Turn waits for stop and mutation acknowledgments | `store: TestClosureSettlementWaitsForStopAndMutationAcknowledgements`, `store: TestIssueClosureClosesMutationAdmissionBeforeEnqueuingStop`, `store: TestPendingIssueClosureReusesExistingStopJob`, `store: TestPhaseNineCloseActiveTurnSurvivesStopAndSettlementProcessLoss` |
| Closure cancels pending corroboration after recovery | `store: TestIssueClosureCancelsRecoveredPendingTurnWithFailedExecutionJob`, `store: TestIssueClosureCancelsPendingTerminalCorroboration` |
| Closure transition during pending expired-execution recovery (stop or mutation barrier unacknowledged) | **Gap test added by S1:** `store: TestIssueClosureDuringPendingExecutionRecoveryKeepsRecoveryBarriersThroughClosureTransition` (see section 2) |
| Closure settlement, recovery acknowledgment, collection, and reopen after closure during pending expired-execution recovery (fixed by S1b, section 2.1) | `store: TestClosureSettlementWaitsForPendingExecutionRecoveryAndRecoveryRetiresWithoutReduction`, `store: TestRecoveryAcknowledgedAfterOldOrderClosureRetiresWithoutReduction`, `store: TestMutationReconciliationExhaustionDuringClosureRetiresRecoveryWithoutHandoff`, `store: TestAssignmentCollectionWaitsForPendingExecutionRecovery`, `store: TestReopenAfterClosureRetiredExecutionRecoveryPreparesNewTurn`, `store: TestStopWorkerRetiresExecutionRecoveryDuringClosureWithoutExiting`, `store: TestRecoveryAcknowledgedAfterOldOrderClosureAndReopenRetiresWithoutReduction`, `store: TestAssignmentCollectionRecoveryWaitPreservesFailureBudget` |
| Human Session control (cancellation of automation) during pending expired-execution recovery | **Gap test added by S1:** `store: TestHumanSessionControlWaitsForPendingExecutionRecovery` (see section 2) |
| Closure workers and their failure budgets | `workflowaction: TestClosureSettlementWorkerReconcilesUnknownSuccessAndFailureBeforeCompletion`, `workflowaction: TestClosureStopWorkerDoesNotAcknowledgeAfterFenceLoss`, `store: TestClosureSettlementWaitsDoNotConsumeFailureBudget`, `store: TestClosureStopFailureExhaustionPublishesOnceAndCleanupRecovers` |
| Cancellation of preparation, review admission, and human control of a settled Session | `store: TestClosureSettlementCancelsInitialPreparationWithoutCreatingEmptyRetention`, `store: TestReviewAdmissionCoalescesSynchronizationAndCancelsOnClosure`, `store: TestFakeHumanControllerFencesAutomationDrainsMutationsAndReturnsControl`, `workflow: TestReopenWhileClosingCancelsClosureAndSettlesDormantWithoutRetention` |

### 1.9 Duplicate event or result delivery and failed external actions

| Step | Tests |
| --- | --- |
| Duplicate webhook and normalized event delivery | `store: TestInsertWebhookDeliveryDeduplicatesDeliveryID`, `store: TestApplyNextPendingNormalizedEventAppliesHistoricalEventOnce`, `store: TestPRActivationDuplicateDeliveryIsIdempotent`, `store: TestSettleAgentTurnDurableBoundary/same-head_synchronization_redelivery_terminalizes_as_duplicate`, `workflow: TestDuplicateOutOfOrderUnrelatedAndIllegalEvents`, `workflow: TestReviewDeduplicatesByDurableIDAndRejectsConflictingContent` |
| Duplicate or replayed result | `store: TestSettleAgentTurnDurableBoundary/Developer_initial_Pull_Request_transitions_to_Reviewing_and_is_idempotent`, `store: TestPhaseNineSettlementCommitResponseLossDoesNotRecoverOrDuplicateSuccessor`, `store: TestConcurrentStopAcknowledgementAndRecoveryCompletionAreSingleAndIdempotent`, `store: TestConcurrentSucceededMutationVerificationRunsOnce`, `store: TestPendingEventCausalReplayIsSerializedAcrossStores` |
| Failed external actions retry and exhaust once | `store: TestWorkflowGitHubEffectFailureRetriesDurably`, `store: TestWorkflowGitHubEffectExhaustionWaitsForTurnMutationAndSuccessorBeforeOneHandoff`, `store: TestWorkflowGitHubEffectFinalLeaseExpiryCreatesHumanHandoff`, `store: TestPendingEventReconciliationFailureRetriesThenAtomicallyCreatesHumanHandoff`, `store: TestApplyNextPendingNormalizedEventExhaustsTransientFailuresAndUnblocksInbox`, `store: TestSettleAgentTurnDurableBoundary/action_failure_rolls_back_proposal_workflow_settlement_and_finalization`, `workflowaction: TestFailureWorkerProcessesAtomicEscalation` |
| Failed recovery effects | `store: TestRecoverySettlementExhaustsInfrastructureBudgetIntoHumanHandoff`, `store: TestSucceededMutationVerificationExhaustsIntoHumanHandoffWithoutRetry`, `store: TestTerminalCorroborationExhaustionHandsOffWithoutAgentRetry`, Pi gate `store: TestPiFailureRecovery` |

### 1.10 How existing tests drive settlement

S6 removes the live `SettleAgentTurn` call from the execution worker, so the safety net must distinguish two kinds of existing tests.
API-level tests call `store.SettleAgentTurn` directly with a hand-built observation: 65 call sites in 22 `internal/store` integration test files, including most of sections 1.1 to 1.3, 1.6, and 1.7.
Worker-driven tests reach settlement through the execution worker (`turnexecution.ExecutionWorker` since S9), terminal corroboration, or the recovery workers: `TestExecutionWorkerSettlesReviewerTurnWithRefreshedCredential`, `TestTerminalCorroborationWorker*`, `TestAgentTurnMutationReconciliationWorkerSeams`, the `TestPhaseNine*` matrix, and the Pi gates.
Some tests, such as `TestPromptEOFAfterDurableDeveloperHandoffSchedulesReviewerWithoutRetry`, use the real outcome reconciler but still settle through the API.
S6 must keep each API-level expectation by routing it through the new result-consumer transaction rather than deleting it with the old call.
S6 did so with the helpers in `internal/store/live_result_reroute_integration_test.go`, which publish the technical result, claim its result-ready job, and consume it or hand it to corroboration under that delivery lease.
Worker-driven tests run the execution worker and then the legacy result consumer.

## 2. Gaps and S1 gap tests

Two parts of one listed behavior, "cancellation or closure while execution or mutation recovery is pending", lacked coverage.
Existing closure tests cover a live Turn (`TestClosureSettlementWaitsForStopAndMutationAcknowledgements`) and a Turn whose recovery barriers were already acknowledged (`TestIssueClosureCancelsRecoveredPendingTurnWithFailedExecutionJob`), but not closure between `RecoverExpiredAgentTurn` and the stop or mutation-reconciliation acknowledgment.
The unsettled-recovery guard in `TransferAgentSessionControl` (`internal/store/preparation.go:937-947`) was never exercised; `TestTerminalReviewerRevalidationAfterHumanTriggerCountsOneCycle` stops at the earlier pending-revalidation guard (`:925-935`).

S1 adds two characterization tests in `internal/store/closure_recovery_integration_test.go`, sharing the fixture `fenceExpiredDeveloperTurn`.

`TestIssueClosureDuringPendingExecutionRecoveryKeepsRecoveryBarriersThroughClosureTransition` covers three states: stop pending, stop and mutation reconciliation pending, and mutation reconciliation pending after the stop was acknowledged.
It asserts only what holds through the closure transition and what every later slice must keep: the Workflow enters `CLOSING`, the Turn stays inactive with its recovery barrier unsettled, closure fabricates no stop evidence, the uncertain mutation stays `UNKNOWN`, the recovery jobs stay available, and no settlement, preparation job, other Turn, or infrastructure-budget charge exists.
It deliberately stops before closure settlement and the later recovery acknowledgments, because that continuation is defective today (section 2.1) and must not be pinned as expected behavior.

`TestHumanSessionControlWaitsForPendingExecutionRecovery` covers the stop-pending state and the mutation-pending-after-stop state.
It first proves that no active Turn and no pending terminal revalidation exist, so the earlier guards cannot answer, and then asserts that a transfer to human control returns `ErrAgentTurnRecoveryUnsettled` and leaves the Session owner and control revision unchanged.
Disabling the guard makes both subtests fail (the first transfer succeeds, the second reaches the later mutation guard), so the test exercises exactly that branch.

### 2.1 Defect found: closure during pending recovery can stall or crash the process

Characterization and code reading of closure during pending expired-execution recovery show the following current behavior.

1. Recovery acknowledgments fail while the Workflow is still `CLOSING`.
   `settleAgentTurnRecoveryTx` reduces a `TurnSettledEvent`, which is illegal in `CLOSING` (`internal/workflow/validation.go:265-266`), so `AcknowledgeRecoveredRuntimeStopped` without unsettled mutations and `CompleteAgentTurnMutationReconciliation` both return `ErrAgentTurnSettlementRejected` (disposition `ILLEGAL`) and roll back the acknowledgment.
   `AgentTurnMutationReconciliationExhausted` is also illegal in `CLOSING` (`:285-286`), so mutation-reconciliation exhaustion fails its decision validation and returns `ErrAgentTurnRecoveryFenceLost` (`internal/store/mutation_recovery.go:423-428`).
2. Closure settlement does not wait for the recovery barriers.
   `RecoverExpiredAgentTurn` deactivates the Turn, so the closure barrier has no source Turn and `CompleteClosureSettlement` (`internal/store/workflow_acknowledgements.go:1026`) completes immediately, makes the Workflow `CLOSED`, and schedules Assignment collection while the stop and mutation barriers are unacknowledged.
   `AuthorizeAssignmentCollection` (`internal/store/retention.go:351-388`) does not check for pending recovery either.
3. After `CLOSED`, `settleAgentTurnRecoveryTx` finds no current Attempt (`internal/store/settlement.go:436-441`), so a stop acknowledgment without unsettled mutations and `CompleteAgentTurnMutationReconciliation` return `ErrAgentTurnRecoveryFenceLost`; `runtime_stopped_at` and the recovery settlement are never recorded.
4. The stop path crash-loops the process.
   `StopWorker.Run` returns on a stale fence (`internal/agentturn/stop_worker.go:268-270`, classified at `:292`), and `runServices` (`cmd/omnigrex/main.go:858-872`) then cancels every service, so the process exits.
   After restart the stop job is reclaimed when its lease expires, and `continueIrreversibleJobAfterExhaustionTx` (`internal/store/safety_handoffs.go:112-153`) keeps raising `max_attempts` while `recovery_settled_at IS NULL`, so the loop never ends.
5. The mutation path retries forever or crashes.
   `RecoveryWorker.Run` reports the error and keeps polling (`internal/mcp/legacyworkflow/recovery_worker.go:251-271`; the stale fence is classified at `:279`); reclaim and the same `max_attempts` extension retry the job indefinitely.
   If the job reaches its failure acknowledgment after `CLOSED`, `AcknowledgeAgentTurnMutationReconciliationFailure` dereferences the nil current Attempt at `internal/store/mutation_recovery.go:405` and panics in the worker goroutine, which exits the process; reclaim after restart repeats the panic.
6. A reopened and retriggered Workflow stays stuck, because preparation rejects every new Turn while any recovery barrier of the Workflow is unsettled (`internal/store/preparation.go:377-386`), and that barrier can no longer settle.

This contradicts plan sections 6.5 and 7.4: closure must not settle past required stop and mutation barriers, and closure retires recovery-pending results only with their recorded technical proofs.
S1 does not change production behavior.
The fix is a required separate slice, S1b, that must merge before S6; it is not optional and not deferred to S8.
S1b starts with red tests that extend `TestIssueClosureDuringPendingExecutionRecoveryKeepsRecoveryBarriersThroughClosureTransition` through recovery acknowledgment in `CLOSING`, closure settlement, Assignment collection, mutation-reconciliation exhaustion, and reopen with retrigger, and it must also show that neither worker exits or panics.

S1b fixed the defect as follows.
`CompleteClosureSettlement` and `AuthorizeAssignmentCollection` wait while any Turn of the Workflow has unsettled recovery; neither wait consumes the Job's failure budget.
While the Workflow is `CLOSING` or `CLOSED`, or after closure settlement ended the recovered Turn's Workflow Attempt (`ISSUE_CLOSED`) even if the Issue was later reopened or retriggered, the final recovery acknowledgment, including mutation-reconciliation exhaustion, retires the recovery as `INTERRUPTED` with the `CLOSURE_CANCELLED` continuation and its recorded stop and mutation proofs.
That retirement writes no settlement and applies no reducer event, so it creates no successor, infrastructure-budget charge, or Human Handoff.
Rows already left in the old order (`CLOSED` with unsettled recovery, possibly reopened since) heal through the same acknowledgments without a data migration.

## 3. Legacy reducer and settlement-policy inventory

The tables list every reducer call (`Reduce`, `DefinitionCompatible`, `DefinitionIncompatible`, `CorroborationDefinitionIncompatible`, `ReopenPlanning`, `WithdrawQueuedImplementation`, `Definition`) and every direct successor or Human Handoff policy reached from lifecycle entry points.
"Lifecycle" means an entry point invoked by execution, stop, recovery, corroboration, closure, retention, or failure workers rather than by event intake or preparation.

### 3.1 Lifecycle paths that later slices change

| Location | Function | Decision made | Lifecycle caller | Slice |
| --- | --- | --- | --- | --- |
| `internal/store/settlement.go:160`, `:225`, `:227`, persisted at `:270` | `SettleAgentTurn` | Live Turn settlement: outcome reduction, successor, budgets, finalization | `internal/agentturn/execution_worker.go:492`, `:644` | S6, done: `ConsumeAgentTurnResult` under the result-ready job's delivery lease, called by `internal/agentturn/result_consumer.go`; the worker only calls `PublishAgentTurnResult`; S9, done: the worker lives in `internal/turnexecution` and publishes through the PostgreSQL-bound `Turn.PublishResult` (`internal/store/turn_execution.go`); S10, done: the consumer claims, heartbeats, and releases through the neutral `ResultDeliveries` port (`internal/store/result_delivery.go`), and `ConsumeAgentTurnResult` records the consumption receipt with the settlement under the same delivery lease |
| `internal/store/settlement.go:856` (`validateSettlementChangeProposal`), `:889` (`validateSettlementReviewerActor`) | `SettleAgentTurn` helpers | Role policy: Change Proposal requirement and Reviewer actor authority | same | S6, done: kept by `ConsumeAgentTurnResult` |
| `internal/store/terminal_corroboration.go:186` | `GetTerminalCorroborationContext` | Definition compatibility gate for the verifier | `internal/agentturn/terminal_corroboration_worker.go:125` | S6, done for live hand-offs: the checkpoint is bound to the result-ready job (`agent_turn_corroborations.result_job_id`); S7, done for recovered hand-offs, which the legacy consumer binds to the recovered result's result-ready job |
| `internal/store/terminal_corroboration_settlement.go:209`, `:262`, `:264`, persisted at `:309` | `settleTerminalCorroboration` via `SettleTerminalCorroboration`, `CompleteTerminalCorroborationHandoff` | Corroborated settlement and handoff reduction | `internal/agentturn/terminal_corroboration_worker.go:235`, `:315` | S6, done for live hand-offs, whose prompt evidence now comes from the published checkpoint; S7, done for recovered hand-offs: unchanged, the verifier acts under its own verification-job lease |
| `internal/agentturn/execution_worker.go:630` | `BeginTerminalCorroboration` call | Hands a live result to corroboration instead of settlement | execution worker | S6, done: replaced by `HandAgentTurnResultToCorroboration`, called by the result consumer as its delivery receipt; S10, done: the hand-off also records the consumption receipt |
| `internal/agentturn/result_consumer.go` | `ClaimJobKind`, `HeartbeatJob`, `AcknowledgeAgentTurnResultDeliveryFailure` on the result-ready job | Legacy route's private delivery mechanism | legacy result consumer | S10, done: replaced by `ClaimResult`, `Heartbeat`, and `Release` of the neutral `ResultDeliveries` port shared by every route; a release while Issue closure owns the Turn stays a durable wait |
| `internal/store/settlement.go:443`, `:451` (`beginRecoveredTerminalCorroborationTx`), `:501`, `:509-511`, persisted at `:560` | `settleAgentTurnRecoveryTx` | Recovery-triggered infrastructure-failure reduction, successor scheduling, or recovered corroboration | see next three rows | S7, done: removed; `ConsumeRecoveredAgentTurnResult` (`internal/store/recovery_result.go`) applies the same policy under the result-ready job's delivery lease, called by `internal/agentturn/result_consumer.go`; S10, done: it records the consumption receipt in the same transaction |
| `internal/store/turns.go:865` | `AcknowledgeRecoveredRuntimeStopped` | Stop acknowledgment invokes `settleAgentTurnRecoveryTx` | `internal/agentturn/stop_worker.go:236`; since S9 `StopJob.AcknowledgeStopped` in `internal/turnexecution/stop_worker.go`, bound by `(*Store).ClaimStaleRuntimeStop` | S7, done: closing the last barrier publishes the recovered result (`completeAgentTurnRecoveryBarrierTx`); S9, done: moved |
| `internal/store/mutation_recovery.go:504` | `CompleteAgentTurnMutationReconciliation` | Mutation acknowledgment invokes `settleAgentTurnRecoveryTx` | `internal/mcp/legacyworkflow/recovery_worker.go:220` | S7, done: closing the last barrier publishes the recovered result |
| `internal/store/mutation_recovery.go:405-414`, persisted at `:429`, then `:460` | `AcknowledgeAgentTurnMutationReconciliationFailure` | Mutation-recovery exhaustion reduces to Human Handoff, then invokes `settleAgentTurnRecoveryTx` | `internal/mcp/legacyworkflow/recovery_worker.go:140` | S7, done: exhaustion records the unknowable mutations `FAILED` and publishes the exhaustion fact; the legacy consumer applies the Human Handoff |
| `internal/store/turns.go:944` | `CompleteAgentTurnRecovery` | Read-only check that recovery settled | `internal/mcp/legacyworkflow/recovery_worker.go:152`, `:223` | S7, done: also accepts a published recovered result (`AgentTurnRecovery.ResultJobID`) |
| `internal/store/mutation_recovery.go:138` via `continueIrreversibleJobAfterExhaustionTx` (`internal/store/safety_handoffs.go:97`) | `AcknowledgeRecoveredRuntimeStopFailure` | Stop exhaustion keeps authority and may schedule a safety Human Handoff | `internal/agentturn/stop_worker.go:146`; since S9 `StopJob.AcknowledgeStopFailure` in `internal/turnexecution/stop_worker.go` | S7, done: kept; a stop job that published the result has succeeded, so it never exhausts with a pending result; S9, done: moved |
| `internal/store/terminal_revalidation.go:155`, `:170`, `:173`, `:240`, persisted at `:273` | `applyTerminalRevalidation` via `SettleTerminalRevalidation`, `CompleteTerminalRevalidationHandoff` | Revalidation reduction and handoff | `internal/agentturn/terminal_corroboration_worker.go:233`, `:313` | S7, done: unchanged; revalidation acts under its own job lease from the corroboration record, which recovered hand-offs now bind to the result-ready job |
| `internal/store/terminal_revalidation.go:390`, `:393` | `RedirectRevalidationToFreshTurn` | Direct redirect scheduling of a fresh Turn | `internal/agentturn/terminal_corroboration_worker.go:289` | S7, done: unchanged, as for revalidation |
| `internal/store/workflow_acknowledgements.go:1107`, persisted at `:1148` | `CompleteClosureSettlement` | Closure reduction, retention scheduling | `internal/workflowaction/closure_workers.go:202`, `:232` | S1b (wait for pending recovery barriers; section 2.1), S6, done: closure retires a pending live result (Turn `INTERRUPTED`, delivery cancelled, checkpoint kept, no reduction); S7, done: closure also retires a published recovered result (`CLOSURE_CANCELLED`, or the kept definition-handoff continuation); S8, done: when expired-execution recovery fences the `CANCELLING` source Turn before closure settles, the closure Jobs keep their fence, recovery owns the stop and is the single mutation reconciler and retires the Turn `CLOSURE_CANCELLED`, closure's stop waits for recovery's stop and then confirms the exact Runtime Process absent, and closure settles after that retirement |
| `internal/store/retention.go:351-388` | `AuthorizeAssignmentCollection` | Irrevocable collection authorization; does not check pending recovery or pending results | `internal/retention/worker.go:126` | S1b (pending recovery), S6, done: refuses with `ErrAgentTurnResultPending` and the worker waits without consuming budget |
| `internal/store/retention.go:485`, persisted at `:522` | `FinalizeAssignmentCollection` | Retention completion reduction | `internal/retention/worker.go:139` | S6, done: unreachable while a result is pending because authorization waits; checkpoints are never collected |
| `internal/store/workflow_action_failures.go:80`, `:265` | `applyWorkflowActionExhaustionTx` via `ApplyNextWorkflowActionFailureEscalation` | Action exhaustion reduction to Human Handoff | `internal/workflowaction/failure_worker.go:51` | S8, done: exhausted result delivery records one `CONSUME_AGENT_TURN_RESULT` failure as a `TERMINAL` diagnostic without an escalation Job, because the pending result is a completion barrier of this path; its escalation is the safety Human Handoff, so this function never sees it |
| `internal/store/turns.go:460` | `BeginAgentTurnRecovery` | No reducer; live handoff into recovery | `internal/agentturn/execution_worker.go:817`; since S9 `Turn.BeginRecovery` in `internal/turnexecution/execution_worker.go` | S7, done: unchanged, its recovery publishes like expired recovery; S9, done: moved behind the PostgreSQL-bound `Turn` |
| `internal/store/turns.go:674`, `:712`; `internal/store/startup_recovery.go:36`, `:128` | `RecoverExpiredAgentTurn`, `recoverExpiredAgentTurnTx`, `ClaimAndRecoverExpiredAgentTurn`, `FenceDuplicateAgentTurnRuntime` | No reducer; enqueue stop and mutation jobs | `internal/startup/reconciler.go:109`, `:204`, `:218`; `internal/startup/monitor.go:52`; since S9 `Reconciler` and `Monitor` in `internal/turnexecution/startup_reconciler.go` and `expired_monitor.go` | S6, done: publication completes the execution job and clears the Turn lease, so expired recovery never adopts a published result; S9, done: moved behind the neutral `RuntimeAuthority` port, bound by `(*Store).ExecutionRecovery`, and `internal/startup` is removed |
| `internal/store/workflow.go:1540-1590` | definition-incompatible handoff inside event application | Calls `recoverExpiredAgentTurnTx` and sets `DEFINITION_HANDOFF` continuation | event intake | S7, done: the continuation is kept through publication and the consumer settles without another reduction; a pending live result is retired (delivery cancelled, checkpoint kept, Turn `INTERRUPTED`) instead of losing the fence; S8, done: a live or recovered result handed to terminal corroboration is retired as closure retires it (verifier cancelled, corroboration `CANCELLED`, Turn `INTERRUPTED`) |

### 3.2 Human Handoff policy reached from lifecycle paths

These paths decide a safety or failure Human Handoff without a reducer call, or reach the reducer only through a later escalation job.
They run inside job claiming and failure acknowledgment, so every worker reaches them.

| Location | Function | Decision made | Lifecycle caller | Slice |
| --- | --- | --- | --- | --- |
| `internal/store/safety_handoffs.go:97-158` | `continueIrreversibleJobAfterExhaustionTx` | For exhausted closure stop or settlement, collection, stop-stale-runtime, and mutation-reconciliation jobs: enqueue a safety Human Handoff (`enqueueSafetyHandoffTx`, `:146`) and raise `max_attempts` so the job continues; for recovery jobs this keys on `recovery_settled_at IS NULL` | all callers below | S1b (closed Workflow), S7, done: recovery jobs publish instead of settle, and an exhausted recovered-result delivery continues with a safety Human Handoff unless closure owns the Turn; S8, done: exhausted live or recovered result delivery keeps its safety Human Handoff as its single escalation and also records one `TERMINAL` diagnostic Workflow action failure, nothing escalates while closure owns the Turn, and a repeated exhaustion after the Workflow revision changed finds the existing safety Human Handoff by its source-Job key, reason, and diagnostic instead of conflicting |
| `internal/store/jobs.go:330` | `reclaimExpiredJobsTx` from `ClaimJobKind` | Lease-expired final attempt of an irreversible job continues with a safety Human Handoff | every worker's `ClaimJobKind` | S1b, S7, S8, done: a lease-expired final delivery schedules the same single safety Human Handoff and diagnostic failure record as the failure acknowledgment, and repeated reclamation after a Workflow change never conflicts or blocks claiming |
| `internal/store/jobs.go:347`, `internal/store/workflow_action_failures.go:358-385` | `reclaimExpiredJobsTx` to `exhaustExpiredWorkflowActionTx` to `requestWorkflowActionFailureEscalationTx` (`:128`) | Lease-expired final attempt of an exhaustion-aware Workflow action records a failure escalation for the Human Handoff reducer path (`:265`) | every worker's `ClaimJobKind` | S8, done: result delivery is not an exhaustion-aware Workflow action; it continues through `continueIrreversibleJobAfterExhaustionTx`, whose diagnostic failure record is keyed by its source Job, so a continuing Job keeps its first record |
| `internal/store/mutation_recovery.go:138` | `AcknowledgeRecoveredRuntimeStopFailure` | Stop-recovery exhaustion continues with a safety Human Handoff | `internal/agentturn/stop_worker.go:146`; since S9 `internal/turnexecution/stop_worker.go` | S1b, S7, S9 (moved) |
| `internal/store/workflow_acknowledgements.go:916` | `acknowledgeClosureActionFailure` via `AcknowledgeClosureActionFailure` (the `AcknowledgeClosureSettlementWait` path only raises `max_attempts`) | Closure stop or settlement exhaustion continues with a safety Human Handoff | `internal/workflowaction/closure_workers.go:138`, `:193` | S8, done: repeated exhaustion across a Workflow revision change keeps the one safety Human Handoff and releases the Job for retry; a closure stop waiting for the stop of the recovery that fenced its source Turn uses the wait path and consumes no attempt |
| `internal/store/retention.go:112`, `:120` | `AcknowledgeAssignmentCollectionFailure` | Invalid cleanup targets create a terminal safety Human Handoff; collection exhaustion continues with a safety Human Handoff | `internal/retention/worker.go:119` | S6, done: a failure caused by a pending result is a wait that raises `max_attempts`; S8, done: the source-Job keyed safety Human Handoff is idempotent across Workflow changes |
| `internal/store/workflow_acknowledgements.go:74` | `AcknowledgePendingEventReconciliationFailure` | Pending-event reconciliation failure escalation | pending-event reconciliation worker | Retained; S6 verifies pending-result exclusion |
| `internal/store/workflow_github_effects.go:447` | `acknowledgeWorkflowGitHubEffect` | GitHub effect exhaustion escalation | GitHub effect workers | Retained |


### 3.3 Legacy paths retained in phase one

These stay in the legacy coordinator and SQL.
Slices S6 and S8 add pending-result interaction tests for them but do not move them.

| Location | Function | Decision |
| --- | --- | --- |
| `internal/store/workflow.go:522`, `:523`, `:571` | `reduceWorkflowEvent` | Event application and admission |
| `internal/store/workflow_acknowledgements.go:354`, `:650`, `:659` | `validPendingEventReconciliationPayload`, `normalizeSuccessorIntent` | Deferred-event replay and successor reselection |
| `internal/store/collaboration.go:294`, `:328` | `AdmitHumanInput`, `ensureHumanInputTurnTx` | Withdrawal and human-input continuation scheduling |
| `internal/store/implementation.go:27` | `reopenPlanningTx` | Planning reopening |
| `internal/store/review_admission.go:424` | `routeReviewCITx` | CI repair routing and budget |
| `internal/store/preparation.go:593`, `:720` | `AcknowledgeParticipantConfigurationConflict`, `AcknowledgeAgentTurnPreparationFailure` | Preparation failure and configuration conflict handoff |
| `internal/store/preparation.go:1166`, `:1192`, `:1247`, `:1301`, `:1365` | preparation payload and label helpers | Stage lookups for preparation |
| `internal/store/observations.go:38` | `ObserveDurableState` | Telemetry descriptors |

## 4. `role.PolicyCatalog` inventory

| Location | Use | Slice |
| --- | --- | --- |
| `internal/agentturn/runtime.go:106`, `:145`, `:209-210`, `:225`, `:271` | Launcher defaults to the built-in catalog and looks up the Role policy at launch | S2 (explicit grant), S4 (materializer returns checked policy), S9, done: the platform Launcher has no catalog; the legacy Turn source (`internal/agentturn/legacy_turns.go`) checks the Role policy and supplies the launch intent and hooks |
| `internal/agentturn/execution_worker.go:97`, `:132`, `:179-184`, `:194` | Worker validates Definition Roles against the catalog | S4, S9, done: validated once by `agentturn.NewLegacyTurns`; the platform worker never sees a Role |
| `internal/agentturn/execution_worker.go:405` | Worker passes the catalog to `BuildEventEnvelope` | S4 (`PromptPreparer`) |
| `internal/agentturn/execution_worker.go:274`, `:305` | Role credential authority for launch credentials and the Reviewer pre-launch check | S9, done: behind `TurnApplication.Prerequisites` and `LaunchHooks.RepositoryCredential`, implemented by the legacy Turn source |
| `internal/agentturn/stop_worker.go:51`, `:69`, `:91-92`, `:97` | Stored but never read | S9, done: removed from `StopWorker` and `StopWorkerConfig` |
| `internal/agentturn/envelope.go:83-84` | `BuildEventEnvelope` reads Role policy for the prompt | S4 (`PromptPreparer`) |
| `internal/runtime/pi/turn.go:73` | Pi builds a one-Role catalog from the request | S4 |
| `internal/runtime/pi/diagnostic.go:33`, `:43` | Diagnostic fixture Profile | S4 |
| `internal/mcp/legacyworkflow/registrar.go:64-65`, `:70-79`, `:91`, `:101-104` | Legacy registrar defaults the catalog, validates policy tool names, looks up the Role policy at `Register`, and bounds the explicit grant by it; the generic gateway only checks the explicit grant against its registered capabilities and never sees a Role | S2 (zero grant), S5 (compiled grant input), S7a (neutral gateway scope) |
| `internal/mcp/github/provider.go:174-175` | GitHub provider defaults the catalog for its own Role checks | S5, S7a |
| `internal/mcp/github/provider.go:676-677`, `:1287`, `:1303-1304`, `:1377-1381` | `submitReview`, `validateInvocation`, `ValidateInvocation`, `credential` select Role credential authority | S5, S7a (moved into the GitHub providers) |
| `internal/mcp/github/reconciler.go:615-622`, `:644-648`, `:665` | `credentialForTool`, `validReconciliationScope`, including `retiredRoleRecoveryAuthority` | S7a (moved into the GitHub providers; the retired-Role exception is kept) |
| `internal/store/store.go:20`, `:26`, `:41`, `:54`, `:112-114` | Store configuration and Role validation | Retained; neutral ports must not require it (S5, S9; S11, done: no neutral port requires it, section 6.3) |
| `internal/store/turns.go:2129` | `bindReviewerActorForSubmitReview` Reviewer authority during mutation recording and recovery | S5 (bound through the legacy adapter), S7 |
| `internal/store/mutation_recovery.go:87` | `GetAgentTurnRuntimeCleanupContext` reads `DiscardWorkspace` | S7, S9, done: the stop worker receives only the neutral `StopCleanup` from the PostgreSQL binding |
| `internal/store/settlement.go:856`, `:889` | Live settlement Role checks | S6 |
| `internal/store/workflow_acknowledgements.go:69` | `AcknowledgePendingEventReconciliationFailure` fallback Role | Retained |
| `internal/store/workflow_acknowledgements.go:659` | `normalizeSuccessorIntent` Change Proposal requirement | Retained |
| `internal/store/workflow_acknowledgements.go:804` | `GetClosureMutationReconciliationContext` Role check | S8, done: retained unchanged, also for a closure source Turn fenced by recovery |
| `internal/store/preparation.go:344`, `:903`, `:1169`, `:1211`, `:1445` | Preparation, human control transfer, Profile validation | Retained; S4 consumes the result |
| `internal/store/observations.go:41` | Telemetry descriptors | Retained |
| `internal/agentinstructions/instructions.go:41`, `:62` | Operator guidance loading | S4 (legacy materializer) |
| `internal/agentprofile/catalog.go:71-114`, `profile.go:63-96`, `snapshot.go:20`, `loader.go:30-173` | Profile parsing and singleton selection | Retained legacy application; S4 consumes |
| `internal/doctor/preflight.go:163`, `:470`, `:658` | Preflight | S4 |
| `internal/workflow/definition.go:160-166` | `ValidateRolePolicies` | Retained |
| `cmd/omnigrex/main.go:177`, `:191`, `:288`, `:312`, `:320`, `:367`, `:381`, `:417`; `cmd/omnigrex/state.go:62`, `:73` | Composition into Store, backend, gateway, reconciler, stop worker, launcher, execution worker | Each slice rewires its component |

## 5. Minimal shared contracts for S3 and S5

S3 (`runtime/session` without Store) and S5 (generic gateway with a neutral ledger) both replace a `store.AgentTurnLease` parameter with neutral live authority.
Both need the same three things: a credential-free identity of one live Turn execution, a bound validator for that authority, and a neutral classification of authority loss.
Everything else (Session reservation and binding, `HumanPromptLease`, mutation ledger operations, read evidence, provider-auth entitlement) is specific to one slice and is defined there.

The owning package is the existing `internal/runtime/execution`.
It is a dependency leaf that `internal/runtime/session` and `internal/mcp` already import, it owns `execution.Key`, and plan section 5 asks to reuse it rather than add a new common package.

```go
package execution

// TurnAuthority is the credential-free identity of one live Turn execution.
// It never contains an owner token, job lease token, or Workflow interpretation.
type TurnAuthority struct {
	Key             Key   // Participant, Session, Turn, execution epoch, Runtime Profile
	ControlRevision int64 // Session control revision the execution was admitted under
}

// AuthorityFence validates one bound TurnAuthority. The adapter that claimed
// execution constructs it with the secret lease material captured privately;
// core packages only hold the interface. Validate must check the complete
// current authority chain (lease, epoch, control revision, and the legacy
// hierarchy eligibility enforced by the PostgreSQL adapter).
type AuthorityFence interface {
	Authority() TurnAuthority
	Validate(context.Context) error
}

// ErrAuthorityLost reports that the bound authority is stale, revoked, or
// expired. Adapters wrap their concrete fence errors with it. It is definite
// loss of authority, never an uncertain dependency failure.
var ErrAuthorityLost = errors.New("execution authority lost")
```

S3 builds its Session ports on top of `AuthorityFence`, for example `ReserveRuntime(ctx)`, `BindRuntime(ctx, agent.Ready)`, `MarkStateInitialized(ctx, StateRef)`, and `ValidatePromptFence(ctx, runtimeSessionID)`, all bound to the same authority.
S5 builds the registration-bound ledger on the same fence, and per-Session serialization keys on `Authority().Key.AgentSessionID`.
`fence.Validate(ctx)` is only for standalone checks, such as the gateway's periodic mutation-fence check and Session preparation steps that write nothing.
Mutating ledger and Session operations (reserve, start, complete, fail, mark unknown, record read, bind runtime) must re-check the complete authority inside their own transaction, as `ReserveMutation` and `StartMutation` do today; a prior `Validate` call is never a substitute.
`TokenScope.Lease` is replaced by the bound fence and ledger in S5, not by exporting the lease.
The PostgreSQL binding for both slices is one adapter that wraps `store.Store.ValidateTurnFence` with a privately held `store.AgentTurnLease` and maps `store.ErrAgentTurnFenceLost` to `ErrAuthorityLost`.
No production code for these contracts is added in S1; whichever of S3 and S5 lands first adds them with its red dependency test.

## 6. Lifecycle acknowledgment audit (S11)

Slice S11 audited every lifecycle acknowledgment and technical lifecycle method on `main` at `07b7ef7` for direct reducer calls (`Reduce`, `DefinitionIncompatible`, `CorroborationDefinitionIncompatible`, and decision persistence through `persistApplied*`) and for successor scheduling (a `PREPARE_AGENT_TURN` or `RUN_AGENT_TURN` Job other than the Turn's own execution), as WP6 and section 7.6 require.
"Reduces" means the method applies a Workflow decision or schedules a successor; recovery, stop, delivery, and evidence Jobs are technical and are listed separately.
Line numbers refer to `07b7ef7`.

### 6.1 Technical lifecycle methods behind the platform ports

These are the PostgreSQL bindings of `internal/turnexecution` ports and the recovery-job acknowledgments; none may reduce.

| Method | Location | Reduces? | Justified by |
| --- | --- | --- | --- |
| `ClaimAndAcquireAgentTurn` (legacy `TurnSource`, `internal/agentturn/legacy_turns.go:133`) | `internal/store/turns.go:288` | No; leases the Turn's own execution Job and binds the Turn lease | Plan 6.5 |
| `RefreshAgentTurnLease`, `WithAgentTurnFence`, `WithAgentTurnCleanupFence` (`Turn.Refresh`, `WithFence`, `WithCleanupFence`) | `internal/store/turns.go:441`, `:1026`, `:1041` | No; lease extension and fencing only | Plan 6.5 |
| `AgentTurnState`, `MarkAgentTurnStateInitialized`, `ExecutionLedger`, `AgentTurnSession` (`Turn.State`, `MarkStateInitialized`, `Ledger`, `Session`) | `internal/store/retained_state.go:48`, `:134`; `internal/store/execution_reservations.go:17`; `internal/store/session_authority.go:78` | No; retained-state evidence, execution reservations, and Session binding only | Plan 6.5 |
| `OpenMutationAdmission`, `CloseMutationAdmission`, `CloseMutationAdmissionWithPromptEvidence` (`Turn` admission methods) | `internal/store/turns.go:1002`, `:1013`; `internal/store/terminal_prompt.go:13` | No; toggles mutation admission and records prompt evidence | Plan 6.5 |
| `ListUnsettledMutations`, `FailMutation`, `MarkMutationUnknown` (`Turn` mutation methods) | `internal/store/turns.go:1521`, `:1500`, `:1508` | No; reads or records mutation ledger state only | Plan 6.5, 8.3 |
| `PublishAgentTurnResult` (`Turn.PublishResult`) | `internal/store/live_result.go:335` | No; inserts the checkpoint and its result-ready Job only | Plan 7.3, decision 0074 |
| `BeginAgentTurnRecovery` (`Turn.BeginRecovery`) | `internal/store/turns.go:485` | No; enqueues the stop and mutation-reconciliation recovery Jobs | Plan 6.5 |
| `RecoverExpiredAgentTurn`, `recoverExpiredAgentTurnTx`, `ClaimAndRecoverExpiredAgentTurn`, `FenceDuplicateAgentTurnRuntime` (`RuntimeAuthority`) | `internal/store/turns.go:699`, `:737`; `internal/store/startup_recovery.go:36`, `:128` | No; recovery Jobs only | Plan 6.5, 7.3 |
| `AcknowledgeRecoveredRuntimeStopped` (`StopJob.AcknowledgeStopped`) | `internal/store/turns.go:868` | No; closing the last barrier publishes the recovered result (`completeAgentTurnRecoveryBarrierTx`, `internal/store/recovery_result.go:78`, publication at `:140`) | Plan 7.3, decision 0074 |
| `CompleteAgentTurnMutationReconciliation` | `internal/store/mutation_recovery.go:413` | No; same barrier completion | Plan 7.3, decision 0074 |
| `AcknowledgeAgentTurnMutationReconciliationFailure` | `internal/store/mutation_recovery.go:317` | No; exhaustion records the unknowable mutations `FAILED`, completes the Job, and publishes the exhaustion fact; the legacy consumer applies the Human Handoff (`internal/store/recovery_result.go:442`) | Plan section 9 (mutation-recovery exhaustion), decision 0074 |
| Barrier completion while Issue closure owns the Turn | `internal/store/recovery_result.go:118-123`, `retireAgentTurnRecoveryForClosureTx` at `:219`, ownership read `closureRetiresAgentTurnRecoveryTx` at `internal/store/settlement.go:340` | No; retires the recovery `CLOSURE_CANCELLED` with its recorded proofs and publishes nothing | S1b (section 2.1), plan 7.4; reads legacy closure state, recorded as phase-two debt |
| `AcknowledgeRecoveredRuntimeStopFailure` (`StopJob.AcknowledgeStopFailure`) | `internal/store/mutation_recovery.go:118` | No; exhaustion keeps the Job retrying and schedules one non-reducing safety Human Handoff (`continueIrreversibleJobAfterExhaustionTx`, `internal/store/safety_handoffs.go:112`) | Plan 7.5, section 3.2; escalation policy recorded as phase-two debt |
| `ReconcileRecoveredMutation` | `internal/store/turns.go:907` | No; records the reconciled mutation and binds the Reviewer actor (Role Policy, section 4) | Plan 8.3 |
| `CompleteAgentTurnRecovery`, `ValidateAgentTurnResultRoutes` | `internal/store/turns.go:974`; `internal/store/live_result.go:903` | No; read-only | Plan 7.5 |
| Execution evidence: `RecordAgentTurnRuntimeOOM` (`Turn.RecordRuntimeOOM`), `RecordRecoveredRuntimeOOM`, `RecordRecoveredRuntimeNeverStarted`, `RecordAgentTurnUnpromptedCleanup` (`Turn.RecordUnpromptedCleanup`), `BeginExecutionPhase`, `RecordSetupStopped`, `RecordNoExecution` | `internal/store/runtime_oom.go:16`, `:26`; `internal/store/terminal_capture.go:18`, `:80`; `internal/store/execution_reservations.go:108`, `:141`, `:156` | No; technical evidence only | Plan 6.5 |
| `TurnRequests.Submit`, `admitTurnRequestTx` | `internal/store/turn_requests.go:37`, `:167` | No; inserts only the requested Turn and its own execution Job | Decision 0075 |
| `TurnRequests.Cancel`, `publishUnclaimedCancellationTx` | `internal/store/turn_requests.go:241`, `:278` | No; publishes the cancelled-before-claim result | Decision 0075 |
| `ResultDeliveries.ClaimResult`, `Heartbeat`, `Release` | `internal/store/result_delivery.go:35`, `:163`, `:169`; `Release` calls `AcknowledgeAgentTurnResultDeliveryFailure` at `internal/store/live_result.go:811` | No; exhaustion keeps the result pending, schedules one non-reducing safety Human Handoff, and records one `TERMINAL` diagnostic Workflow action failure (`continueExhaustedAgentTurnResultDeliveryTx` at `:856`, `recordResultDeliveryFailureTx` at `internal/store/workflow_action_failures.go:191`) for every route | Plan 7.5, decision 0074; non-legacy routes recorded as phase-two debt |
| `ResultDelivery.Acknowledge`, `acknowledgeAgentTurnResult` | `internal/store/result_delivery.go:186`, `:193` | No; records the receipt and finishes the Turn or settles its recovery `RESULT_CONSUMED` without Workflow policy | Decision 0075 |
| `reclaimExpiredJobsTx` for lifecycle Jobs | `internal/store/jobs.go:288`, continuation at `:330` | No; a lease-expired final attempt of an irreversible Job, including stop and mutation-reconciliation Jobs, continues with the same safety Human Handoff (`internal/store/safety_handoffs.go:131`) | Section 3.2 |
| `FinalizeAgentTurn` (removed in S11) | `internal/store/turns.go:1545` | No, but it completed a live Turn and its execution Job without a checkpoint, a second writer beside result interpretation | Had no production caller; S11 removed it and its store test fixtures use the test-only `FinishLiveAgentTurnForTest` (`internal/store/export_test.go`) |

### 6.2 Legacy application consumers

These implement legacy business policy under their own delivery, verification, closure, or collection Job authority, never under a technical acknowledgment.

| Method | Location | Reduces? | Justified by |
| --- | --- | --- | --- |
| `ConsumeAgentTurnResult` | `internal/store/settlement.go:123`, reducer at `:173`, `:238`, `:240`, persisted at `:288` | Yes | Legacy result consumer under the result-ready Job's delivery lease (plan 7.4, decisions 0074 and 0075) |
| `ConsumeRecoveredAgentTurnResult` | `internal/store/recovery_result.go:334`, reducer at `:456-465`, `:512`, `:576-578`, persisted at `:481`, `:630` | Yes | Legacy result consumer for recovered results (plan 7.3-7.4, decision 0074) |
| `HandAgentTurnResultToCorroboration` | `internal/store/terminal_corroboration.go:323` | No; the corroboration record and verification Job are the delivery receipt | Plan 7.4 |
| `SettleTerminalCorroboration`, `CompleteTerminalCorroborationHandoff` | `internal/store/terminal_corroboration_settlement.go:24`, `:30`, reducer at `:209`, `:262`, `:264`, persisted at `:309` | Yes | Verifier under its verification-job lease bound to the result-ready Job (plan 7.4) |
| `SettleTerminalRevalidation`, `CompleteTerminalRevalidationHandoff` | `internal/store/terminal_revalidation.go:18`, `:30`, reducer at `:155`, `:170`, `:173`, `:240`, persisted at `:273` | Yes | Plan section 9 (revalidation retains application continuation) |
| `RedirectRevalidationToFreshTurn` | `internal/store/terminal_revalidation.go:306`, preparation Job at `:424` | Schedules a fresh Turn | Plan section 9 (direct redirect scheduling retained) |
| `CompleteClosureSettlement` | `internal/store/workflow_acknowledgements.go:1049`, recovered-result retirement at `:1074`, reducer at `:1144`, persisted at `:1185` | Yes | Legacy closure consumer (plan section 9, decision 0074) |
| `AcknowledgeClosureTurnStopped`, `ReconcileClosureMutation`, `AcknowledgeClosureActionFailure`, `AcknowledgeClosureSettlementWait` | `internal/store/workflow_acknowledgements.go:962`, `:998`, `:898`, `:906` | No; exhaustion schedules the closure safety Human Handoff | Section 3.2 |
| `AuthorizeAssignmentCollection`, `AcknowledgeAssignmentCollectionFailure` | `internal/store/retention.go:371`, `:73` | No; waits while a result or recovery is pending | S1b, S6 |
| `FinalizeAssignmentCollection` | `internal/store/retention.go:470`, reducer at `:523`, persisted at `:560` | Yes | Plan section 9 (retention completion retained); unreachable while a result is pending |
| `ApplyNextWorkflowActionFailureEscalation` | `internal/store/workflow_action_failures.go:208`, reducer at `:80` | Yes | Legacy action escalation (plan section 9); result delivery never reaches it (S8) |

### 6.3 Result

No technical lifecycle acknowledgment calls the reducer, persists a Workflow decision, or schedules a successor Turn; every reduction listed above runs in a legacy application consumer under its own Job authority.
Nothing had to move to the application result consumer; S11 removed only the unused `FinalizeAgentTurn` writer, which bypassed result interpretation.
Two non-reducing legacy decisions remain inside technical lifecycle paths and are recorded in the phase-two debt list of the plan (section 13): the closure-ownership check in recovery barrier completion, and the Workflow-keyed safety Human Handoff on exhausted stop and result-delivery Jobs and on lease-expired final attempts of stop and mutation-reconciliation Jobs, with the diagnostic failure record of exhausted result delivery.
`Store` still holds the reducer and `role.PolicyCatalog` (`internal/store/store.go:19-20`) for its legacy methods; none of the neutral port types (`turnexecution.TurnRequests`, `Turn`, `ResultDeliveries`, `RuntimeAuthority`, `StopJob`, `mcp.Ledger`) exposes or requires either type.
