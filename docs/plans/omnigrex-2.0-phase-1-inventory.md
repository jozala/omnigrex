# Omnigrex 2.0 phase one: behavior coverage map and lifecycle inventory

## Status and purpose

This document is the delivery record of slice S1 "Safety net and inventory" of the phase-one execution-platform plan (`omnigrex-2.0-phase-1-execution-platform.md`, sections 9, 10 WP1, and 11.1).
It maps every legacy behavior listed in section 11.1 to the named tests that protect it, records the gap test added by S1, inventories every legacy reducer and settlement-policy call and every `role.PolicyCatalog` use on lifecycle paths, and proposes the minimal shared contracts that S3 and S5 both need.
Line references describe the S1 baseline (`main` at `1341bb9`) and must be rechecked after edits.
Boundary scenarios for the new result protocol (live result delivery, recovery publication, pending-result closure, duplicate delivery, delivery exhaustion) are not part of S1; they are the red tests of S6 to S8.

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
| Closure during pending expired-execution recovery (stop or mutation barrier unacknowledged) | **Gap test added by S1:** `store: TestIssueClosureDuringPendingExecutionRecoveryKeepsRecoveryBarriers` (see section 2) |
| Closure workers and their failure budgets | `workflowaction: TestClosureSettlementWorkerReconcilesUnknownSuccessAndFailureBeforeCompletion`, `workflowaction: TestClosureStopWorkerDoesNotAcknowledgeAfterFenceLoss`, `store: TestClosureSettlementWaitsDoNotConsumeFailureBudget`, `store: TestClosureStopFailureExhaustionPublishesOnceAndCleanupRecovers` |
| Cancellation of preparation, review admission, and human control | `store: TestClosureSettlementCancelsInitialPreparationWithoutCreatingEmptyRetention`, `store: TestReviewAdmissionCoalescesSynchronizationAndCancelsOnClosure`, `store: TestFakeHumanControllerFencesAutomationDrainsMutationsAndReturnsControl`, `workflow: TestReopenWhileClosingCancelsClosureAndSettlesDormantWithoutRetention` |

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
Worker-driven tests reach settlement through `agentturn.ExecutionWorker`, terminal corroboration, or the recovery workers: `TestExecutionWorkerSettlesReviewerTurnWithRefreshedCredential`, `TestTerminalCorroborationWorker*`, `TestAgentTurnMutationReconciliationWorkerSeams`, the `TestPhaseNine*` matrix, and the Pi gates.
Some tests, such as `TestPromptEOFAfterDurableDeveloperHandoffSchedulesReviewerWithoutRetry`, use the real outcome reconciler but still settle through the API.
S6 must keep each API-level expectation by routing it through the new result-consumer transaction rather than deleting it with the old call.

## 2. Gaps and S1 gap tests

Only one listed behavior lacked coverage: closure while expired-execution recovery is still pending.
Existing closure tests cover a live Turn (`TestClosureSettlementWaitsForStopAndMutationAcknowledgements`) and a Turn whose recovery barriers were already acknowledged (`TestIssueClosureCancelsRecoveredPendingTurnWithFailedExecutionJob`), but not closure between `RecoverExpiredAgentTurn` and the stop or mutation-reconciliation acknowledgment.

S1 adds `TestIssueClosureDuringPendingExecutionRecoveryKeepsRecoveryBarriers` in `internal/store/closure_recovery_integration_test.go`.
It covers three states: stop pending, stop and mutation reconciliation pending, and mutation reconciliation pending after the stop was acknowledged.
It asserts only the invariants that every later slice must keep: the Workflow enters `CLOSING`, the Turn stays inactive with its recovery barrier unsettled, closure fabricates no stop evidence, the uncertain mutation stays `UNKNOWN`, the recovery jobs stay available, and no settlement, successor, or infrastructure-budget charge is created.
It deliberately stops before closure settlement and the later recovery acknowledgments, because that continuation is defective today (section 2.1) and must not be pinned as expected behavior.

### 2.1 Defect found: closure settles past pending recovery barriers

Characterization of the same scenario showed the following current behavior.

1. `RecoverExpiredAgentTurn` deactivates the Turn, so the closure barrier has no source Turn and `CompleteClosureSettlement` (`internal/store/workflow_acknowledgements.go:1026`) completes immediately, makes the Workflow `CLOSED`, and schedules Assignment collection while the recovery stop and mutation barriers are still unacknowledged.
2. A later `AcknowledgeRecoveredRuntimeStopped` (no unsettled mutation) or `CompleteAgentTurnMutationReconciliation` reaches `settleAgentTurnRecoveryTx` (`internal/store/settlement.go:436-441`), finds no current Attempt, and returns `ErrAgentTurnRecoveryFenceLost`.
   The stop and mutation workers treat that as a stale fence (`internal/agentturn/stop_worker.go:293`, `internal/mcp/recovery_worker.go:265`), so the recovery job is retried without ever recording `runtime_stopped_at` or settling the recovery barrier.
3. If mutation reconciliation exhausts after that closure, `AcknowledgeAgentTurnMutationReconciliationFailure` dereferences the nil current Attempt at `internal/store/mutation_recovery.go:405` and panics inside the recovery worker.

This contradicts plan sections 6.5 and 7.4: closure must not settle past required stop and mutation barriers, and closure retires recovery-pending results only with their recorded technical proofs.
S1 does not change production behavior.
The fix belongs with the slice that owns closure of recovery-pending results (S8, or S7 if S8 is folded into it), whose red tests should extend the S1 test past closure settlement and the recovery acknowledgments.
Because item 3 can crash the process, the orchestrator may prefer a separate minimal fix before S6.

## 3. Legacy reducer and settlement-policy inventory

The tables list every reducer call (`Reduce`, `DefinitionCompatible`, `DefinitionIncompatible`, `CorroborationDefinitionIncompatible`, `ReopenPlanning`, `WithdrawQueuedImplementation`, `Definition`) and every direct successor or Human Handoff policy reached from lifecycle entry points.
"Lifecycle" means an entry point invoked by execution, stop, recovery, corroboration, closure, retention, or failure workers rather than by event intake or preparation.

### 3.1 Lifecycle paths that later slices change

| Location | Function | Decision made | Lifecycle caller | Slice |
| --- | --- | --- | --- | --- |
| `internal/store/settlement.go:160`, `:225`, `:227`, persisted at `:270` | `SettleAgentTurn` | Live Turn settlement: outcome reduction, successor, budgets, finalization | `internal/agentturn/execution_worker.go:492`, `:644` | S6 (becomes the legacy result-consumer transaction; worker call removed) |
| `internal/store/settlement.go:856` (`validateSettlementChangeProposal`), `:889` (`validateSettlementReviewerActor`) | `SettleAgentTurn` helpers | Role policy: Change Proposal requirement and Reviewer actor authority | same | S6 (consumer keeps them) |
| `internal/store/terminal_corroboration.go:186` | `GetTerminalCorroborationContext` | Definition compatibility gate for the verifier | `internal/agentturn/terminal_corroboration_worker.go:125` | S6 (live, re-anchor authority), S7 (recovered) |
| `internal/store/terminal_corroboration_settlement.go:209`, `:262`, `:264`, persisted at `:309` | `settleTerminalCorroboration` via `SettleTerminalCorroboration`, `CompleteTerminalCorroborationHandoff` | Corroborated settlement and handoff reduction | `internal/agentturn/terminal_corroboration_worker.go:235`, `:315` | S6 (live), S7 (recovered) |
| `internal/agentturn/execution_worker.go:630` | `BeginTerminalCorroboration` call | Hands a live result to corroboration instead of settlement | execution worker | S6 |
| `internal/store/settlement.go:443`, `:451` (`beginRecoveredTerminalCorroborationTx`), `:501`, `:509-511`, persisted at `:560` | `settleAgentTurnRecoveryTx` | Recovery-triggered infrastructure-failure reduction, successor scheduling, or recovered corroboration | see next three rows | S7 (acknowledgments publish a checkpoint instead) |
| `internal/store/turns.go:865` | `AcknowledgeRecoveredRuntimeStopped` | Stop acknowledgment invokes `settleAgentTurnRecoveryTx` | `internal/agentturn/stop_worker.go:236` | S7 |
| `internal/store/mutation_recovery.go:504` | `CompleteAgentTurnMutationReconciliation` | Mutation acknowledgment invokes `settleAgentTurnRecoveryTx` | `internal/mcp/recovery_worker.go:205` | S7 |
| `internal/store/mutation_recovery.go:405-414`, persisted at `:429`, then `:460` | `AcknowledgeAgentTurnMutationReconciliationFailure` | Mutation-recovery exhaustion reduces to Human Handoff, then invokes `settleAgentTurnRecoveryTx` | `internal/mcp/recovery_worker.go:125` | S7 (worker publishes the failure fact; legacy handler keeps Human Handoff policy) |
| `internal/store/turns.go:944` | `CompleteAgentTurnRecovery` | Read-only check that recovery settled | `internal/mcp/recovery_worker.go:137`, `:208` | S7 (observe publication instead of settlement) |
| `internal/store/mutation_recovery.go:116` via `continueIrreversibleJobAfterExhaustionTx` (`internal/store/safety_handoffs.go:97`) | `AcknowledgeRecoveredRuntimeStopFailure` | Stop exhaustion keeps authority and may schedule a safety Human Handoff | `internal/agentturn/stop_worker.go:146` | S7 (keep; verify with pending result) |
| `internal/store/terminal_revalidation.go:155`, `:170`, `:173`, `:240`, persisted at `:273` | `applyTerminalRevalidation` via `SettleTerminalRevalidation`, `CompleteTerminalRevalidationHandoff` | Revalidation reduction and handoff | `internal/agentturn/terminal_corroboration_worker.go:233`, `:313` | S7 |
| `internal/store/terminal_revalidation.go:390`, `:393` | `RedirectRevalidationToFreshTurn` | Direct redirect scheduling of a fresh Turn | `internal/agentturn/terminal_corroboration_worker.go:289` | S7 |
| `internal/store/workflow_acknowledgements.go:1107`, persisted at `:1148` | `CompleteClosureSettlement` | Closure reduction, retention scheduling | `internal/workflowaction/closure_workers.go:202`, `:232` | S6 (live pending result), S8 (recovery-pending result; section 2.1 defect) |
| `internal/store/retention.go:485`, persisted at `:522` | `FinalizeAssignmentCollection` | Retention completion reduction | `internal/retention/worker.go:139` | S6 (protect pending-result evidence) |
| `internal/store/workflow_action_failures.go:80`, `:265` | `applyWorkflowActionExhaustionTx` via `ApplyNextWorkflowActionFailureEscalation` | Action exhaustion reduction to Human Handoff | `internal/workflowaction/failure_worker.go:51` | S8 (integrate result-delivery failure) |
| `internal/store/turns.go:460` | `BeginAgentTurnRecovery` | No reducer; live handoff into recovery | `internal/agentturn/execution_worker.go:817` | S7, moved in S9 |
| `internal/store/turns.go:674`, `:712`; `internal/store/startup_recovery.go:36`, `:128` | `RecoverExpiredAgentTurn`, `recoverExpiredAgentTurnTx`, `ClaimAndRecoverExpiredAgentTurn`, `FenceDuplicateAgentTurnRuntime` | No reducer; enqueue stop and mutation jobs | `internal/startup/reconciler.go:109`, `:204`, `:218`; `internal/startup/monitor.go:52` | S6 (recognize a published pending result), moved in S9 |
| `internal/store/workflow.go:1540-1590` | definition-incompatible handoff inside event application | Calls `recoverExpiredAgentTurnTx` and sets `DEFINITION_HANDOFF` continuation | event intake | S7 (keep continuation through publication) |

### 3.2 Legacy paths retained in phase one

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
| `internal/agentturn/runtime.go:106`, `:145`, `:209-210`, `:225`, `:271` | Launcher defaults to the built-in catalog and looks up the Role policy at launch | S2 (explicit grant), S4 (materializer returns checked policy), S9 (moved) |
| `internal/agentturn/execution_worker.go:97`, `:132`, `:179-184`, `:194` | Worker validates Definition Roles against the catalog | S4, S9 |
| `internal/agentturn/execution_worker.go:274`, `:305` | Role credential authority for launch credentials and the Reviewer pre-launch check | S9 (behind a trusted resource adapter) |
| `internal/agentturn/stop_worker.go:51`, `:69`, `:91-92`, `:97` | Stored but never read | S9 (remove with the move) |
| `internal/agentturn/envelope.go:83-84` | `BuildEventEnvelope` reads Role policy for the prompt | S4 (`PromptPreparer`) |
| `internal/runtime/pi/turn.go:73` | Pi builds a one-Role catalog from the request | S4 |
| `internal/runtime/pi/diagnostic.go:33`, `:43` | Diagnostic fixture Profile | S4 |
| `internal/mcp/gateway.go:105`, `:248`, `:291-294`, `:347`, `:355` | Gateway defaults the catalog, validates tool names, and selects the Role grant at `Register` | S2 (zero grant), S5 (compiled grant input) |
| `internal/mcp/tools.go:140-141`, `:204`, `:249-254` | `capabilitiesForRole`, `toolsForScope` (empty `AllowedTools` expands to the Role grant), `validatePolicyTools` | S2, S5 |
| `internal/mcp/backend.go:143`, `:159`, `:200-206`, `:215`, `:777`, `:1402`, `:1476` | `submitReview`, `validateInvocation`, `credential` select Role credential authority | S5, S7a |
| `internal/mcp/reconciler.go:63`, `:74`, `:86-93`, `:620`, `:649` | `credentialForTool`, `validReconciliationScope`, including `retiredRoleRecoveryAuthority` | S7a (keep the retired-Role exception) |
| `internal/store/store.go:20`, `:26`, `:41`, `:54`, `:112-114` | Store configuration and Role validation | Retained; neutral ports must not require it (S5, S9, audited in S11) |
| `internal/store/turns.go:2129` | `bindReviewerActorForSubmitReview` Reviewer authority during mutation recording and recovery | S5 (bound through the legacy adapter), S7 |
| `internal/store/mutation_recovery.go:87` | `GetAgentTurnRuntimeCleanupContext` reads `DiscardWorkspace` | S7, S9 |
| `internal/store/settlement.go:856`, `:889` | Live settlement Role checks | S6 |
| `internal/store/workflow_acknowledgements.go:69` | `AcknowledgePendingEventReconciliationFailure` fallback Role | Retained |
| `internal/store/workflow_acknowledgements.go:659` | `normalizeSuccessorIntent` Change Proposal requirement | Retained |
| `internal/store/workflow_acknowledgements.go:804` | `GetClosureMutationReconciliationContext` Role check | S8 |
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
S5 builds the registration-bound ledger on the same fence, so `ValidateTurnFence(ctx, lease)` becomes `fence.Validate(ctx)` and per-Session serialization keys on `Authority().Key.AgentSessionID`.
`TokenScope.Lease` is replaced by the bound fence and ledger in S5, not by exporting the lease.
The PostgreSQL binding for both slices is one adapter that wraps `store.Store.ValidateTurnFence` with a privately held `store.AgentTurnLease` and maps `store.ErrAgentTurnFenceLost` to `ErrAuthorityLost`.
No production code for these contracts is added in S1; whichever of S3 and S5 lands first adds them with its red dependency test.
