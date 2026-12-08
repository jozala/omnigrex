# Pi gate assertion map (F1b)

This map accounts for every assertion of the legacy Pi workflow and recovery gates at tag `phase2-legacy-baseline`.
Phase-two plan section 6.6 re-points these gates to the test-only coordinator (`internal/store/testcoordinator`), whose owner is not a Workflow.
Platform assertions stay in the rewritten gates.
Legacy business assertions (Workflow state, admission, settlement, corroboration, Human Handoff jobs) leave the gates and are covered by the F0b goldens in `internal/scenario/testdata/baseline/`.
The goldens pin externally observable GitHub behavior only, so a business assertion about internal state or prompt content counts as covered only where its observable consequence is in a golden.
Assertions with no covering golden are listed explicitly in the last section; none is dropped silently.

Files: `pi_workflow_integration_test.go` (W), `pi_recovery_integration_test.go` (R), `pi_state_recovery_integration_test.go` (S), and the deleted `pi_planning_integration_test.go` (P).

## Platform assertions kept

| Assertion | Legacy | Rewritten |
| --- | --- | --- |
| Turn completes through the production execution worker, Pi adapter, backend, and gateway | W main loop | W main loop, `requireCompleted` on the delivered result |
| `no-pr-target`: exactly one PR opened, 4 explicit `no_pr_target` absences before `open_pr` and 4 successful reads after | W `no-pr-target` | W `no-pr-target` |
| No provider key, repository credential, or MCP token in `session.jsonl` | W `no-pr-target`, main, refresh | W `requireSecretFreeHistory` in all three |
| Clarification keeps one Participant and Session across three rounds, for Developer and Reviewer | W `clarification` | W `clarification` |
| Bounded `get_collaboration_record` retrieval with more than 1 MiB of history | W `clarification-large-history` | W `clarification-large-history` |
| Real Pi reads durably deliver the pending input batch | W `clarification-large-history` | W `clarification-large-history` |
| No Runtime Process is kept while a question waits | W `clarification` (`active=0`) | W `requireRuntimeRemoved` |
| Normal publication and native review after clarification (1 PR, 1 review) | W `clarification` | W `clarification` |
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
| The answer schedules a continuation in the same Participant and Session carrying exactly that response | R `clarification-restart` | R `clarification-restart` (greater epoch, rendered `human_input`) |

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

These are reported explicitly; each is either removed by design or must be pinned by a V1 scenario.

1. Planner Workflow (P, and the `planning` subtest of W): planning Turns, `complete_planning`, `publish_plan_checkpoint`, and plan checkpoints.
   No golden covers it, because the Planner Stage was deleted by design (phase-two plan, Q26).
2. Mutation reconciliation exhaustion leads to NeedsHuman with exactly one `PUBLISH_HUMAN_HANDOFF` job whose reason is `agent_turn_mutation_reconciliation_exhausted` (R `interrupted-publication-capture`).
   No golden exercises reconciliation exhaustion; the platform evidence (`MutationReconciliationExhausted`) stays in R, but the coordinator's handoff reaction needs a V1 scenario.
3. Step-budget exhaustion (limits 1 and 3) settles with `step_budget_exhausted`, moves the Workflow to NeedsHuman, and is not retried, while limit 5 reaches Reviewing (W `step-budget-*`).
   No golden exercises a step budget; the budget evidence and the absence of an unrequested Turn stay in W.
4. CI repair usage is 1 during repair and resets to 0 after a successful repair (W `ci-repair`).
   No golden observes the counter or its reset.
5. The Reviewer prompt carries the actual successful admission context (`review_start`, `completed_ci`, `terminal_success`) (W main).
   Goldens pin GitHub effects, not prompt content.
6. The CI repair prompt carries the scoped repair context (`ci_repair.repair_usage`, `release_reason=failed_ci`, available PR context), enforced by the `CI_REPAIR` branch of `agent/pi/qualification/turn.mjs`.
   Goldens pin GitHub effects, not prompt content.
7. Terminal corroboration recovers a durable terminal intent after a cleanup failure, and a second corroboration finds nothing (R `post-publication-cleanup`, `clarification-restart`, `lost-terminal-mutation-response`).
   Legacy-only mechanism: in 2.0 the owner consumes the recovered result from ResultDeliveries, which R asserts.

## Fixture changes

The `long-blocked` mode of `agent/pi/qualification/turn.mjs` called the removed `report_blocked` tool; it is now `long-idle`, a long retained transcript without any tool, used as the source Session of the refresh gate.
The `planning` and `CI_REPAIR` branches of `turn.mjs` are no longer reached by any gate; V1 removes or rewires them with the configurable coordinator.
`turn.mjs` still reads the prompt envelope fields the test coordinator must render (see the API header of `pi_workflow_integration_test.go`).
