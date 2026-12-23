# Pi gate assertion map (F1b)

This map accounts for every assertion of the legacy Pi workflow and recovery gates at tag `phase2-legacy-baseline`.
Phase-two plan section 6.6 re-pointed these gates to a test-only coordinator (`internal/store/testcoordinator`), whose owner was not a Workflow; V1 to V7 moved every path to the configurable coordinator, and F2 deleted the test-only coordinator (see "F2: the test-only coordinator deleted").
Platform assertions stay in the rewritten gates.
Legacy business assertions (Workflow state, admission, settlement, corroboration, Human Handoff jobs) leave the gates and are covered by the F0b goldens in `internal/scenario/testdata/baseline/`.
The goldens pin externally observable GitHub behavior only, so a business assertion about internal state or prompt content counts as covered only where its observable consequence is in a golden.
Assertions with no covering golden are listed explicitly in the last section; none is dropped silently.

Files: `pi_workflow_integration_test.go` (W), `pi_recovery_integration_test.go` (R), `pi_state_recovery_integration_test.go` (S), and the deleted `pi_planning_integration_test.go` (P).

## Platform assertions kept

| Assertion | Legacy | Rewritten |
| --- | --- | --- |
| Turn completes through the production execution worker, Pi adapter, backend, and gateway | W main loop | W main loop, `requireCompleted` on the delivered result |
| `no-pr-target`: exactly one PR opened, 2 explicit `no_pr_target` absences before `open_pr` and 2 successful reads after (`get_pull_request`, `list_review_threads`; since V2 without `get_handoff`, see below, and since slice S5 of M8 without `list_pull_request_reviews`, which reads no pull request any more) | W `no-pr-target` | W `no-pr-target` |
| No provider key, repository credential, or MCP token in `session.jsonl` | W `no-pr-target`, main, refresh | W `requireSecretFreeHistory` in all three |
| Clarification keeps one Participant and Session across three rounds, for Developer and Reviewer | W `clarification` | W `clarification` |
| Bounded `get_collaboration_record` retrieval with more than 1 MiB of history | W `clarification-large-history` | W `clarification-large-history` |
| Real Pi reads durably deliver the pending input batch | W `clarification-large-history` | W `clarification-large-history` |
| No Runtime Process is kept while a question waits | W `clarification` (`active=0`) | W `requireRuntimeRemoved` |
| Normal publication and native review after clarification (1 PR, 1 review) | W `clarification` | W `clarification` |
| A clarification request with more questions than a round admits reaches the Store's authoritative admission, not Pi schema validation, and its replay returns the same rejection (`question_limit_exceeded`) | P | W `clarification` (rejection round in each Session) |
| A request that rewords a stable question identity is a durable request rejection with `next_action` `correct_arguments_new_operation`, no outcome, round, or reference, replayed deterministically (`question_identity_content_changed`) | P | W `clarification` (rejection round in each Session) |
| A resolution citing another question's answer is a durable resolution rejection, `recorded` false and `application` `not_applied`, replayed deterministically (`response_not_valid_for_question`) | P | W `clarification` (rejection round in each Session) |
| A rejected resolution is the origin of no interpretation | P | W `clarification` |
| An assessment's `corrects` keeps correction provenance, and the corrected question is explicitly reinterpreted, leaving nothing unresolved | P | W `clarification` |
| Refresh keeps the retained Participant, Session, and `RuntimeSessionID` | W `default-branch-refresh` | W `default-branch-refresh` |
| `refresh_default_branch` reached through Pi MCP discovery, status `current`, for Developer and Reviewer | W `default-branch-refresh` | W `default-branch-refresh` |
| Snapshot capability never rebinds the Participant's Runtime Profile image | W `default-branch-refresh` | W `default-branch-refresh` |
| Default branch advanced after workspace preparation | W `default-branch-refresh` | W `default-branch-refresh` |
| Turn scratch is cleaned and assignment caches are kept | W main loop | W main loop |
| Durable Pi binding: `RuntimeSessionID` equals the Session ID | W main | W main |
| Complete long transcript retained: 6 long messages, more than 2 MiB, no entry over 1 MiB | W main | W main |
| Reviewer workspace is discarded | W main | W main (`DiscardWorkspace` on the Reviewer Turn) |
| Reviewer CI read exercised exactly once | W main (`ciReads`) | W main (`reviewerCIReads`) |
| Exactly one PR and one approved native review | W main | W main |
| Step budget 1, 3, 5: `Used` equals the limit with summary, stopped, and complete evidence | W `step-budget-*` (from `agent_turns.outcome`) | W `step-budget-*` (from the delivered `PromptResponse.StepBudget`) |
| The platform never launches an unrequested Turn after a bounded one | W `step-budget-*` ("exhaustion retried") | W `step-budget-*` (for every limit) |
| Slow repository bootstrap over 30s, hook completes, Turn completes and publishes | W `TestPiSlowRepositoryBootstrap` | W `TestPiSlowRepositoryBootstrap` |
| Live writer blocks offline state recovery | S | S |
| Export binding, collection fence, readiness, protected-image availability, compatibility import idempotence and immutability, no Participant rebinding, candidate and backend binding mismatches, relocation, lost-state detection | S | S (unchanged) |
| Startup timeout: `DeadlineExceeded` and `ErrUnknownEffect`, one execution, no PR | R `startup-timeout` | R `startup-timeout` |
| Expired execution enters fenced recovery | R (`RecoverExpiredAgentTurn`) | R (`ExecutionRecovery().RecoverNextExpired`) |
| Lost creation response keeps recovery ownership | R `restart-during-creation` | R `restart-during-creation` |
| Fault happens after prompt admission and never invents a settled outcome | R execution faults | R execution faults |
| Expired MCP authority is rejected and admits no mutation | R `mcp-expiry` | R `mcp-expiry` |
| Transport loss is not a stop; exit 137 and resource exhaustion exit evidence | R execution faults | R execution faults |
| Unconfirmed stop cleanup is `ErrUnknownEffect` and creates no terminal evidence | R `cleanup-failure` | R `cleanup-failure` |
| Stale fence and stale mutation admission after lease expiry | R `lease-expiry` (`ErrAgentTurnFenceLost`) | R `lease-expiry` (`execution.ErrAuthorityLost`) |
| Fresh Store, backend, and workspaces recover only from persisted facts, with startup reconciliation | R | R `restart` (the same owner reattaches) |
| Recovery barrier before a confirmed stop | R (`ErrAgentTurnRecoveryUnsettled`, no replacement claim) | R (no delivered result, `ErrSessionBusy`, no claim) |
| An unconfirmed stop keeps the barrier; the fresh stop worker completes stop, capture, and removal | R `recover` | R `recover` |
| Removed resource invents no exit evidence; exact cleanup is idempotent | R | R |
| Successor keeps Participant and Session with a greater epoch | R `assertSuccessorAllowed` | R `assertSuccessorAllowed` |
| Stale execution ledger refuses a new reservation | R (`ErrAgentTurnFenceLost`) | R (`execution.ErrAuthorityLost`) |
| Interrupted publication capture: nothing reaches the remote, no PR, no sealed capture, later terminal observation works | R `interrupted-publication-capture` | R `interrupted-publication-capture` |
| Bounded mutation recovery: three unresolved attempts, then no further retry | R `interrupted-publication-capture` | R `interrupted-publication-capture` |
| Interrupted publication is never blindly repeated | R `interrupted-publication-capture` | R `interrupted-publication-capture` |
| Lost review response: one UNKNOWN or RECONCILING `submit_review`, one GitHub call | R `lost-terminal-mutation-response` | R `lost-terminal-mutation-response` |
| Reconciliation finds the review without repeating it, and is idempotent | R `lost-terminal-mutation-response` | R `lost-terminal-mutation-response`, plus the invocation is SUCCEEDED |
| Concurrent Turns never share Session, Participant, or MCP authority | R `concurrent-turns` | R `concurrent-turns` (two owners) |
| Each process reads only its own Issue through its own token | R `concurrent-turns` | R `concurrent-turns` |
| One Turn's cleanup and stale exact cleanup never stop its neighbor | R `concurrent-turns` | R `concurrent-turns` |
| Retained Session isolation between concurrent Turns | R `concurrent-turns` | R `concurrent-turns` |
| Detached concurrent prompts end Unknown with an error | R `concurrent-turns` | R `concurrent-turns` |
| Publication and handoff acknowledged before a cleanup failure; Reviewer blocked until the stop is confirmed | R `post-publication-cleanup` | R `post-publication-cleanup` |
| Reviewer launches after cleanup recovery and nothing is replayed (1 PR, 1 review) | R `post-publication-cleanup` | R `post-publication-cleanup` |
| Clarification restart: question published once, no retry, no Runtime Process during the wait | R `clarification-restart` | R `clarification-restart` |
| Clarification restart keeps the permanent target `R1` as the current round | R `clarification-restart` | R `clarification-restart` |
| The answer schedules a continuation in the same Participant and Session carrying exactly that response | R `clarification-restart` | R `clarification-restart` (greater epoch, rendered `human_input`; since V6 the answer delivered to the continued Turn) |

The rewritten gates add platform assertions the legacy gates did not make.
Every recovered result is delivered once through ResultDeliveries with a `Recovery` ending.
Unresolvable mutation reconciliation reports `MutationReconciliationExhausted` with its diagnostic.
Exit 137 without OOM evidence is not reported as an OOM.

## Legacy business assertions removed, with covering golden

| Assertion | Legacy | Covering golden |
| --- | --- | --- |
| Workflow reaches Reviewing after the Developer Turn and PRReady after the review | W main, `no-pr-target`, `clarification`, slow bootstrap; S; R mutation faults and post-publication cleanup | `activation-to-pr`, `review-approve` |
| Failed CI routes back to Developing without creating a Reviewer or an active Turn | W `ci-repair` | `ci-fail-repair-limit` |
| CI repair Turn in the same Participant and Session with purpose `CI_REPAIR` | W `ci-repair` | `ci-fail-repair-limit` (the repair push follows on the same branch) |
| CI repair succeeds, then review completes to PRReady | W `ci-repair` | `ci-pass-then-review` |
| Pending CI does not admit the Reviewer and allocates no runtime work; deferred admission resumes | W main | `ci-pass-then-review`, `ci-timeout` |
| Clarification sets `clarification_waiting`, schedules no job, and consumes no infrastructure retry | W `clarification`, R `clarification-restart` | `clarification-round-trip` |
| Default-branch refresh follows a new Attempt after NeedsHuman | W `default-branch-refresh` | `handoff-and-resume` |
| A long Turn reporting blocked settles BLOCKED and the Workflow reaches NeedsHuman | W `long blocked completion` | `blocked-outcome-handoff` |

## Legacy assertions with no covering golden

Each assertion below is either removed by design or re-established by a named phase-two slice scenario.
None is dropped silently.

| Assertion | Legacy | Re-established by |
| --- | --- | --- |
| Planner Workflow: planning Turns, `complete_planning`, `publish_plan_checkpoint`, plan checkpoints, their non-publication reasons (`late_input`, `historical_decisions_unresolved`), and the five-question Planner limit | P, and the `planning` subtest of W | Legacy-only, removed by design: the Planner Stage was deleted (phase-two plan, Q26); the clarification-tool assertions of P (`question_limit_exceeded` at the Store's admission, `question_identity_content_changed`, `response_not_valid_for_question`, no invented interpretation origin, `corrects` provenance) are kept in W `clarification`, listed above; milestone M6 adds a configured planning Stage back, whose gate case is listed in "M6 P6: a real Pi planning Turn" |
| Mutation reconciliation exhaustion leads to NeedsHuman with exactly one `PUBLISH_HUMAN_HANDOFF` job whose reason is `agent_turn_mutation_reconciliation_exhausted` | R `interrupted-publication-capture` | V3: R `interrupted-publication-capture` requires the Human Handoff itself (`requireStageHandoff` with cause `MUTATIONS_UNRECONCILED`, see "V3: Human Handoff in the gates"); the platform evidence (`MutationReconciliationExhausted`) stays in R |
| Step-budget exhaustion (limits 1 and 3) settles with `step_budget_exhausted`, moves the Workflow to NeedsHuman, and is not retried, while limit 5 reaches Reviewing | W `step-budget-*` | V3: W `step-budget-*` requires the Human Handoff of limits 1 and 3 (`requireStageHandoff` with cause `STEP_BUDGET_EXHAUSTED`) and the completed walking skeleton of limit 5 (`requireStageCompleted`); the budget evidence and the absence of an unrequested Turn stay in W |
| CI repair usage is 1 during repair and resets to 0 after a successful repair | W `ci-repair` | V4 `ci-fail-repair-limit` scenario |
| The Reviewer prompt carries the actual successful admission context (`review_start`, `completed_ci`, `terminal_success`) | W main | V2 and V4 admission inputs |
| The CI repair prompt carries the scoped repair context (`ci_repair.repair_usage`, `release_reason=failed_ci`, available PR context) | W `ci-repair`, the `CI_REPAIR` branch of `agent/pi/qualification/turn.mjs` | V2 and V4 admission inputs |
| Terminal corroboration recovers a durable terminal intent after a cleanup failure, and a second corroboration finds nothing | R `post-publication-cleanup`, `clarification-restart`, `lost-terminal-mutation-response` | Legacy-only, removed by design: in 2.0 the owner consumes the recovered result from ResultDeliveries, which R asserts |

## Fixture changes

The `long-blocked` mode of `agent/pi/qualification/turn.mjs` called the removed `report_blocked` tool; it is now `long-idle`, a long retained transcript without any tool, used as the source Session of the refresh gate.
F1b deleted the `planning` and `CI_REPAIR` branches of `turn.mjs`, which no gate reaches; their assertions are mapped above.
F1b also deleted the `implementation_handoff` check of `turn.mjs`, which required the accepted plan pair and its original request in a Developer envelope; no producer of that handoff remains, so it is legacy-only planning, removed by design.
The `clarification` mode of `turn.mjs` gained a rejection round in each Session, which carries the clarification-tool assertions of the deleted `planning` branch: in the second Turn a 51-question request and a reworded stable question identity, each sent twice, and in the third Turn an assessment correcting the first answer, an invalid resolution sent twice, and the explicit reinterpretation of the first round; `clarification-restart` is unchanged.
Until F2, `turn.mjs` read the prompt envelope fields that the test coordinator rendered; since F2 no gate Turn renders that envelope (see "F2: the test-only coordinator deleted").

## V1: the gates on the configurable coordinator

Phase-two plan section 6.6: V1 rewires the gates from the test-only coordinator to the configurable coordinator, and no gate is paused, skipped, or narrowed.
Every platform assertion above stays where it is listed; V1 removes none.
V1 adds the coordinator's own completion to every Developer path that the configurable coordinator drives, in `requireStageCompleted` of W.

| Assertion | Gate |
| --- | --- |
| The Developer Turn is admitted on the configurable coordinator's result route (`coordinator.ResultRoute`) | W `no-pr-target`, main loop (Developer), `TestPiSlowRepositoryBootstrap` |
| Real Pi declares the Stage outcome through `complete_stage`, which succeeds exactly once with the `published` outcome | W `no-pr-target`, main loop (Developer), `TestPiSlowRepositoryBootstrap` |
| The coordinator records the declaration on its activation and completes the Attempt in its PostgreSQL repositories | W `no-pr-target`, main loop (Developer), `TestPiSlowRepositoryBootstrap` |
| The binding label reaches the coordinator through the real webhook Handler, the durable inbox, and the webhook Processor, and its delivery is `PROCESSED` | Every path the configurable coordinator drives (`bind` in `pi_gate_coordinator_integration_test.go`) |

The step-budget gates keep their platform assertions unchanged: a Turn that the budget stops is not required to declare.
Since V3 such a Turn moves the Work Item to Human Handoff instead of leaving its Attempt active (see "V3: Human Handoff in the gates").

### Which coordinator drives each path

Until F2 the configurable coordinator and the test-only coordinator shared one PostgreSQL Store, one MCP gateway, and one execution worker, whose TurnSource routed each claimed Turn by its owner kind, and `coordinatedModes` in `pi_gate_coordinator_integration_test.go` named the fixture modes whose Developer the configurable coordinator drove.
Since F2 the configurable coordinator drives every path through the production composition (see "F2: the test-only coordinator deleted").

| Path | Coordinator |
| --- | --- |
| W `no-pr-target` | Configurable |
| W main loop, Developer | Configurable |
| W main loop, Reviewer | Configurable since V2 (see "V2: the main Reviewer path on the configurable coordinator") |
| W `TestPiSlowRepositoryBootstrap` | Configurable |
| S `TestPiProtectedStateRecovery` | Configurable (its Developer Turn) |
| W `step-budget-*` | Configurable, with the limit as the Developer Profile's `max_steps`, from which the coordinator resolves the Turn's budget |
| W `clarification`, `clarification-large-history` | Configurable since V6 (see "V6: the clarification paths on the configurable coordinator") |
| W `default-branch-refresh` (both Developer Turns and the Reviewer) | Configurable since V7 (see "V7: the recovery matrix and the refresh gate on the configurable coordinator") |
| R `interrupted-publication-capture` | Configurable (its one Developer Turn), recovered and reconciled through the production recovery binding `store.CoordinatorExecutions` |
| R `clarification-restart` | Configurable since V6, for the Developer and the Reviewer (see below) |
| R, every other mode | Configurable since V7 (see "V7: the recovery matrix and the refresh gate on the configurable coordinator") |

In R `interrupted-publication-capture` every platform assertion stays: the configurable coordinator's recovery barrier is checked on its own route (no result to consume) and through the platform's `TurnRequests`, which refuses another Turn in the recovered Session with `ErrSessionBusy`, as it refuses the test-only coordinator's `Submit`.
Its bounded unresolved reconciliation runs through `store.CoordinatorExecutions`, so a real Pi gate exercises the production recovery binding.

`turn.mjs` checks that the Stage prompt names the `published` outcome, and ends the Stage with `complete_stage`, where a test-only coordinator Turn called `request_review` until F2.
A gate Turn without a fault mode (the main loop and the step-budget gates) runs with exactly the environment, and the `OMNIGREX_RUNTIME_ENV_KEYS`, that production binds; only a fault mode rebinds it, adding the mode, its control endpoint, and `OMNIGREX_PI_WORKFLOW_TURN`.

### `turn.mjs` prompt cross-checks that do not apply to Stage Turns

The configurable coordinator's prompt is the Stage's plain text (Q17: larger context comes through MCP tools), so the cross-checks of the test-only coordinator's JSON envelope have no counterpart in a Stage Turn.
None is dropped silently: each lives where the table says; the test-only coordinator column records where they lived until F2 deleted it.

| Cross-check | Stage Turns | Test-only coordinator Turns |
| --- | --- | --- |
| Turn identity: the envelope's `agent_turn_id` is the Turn the gate launched, and the Turn-scoped paths (`TMPDIR`, `GOTMPDIR`) name that Turn | A Stage prompt names no Turn. In a fault mode the gate names the Turn in `OMNIGREX_PI_WORKFLOW_TURN` and the path check stays exact; without one, `turn.mjs` requires both paths to name one Turn directory, and their binding to the Turn's identity is proven by `TestLauncherInjectsApprovedDiskBackedPathsIntoTurn` (`internal/turnexecution/launcher_test.go`) and `internal/workspace/turn_paths_test.go` | Unchanged: the envelope's `agent_turn_id`, cross-checked against `OMNIGREX_PI_WORKFLOW_TURN` in a fault mode |
| `no-pr-target` envelope: `schema_version` 2, `turn_purpose` `INITIAL_DEVELOPMENT`, Role `DEVELOPER`, `pull_request_context.status` `none`, no `pull_request_number` | The explicit initial absence stays asserted through the 3 successful `no_pr_target` reads before `open_pr` and the 3 successful reads after it (W `no-pr-target`); the Role is asserted when the gate binds the Issue (`bind` requires a Developer Turn request); `schema_version`, `turn_purpose`, and `pull_request_context` are envelope fields that a Stage prompt does not have | Unchanged in every test-only mode that renders the envelope |
| Role from `triggering_event.role` | `bind` requires the Developer Stage's Turn request to have Role Developer, and since V2 `chained` requires the review Stage's to have Role Reviewer | Unchanged |
| `request_review` handoff with the published `head_sha` | The Stage ends with `complete_stage` instead, which `requireStageCompleted` requires to succeed exactly once with the `published` outcome, whose evidence the coordinator checks against the head the Turn published | Unchanged |

### Gates the V1 coordinator cannot drive

The V1 coordinator composes one Stage, the Developer's, and its current Role Policy grants no clarification tool (V6 composes them with their coordinator ports).
So it cannot drive the Reviewer Turn of the main loop and of `default-branch-refresh`, the `clarification` and `clarification-large-history` gates, the second Developer Turn of `default-branch-refresh`, and the R modes `post-publication-cleanup` (Reviewer launch), `lost-terminal-mutation-response` (`submit_review`), and `clarification-restart`.
R `interrupted-publication-capture` moved to the configurable coordinator in V1 (above): its one Developer Turn is recovered and reconciled without a successor.
Every other R mode needs what the V1 coordinator cannot express, so it stays:
`startup-timeout` and the execution faults (`restart-during-creation`, `restart-during-prompt`, `lost-transport`, `runtime-exit-137`, `resource-exhaustion`, `lease-expiry`, `mcp-expiry`, `cleanup-failure`) end in `assertSuccessorAllowed`, a successor Turn in the recovered Session, and the restart modes also reattach a restarted owner; `concurrent-turns` launches two owners' Turns side by side and its `turn.mjs` branch reads each Turn's Issue from the envelope; `lost-terminal-mutation-response` loses a Reviewer's `submit_review`, `post-publication-cleanup` launches a Reviewer, and `clarification-restart` needs clarification.
The configurable coordinator expresses a successor Turn only through the retry semantics of V3 and V7.
No R mode loses a `complete_stage` or `open_pr` response; that the production recovery binding reconciles those reservations (FOUND for a recorded declaration or a published Pull Request, DEFINITELY_FAILED for a declaration that was not recorded) is proven on the PostgreSQL scenario target (`postgres_bindings_integration_test.go` in `internal/scenario/configurabletarget`).
These gates keep their platform assertions on the test-only coordinator (`internal/store/testcoordinator`) until the slice that composes their Stages and tools: V2 for review Stages, V6 for clarification, and V3 and V7 for recovery.
F2 deletes `internal/store/testcoordinator`.

## V2: the main Reviewer path on the configurable coordinator

Phase-two plan section 6.6: V2 moves the Reviewer Turn of the W main loop from the test-only coordinator to the configurable coordinator.
Every platform assertion of the main loop stays where it is listed above; V2 removes none.
The main loop's Issue is bound to `piGateReviewWorkflow` (`piGateReviewDefinition` in `pi_gate_coordinator_integration_test.go`), whose development Stage's `published` outcome emits `proposal.published`, which activates the review Stage with the Issue and the Change Proposal.
Every other coordinated mode keeps the walking skeleton `piGateWorkflow`, so the repository holds exactly one of the two Definitions in each gate.

| Assertion | Where it is asserted |
| --- | --- |
| The Developer's `published` declaration succeeds exactly once and leaves the Attempt `ACTIVE` for the review Stage | W main loop, `requireStageOutcome(..., "published", false)` |
| The Reviewer Turn is the configurable coordinator's: requested on `coordinator.ResultRoute` when it consumed the Developer's result, for the same Work Item, with Role Reviewer | W main loop, `chained` |
| The Reviewer runs in its own Participant with its own Agent Session, distinct from the Developer's (Q22) | W main loop, `chained` |
| The Reviewer's `approved` declaration succeeds exactly once, completes the Attempt, and records as its verified head the commit of the Reviewer App's native review (Q5) | W main loop, `requireStageOutcome(..., "approved", true)` and the head check |
| The native review is submitted once with the Reviewer credential authority (`reviewer-token`) and is `APPROVED` | W main loop, `reviewCalls`, `review.State`, and the fake's credential check |
| The Reviewer reads CI exactly once, its workspace is discarded, and its long Session history is retained and secret-free | W main loop, unchanged platform assertions, now on the configurable coordinator's Participant |

The gate's native review is attributed to `omnigrex-reviewer[bot]`, the Reviewer App, since the `review_approved` evidence admits only a review with Reviewer authority.
Since slice S5 of M8 the evidence is the Review that `submit_review` recorded, so the coordinator needs no credential of the Reviewer App for it.

### Fixture work for the implementer

`agent/pi/qualification/turn.mjs` recognises a Stage prompt and treats every Stage Turn as the Developer's.
For the main loop it must also drive the Reviewer's Stage Turn: read CI once, submit the native approval with `submit_review` on the Change Proposal head, and end the Stage with `complete_stage` and the `approved` outcome.
The Developer's Stage Turn ends with `complete_stage` and `published`, as in V1; neither Turn calls `request_review` or `get_handoff`, which the built-in Role Policy no longer grants.

### Gates that stay on the test-only coordinator after V2

`default-branch-refresh` keeps its Reviewer and second Developer Turn on the test-only coordinator, since its second Developer Turn is a successor Turn after review, which needs the changes-requested loop of V3.
`clarification` and `clarification-large-history` stay until V6.
The R modes `post-publication-cleanup` and `lost-terminal-mutation-response` launch a Reviewer outside a chained Workflow and stay with the rest of the recovery matrix until V3 and V7.

### The `get_handoff` read of `no-pr-target`, removed in V2

Before V2, `no-pr-target` also read `get_handoff`: an explicit `no_pr_target` absence before `open_pr`, and a `null` handoff after it.
V2 drops `get_handoff` and `request_review` from the built-in Role Policy, because nothing under the configurable coordinator records or consumes a handoff, and the gate composes that coordinator with `role.BuiltinPolicyCatalog()`.
So the read no longer applies, and `no-pr-target` asserts 3 absences and 3 reads.
That the built-in Role Policy grants neither tool is asserted by `TestBuiltinRolePolicyGrantsNoHandoffToolsWithoutAConsumer` (`internal/role/handoff_tools_test.go`).
The next Stage's context comes from its inputs instead: the review Stage's `change_proposal` input, which the main loop's Reviewer Turn uses.

## V3: Human Handoff in the gates

Phase-two plan section 6.6: V3 makes the Human Handoff of an activation without an agent-declared outcome expressible on the configurable coordinator, so the gates whose expected end is a Human Handoff now require it.
Every platform assertion above stays where it is listed; V3 removes none.
`requireStageHandoff` in W requires that the Turn was admitted on `coordinator.ResultRoute`, that no `complete_stage` declaration succeeded, that its Attempt is `HUMAN_HANDOFF` with a Handoff of the expected cause naming the Turn's activation, which recorded no outcome, and that the Developer App projected the default Human Handoff label `omnigrex:human-handoff` on the gate Issue without the COMPLETED label.

| Assertion | Where it is asserted |
| --- | --- |
| A Developer Turn stopped by its step budget (limits 1 and 3) declares nothing, and the coordinator moves the Work Item to Human Handoff with cause `STEP_BUDGET_EXHAUSTED` and requests no further Turn | W `step-budget-1`, `step-budget-3`, `requireStageHandoff` after the unchanged platform assertions |
| A Developer Turn with a budget of 5 declares `published`, which completes the walking skeleton's Attempt | W `step-budget-5`, `requireStageCompleted` |
| A Turn whose mutations recovery could not reconcile moves the Work Item to Human Handoff with cause `MUTATIONS_UNRECONCILED`, the equivalent of the legacy `PUBLISH_HUMAN_HANDOFF`, and the coordinator requests no successor Turn | R `interrupted-publication-capture`, `requireStageHandoff` after the bounded reconciliation, then no Turn for the execution worker |

### Gates that stay on the test-only coordinator after V3

`default-branch-refresh` stays.
Its source Developer Turn runs the `long-idle` mode, a long transcript without any tool, so on the configurable coordinator it declares no outcome and its Attempt moves to Human Handoff.
Its second Developer Turn is then a successor in the same Session after that Human Handoff, which only the resumption of V5 (`omnigrex:run`) or an outcome kind that needs no Change Proposal (V7's `done`) expresses; its Reviewer Turn follows the second Developer Turn.
So the gate needs neither V3 nor V6 alone, and it stays until V5 or V7.
V6 moves `clarification`, `clarification-large-history`, and `clarification-restart`, below.
The other R modes end in a successor Turn of the recovered Session (`assertSuccessorAllowed`), which the configurable coordinator expresses only with V7's infrastructure retry; V3 hands such a Turn's Work Item to a human instead, so they stay until V7.
On the configurable coordinator, a Turn that fenced recovery stopped, after its worker died or lost its lease, with or without an out-of-memory kill, hands off with cause `TURN_FAILED`, unless recovery could not reconcile its mutations, which is `MUTATIONS_UNRECONCILED` as in `interrupted-publication-capture`; a recovered Turn is never `NO_OUTCOME`.
The scenario `TestARecoveredTurnHandsOffTurnFailed` (`internal/scenario/configurabletarget`) pins that rule on the memory and PostgreSQL targets.
`post-publication-cleanup` and `lost-terminal-mutation-response` do not end in a Human Handoff, so V3 does not move them either; they stay with the rest of the recovery matrix until V7.

## V4: the CI gate in the gates

Phase-two V4 restores the CI assertions that F1b removed (V4 carry-over 5), on the configurable coordinator, wherever the gate can express them.
The main loop's Issue is bound to `piGateCIWorkflow`, the review chain behind the `github_checks` Stage `ci`, which reads the gate GitHub's `build` status through the coordinator's own CI reads (`DiscoverRequiredCI`, `ObserveCI`, and `VerifyCITarget` of `workflowQualificationGitHub`, whose `ciState` the gate sets).
The new W subtest `ci-repair` runs the legacy W `ci-repair` path on the same Workflow.
`agent/pi/qualification/turn.mjs` gained a `ci_fix` branch for the Developer's CI repair Stage, and its review Stage checks its CI result input.

| Legacy assertion | Where it is asserted |
| --- | --- |
| Pending CI does not admit the Reviewer and allocates no runtime work; deferred admission resumes | W main, `requireCIWaitAdmitsNothing` after three polls of the pending build, then `pollCI` after the build passed, which requests the Reviewer's Turn |
| Failed CI routes back to Developing without creating a Reviewer or an active Turn | W `ci-repair`: after the failed build the only new Turn request is the Developer's CI repair, the Work Item has no Reviewer Participant, and the execution worker has no other work |
| CI repair Turn in the same Participant and Session with purpose `CI_REPAIR` | W `ci-repair`: the `ci_fix` Turn's Participant and Session are the development Turn's (Q22); the purpose is the Stage name `ci_fix` (DIVERGENCES entry 4) |
| CI repair succeeds, then review completes to PRReady | W `ci-repair`: the repair publishes to the one Change Proposal, the repaired build passes, and the Reviewer's `approved` completes the Attempt |
| The Reviewer prompt carries the actual successful admission context (`review_start`, `completed_ci`, `terminal_success`) | W main and `ci-repair`: the review Stage's prompt carries the `ci.passed` event input of `ci` at the reviewed head, which `turn.mjs` requires (DIVERGENCES entry 16) |
| The CI repair prompt carries the scoped repair context (`ci_repair.repair_usage`, `release_reason=failed_ci`, available PR context) | W `ci-repair`: the `ci_fix` branch of `turn.mjs` requires the `ci.failed` event input of `ci` naming the failing `build` check and its conclusion, and the Change Proposal input; the repair usage has no prompt counterpart, because budgets are per Attempt (DIVERGENCES entry 17) |
| CI repair usage is 1 during repair and resets to 0 after a successful repair | Not in the gates: the scenario `TestTheCIRepairBudgetIsNotResetBySuccess` (`internal/scenario/configurabletarget`) pins the per-Attempt budget that replaces it (DIVERGENCES entry 17) |
| Reviewer CI read exercised exactly once | W main (`reviewerCIReads`), unchanged: the coordinator's own CI reads happen before the Reviewer's Turn |

## V6: the clarification paths on the configurable coordinator

Phase-two plan section 6.6: V6 moves the W `clarification` and `clarification-large-history` gates and the R mode `clarification-restart` from the test-only coordinator to the configurable coordinator (`pi_gate_clarification_integration_test.go`).
Every platform assertion of those paths listed above stays; V6 removes none.
Their Issue is bound to `piGateClarificationWorkflow` (`piGateClarificationDefinition`), the V2 development and review chain whose development and review Stages each also have a `needs_input` outcome of kind `needs_human_input`.
The second Developer Turn of `default-branch-refresh` stays on the test-only coordinator with that gate's Reviewer until V5 or V7, as the V3 section above explains.

| Assertion | Where it is asserted |
| --- | --- |
| Each Turn that asks publishes its question through `request_clarification` and declares `needs_input` through `complete_stage`, which succeeds exactly once, while the activation and its Attempt stay open | W `clarification`, `clarification-large-history`, R `clarification-restart`, `requireWaiting` |
| No Turn is requested, nothing is claimable, and no Runtime Process is kept while a question waits | W `clarification`, `requireRuntimeRemoved` and `requireNoTurnRequested`; R `clarification-restart` |
| The maintainer's answer reaches the Work Item through a signed `issue_comment` webhook, the durable inbox, and the webhook Processor with the production collaboration handler (`webhook.IssueCollaboration` over the coordinator's collaboration repository, `Store.CoordinatorRepositories().Collaboration`, as `cmd/omnigrex` composes it) | Every V6 path, `answer` |
| The answer schedules the waiting activation's next Turn: a new Turn request of the same Work Item, Attempt, activation, and Stage, in the same Participant and Agent Session (decision 0055, Q22) | W `clarification` (both Roles, two continuations each), R `clarification-restart`, `requireContinuation` |
| The Developer's third Turn declares `published` (Attempt still `ACTIVE`), which activates the review Stage, and the Reviewer's third Turn declares `approved`, which completes the Attempt | W `clarification`, `requireStageOutcome` |
| The rejection round of each Session, with the Store's authoritative admission, durable request and resolution rejections, and correction provenance | W `clarification`, `requireClarificationRejectionRound` over the Work Item owner's collaboration state |
| No provider key, repository credential, or MCP token in either retained Session | W `clarification`, `requireSecretFreeHistory` (new in V6) |
| A recovered Turn whose `needs_input` declaration was recorded before the crash keeps waiting after recovery, and the continuation's claim has a greater execution epoch in the same Session | R `clarification-restart` |

The test coordinator's `Answer`, `Collaboration`, and `UpdateCollaboration` are no longer used by these paths: the answer is a webhook, and the gate reads and seeds the Work Item owner's collaboration through `Store.GetCollaboration` and `Store.UpdateCollaboration` with the owner `(coordinator.OwnerKind, Work Item)`.

### `turn.mjs` in a clarification Stage Turn

A Stage prompt has no envelope, so `turn.mjs` takes what the `clarification` mode read from the envelope from the platform instead.
The Role's earlier Turns of the waiting activation are the earlier Stage prompts of its retained Session; a continued Turn retrieves every delivered input and every round with bounded `get_collaboration_record` reads from index 0, following `next_offset` and `next_index`, whatever the prompt inlines.
The Role's own rounds are those whose questions carry the Role's fixture identities, since a Stage Turn names no Participant.
The outcome name is the Stage prompt's `needs_human_input` outcome; a Turn that asked ends with `complete_stage` and that outcome, the Developer's last Turn with `complete_stage` and `published` instead of `request_review`, and the Reviewer's last Turn adds `complete_stage` and `approved` after its native review.

## V7: the recovery matrix and the refresh gate on the configurable coordinator

Phase-two plan section 6.6: V7 moves every remaining R mode and the W `default-branch-refresh` gate from the test-only coordinator to the configurable coordinator (`pi_gate_recovery_integration_test.go`).
Every platform assertion of those paths listed above stays; V7 removes none.
`coordinatedModes` in `pi_gate_coordinator_integration_test.go` now names every fixture mode, so the test-only coordinator drives no gate path; it remains only as fixture plumbing (the MCP gateway composition, `ExpireExecution`, and the owner restart of the restart modes) until F2 deletes it.

| Assertion | Where it is asserted |
| --- | --- |
| A recovered Developer Turn that declared no outcome is retried under the deployment-owned infrastructure retry limit instead of a Human Handoff: exactly one new Turn request of the same Work Item, Attempt, activation, and Stage, in the same Participant and Agent Session, with a greater execution epoch on `coordinator.ResultRoute`, while the Attempt stays `ACTIVE` without a Handoff and uses no new activation | R `startup-timeout`, `restart-during-creation`, `restart-during-prompt`, `lost-transport`, `runtime-exit-137`, `resource-exhaustion`, `lease-expiry`, `mcp-expiry`, `cleanup-failure`; `requireRetry`, then the unchanged `assertSuccessorAllowed` |
| Two owners' Turns run side by side: two Issues bound to the walking skeleton are two Work Items with their own owners | R `concurrent-turns`, `bindNeighbor` |
| The Developer's recovered result keeps its recorded `published` declaration, which activates the review Stage; the Reviewer launches only after the cleanup recovery, and nothing is replayed | R `post-publication-cleanup` |
| The Reviewer's lost `submit_review` response is reconciled as found against the Change Proposal at the head the recovered Turn's intent pinned; the coordinator retries the recovered Reviewer Turn, which declares `approved` on the reconciled native approval without a second review | R `lost-terminal-mutation-response` |
| The long-idle source Developer Turn ends its Stage with the `done` outcome, which needs no Change Proposal and emits the event of the refresh Stage: a second activation in the same Developer Participant and Session, followed by the review Stage | W `default-branch-refresh` (`long-idle`), `requireNewActivation` |

The successor Turn that the test-only coordinator submitted directly is now the coordinator's infrastructure retry: its Turn request is `<request>.r1`, whose `RetryOf` names the recovered request, so the platform continues the recovered Turn's mutation lineage.

## F2: the test-only coordinator deleted

Phase-two plan section 6.6: after V7 the test-only coordinator drove no gate path and remained only as fixture plumbing; F2 deletes `internal/store/testcoordinator` and the integration-only store reads that served it (`internal/store/testcoordinator_integration.go`), and re-homes that plumbing onto the production composition of the configurable coordinator.
No gate is paused, skipped, or narrowed, and no assertion is removed.

| Plumbing | Before F2 | Since F2 |
| --- | --- | --- |
| MCP gateway composition | `testcoordinator.New` composed the GitHub group with test handoff grants (`mcptest.HandoffTools`), the clarification group, and `complete_stage` | `attach` in `pi_workflow_integration_test.go` composes the gateway from `githubprovider.Capabilities`, the tool set `cmd/omnigrex` serves, over the GitHub capability group with the built-in Role Policy |
| Execution and recovery binding | `piGateApplications` routed claims and mutation recoveries by owner kind between the two coordinators | `applications` returns the production binding `store.CoordinatorExecutions`, used by the execution worker, every direct claim, and mutation recovery; it only observes the MCP registration issued to each launched Turn |
| Result routes | `testcoordinator.Route` and `coordinator.ResultRoute` | `coordinator.ResultRoute` alone, as `cmd/omnigrex` registers it |
| Execution expiry | `testcoordinator.ExpireExecution` | `expireCoordinatorExecution` of the store integration suite, the same statements over the execution's authority chain |
| Owner restart of the restart modes | `restart` reattached the test coordinator of the same owner, revoked every registration it issued, and required the reattached owner to be the same | `restart` composes a fresh gateway, coordinator, launcher, and worker over the reopened Store; the detached gateway with every registration it issued is no longer served, as a stopped process loses them; and the restarted composition must read the bound Work Item with the same Developer Participant and Agent Session, and the same Reviewer ones once the review Stage ran, from the persisted repositories |
| Collaboration seeding of `clarification-large-history` | `Store.UpdateCollaboration` in the integration-only `testcoordinator_integration.go` | The same method in `internal/store/export_test.go`, compiled only into test binaries |

Branches that only a test-only coordinator Turn could take are gone from the gate helpers: `submitTurn`, `deliver`, `participant`, `assertRecoveryBarrier`, `requireRecovered`, and `assertSuccessorAllowed` now fail the gate if they meet a Turn that is not the configurable coordinator's, where they previously routed it to the test-only coordinator.
`requireSecretFreeHistory` checks the bearer token of every registration issued to a launched Turn, which `applications` observes, and of every request that reached the gateway (`observedBearers`), and fails if no registration was issued; this replaces the test-only coordinator's own registration list, which held no registration since V7 because that coordinator no longer submitted any Turn.
F2 also deleted the non-Stage branches of `agent/pi/qualification/turn.mjs`: the JSON envelope, `request_review`, the envelope cross-checks in the table above, and the envelope's inline collaboration projection retrieval.
Every gate prompt is now required to be a Stage prompt (`not a Stage prompt` fails the Turn), so no gate Turn can silently take a removed branch.

## M6 P6: a real Pi planning Turn

M6 plan section 6.1, slice P6: the W case `planning-publishes-plan` runs a real Pi Turn of the `PLANNER` Role through the production execution worker, Pi adapter, backend, and MCP gateway (`pi_gate_planning_integration_test.go`).
Its Issue is bound to `piGatePlanningWorkflow` (`piGatePlanningDefinition`), one `planning` Stage of the `planner` Profile whose `planned` outcome, of kind `plan_published`, comments with the plan through `github_comment` with `include_agent_output` and ends the Attempt.
The gate repository holds the `planner` Profile alone.
No earlier assertion moves or is removed.

| Assertion | Where it is asserted |
| --- | --- |
| The binding requests a Turn of the first Stage in a Participant of the `PLANNER` Role on `coordinator.ResultRoute` | W `planning-publishes-plan`, `bindFirstStage` in `pi_gate_coordinator_integration_test.go` |
| Real Pi declares `planned` through `complete_stage`, which succeeds exactly once, and the Attempt completes | W `planning-publishes-plan`, `requireCompleted` and `requireStageOutcome` |
| The activation records the declared output and summary as written, as plan revision P1 of the default-branch commit the Turn investigated | W `planning-publishes-plan`, `declaredActivation` |
| The Issue gets one comment with the action's text and every line of the plan as a whole line, so the output renders as Markdown and is not quoted | W `planning-publishes-plan` |
| The Issue shows the `completed` indicator and not the `human_handoff` one | W `planning-publishes-plan` |
| The planning Turn opens no Pull Request, and the execution worker runs nothing after the plan ended the Attempt | W `planning-publishes-plan` |
| The Planner workspace is discarded, no Runtime Process is kept, and the retained Session holds no provider key, repository credential, or MCP token | W `planning-publishes-plan`, `requireRuntimeRemoved` and `requireSecretFreeHistory` |

### `turn.mjs` in a planning Stage Turn

`turn.mjs` takes the Role `PLANNER` when the Stage prompt lists an outcome of kind `plan_published`.
It fails the Turn when the Planner's tools lack `complete_stage` or include `publish_changes`, `open_pr`, or `submit_review`.
The Turn reads `README.md` with `bash`, then declares the prompt's `plan_published` outcome through `complete_stage` with the gate's plan as its `output`, and retains no long transcript.
