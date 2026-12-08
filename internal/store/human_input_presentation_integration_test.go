//go:build integration

package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/legacycoordinator/githubeffects"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
)

func TestHumanInputPresentationRacesRetainContinuation(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	for n, role := range []workflow.Role{workflow.RolePlanner, workflow.RoleDeveloper, workflow.RoleReviewer} {
		for m, mode := range []string{"success", "unknown-outcome", "expired", "late-expired", "late-expired-enqueue-failure", "late-expired-enqueue-failure-crash"} {
			t.Run(fmt.Sprintf("%s/%s", role, mode), func(t *testing.T) {
				database := databases[0]
				head := "current-head"
				if role == workflow.RolePlanner {
					head = ""
				}
				fixture, lease, _ := prepareOpenSettlementTurn(t, database, pool, ctx, 1200+20*n+m, role, head)
				request := json.RawMessage(`{"operation_id":"question","questions":[{"id":"Q1","body":"Compatibility?"},{"id":"Q2","body":"Retention?"}]}`)
				mutation, err := database.ReserveMutation(ctx, lease, store.MutationSpec{ToolName: "request_clarification", OperationID: "question", Request: request, ExternalService: "github", ExternalResourceID: "fixture"})
				if err != nil {
					t.Fatal(err)
				}
				if _, err = database.StartMutation(ctx, lease, mutation.ID); err != nil {
					t.Fatal(err)
				}
				round, err := database.RequestClarification(ctx, lease, mutation.ID, []collaboration.Question{{ID: "Q1", Body: "Compatibility?"}, {ID: "Q2", Body: "Retention?"}}, nil)
				if err != nil {
					t.Fatal(err)
				}
				if err = database.ConfirmClarificationPublication(ctx, fixture.workflowID, round.ID, collaboration.Source{Channel: "fixture", ID: "published"}); err != nil {
					t.Fatal(err)
				}
				raw, _ := json.Marshal(map[string]any{"outcome": "CLARIFICATION_WAIT", "round_id": round.ID})
				if err = database.CompleteMutation(ctx, lease, mutation.ID, raw); err != nil {
					t.Fatal(err)
				}
				if err = database.CloseMutationAdmission(ctx, lease); err != nil {
					t.Fatal(err)
				}
				settled, err := settleLiveTurn(t, database, ctx, lease, store.AgentTurnSettlementObservation{ObservedAt: time.Now(), Outcome: workflow.TurnOutcomeClarificationWait, Completion: store.AgentTurnCompletion{Status: store.AgentTurnSucceeded}})
				if err != nil {
					t.Fatal(err)
				}
				if settled.SuccessorJobID != "" {
					t.Fatal("autonomous continuation during wait")
				}
				// Isolate this overlay test from Stage-label fixture setup jobs.
				if _, err = pool.Exec(ctx, `UPDATE jobs SET status='CANCELLED',completed_at=clock_timestamp() WHERE kind='RECONCILE_GITHUB_LABELS' AND status='AVAILABLE' AND COALESCE((payload->>'human_input_only')::boolean,false)=false`); err != nil {
					t.Fatal(err)
				}
				var labelJob string
				if err = pool.QueryRow(ctx, `SELECT id::text FROM jobs WHERE workflow_id=$1 AND idempotency_key LIKE 'human-input-presentation:%' ORDER BY created_at DESC LIMIT 1`, fixture.workflowID).Scan(&labelJob); err != nil {
					t.Fatal(err)
				}
				if err = prioritizeFixtureJob(pool, ctx, labelJob, store.WorkflowActionQueue, store.ReconcileGitHubLabelsJobKind); err != nil {
					t.Fatal(err)
				}
				input := store.HumanInputSubmission{WorkflowID: fixture.workflowID, Command: collaboration.Command{Kind: "answer", Target: round.Reference, Body: "Preserve compatibility; retention undecided."}, Actor: collaboration.Actor{ID: "maintainer"}, Source: collaboration.Source{Channel: "fixture", ID: "reply"}, Authorized: true, At: time.Now()}
				// Invalid commands do not change the genuine wait or allocate continuation.
				invalid := input
				invalid.Source.ID = "invalid"
				invalid.Command.Target = "R999"
				if receipt, err := databases[1].AdmitHumanInput(ctx, invalid); err != nil || receipt.ResponseID != "" {
					t.Fatal(receipt, err)
				}
				var beforeVersion int64
				var visible bool
				if err = pool.QueryRow(ctx, `SELECT human_input_waiting,human_input_presentation_revision FROM workflows WHERE id=$1`, fixture.workflowID).Scan(&visible, &beforeVersion); err != nil || !visible || beforeVersion != 1 {
					t.Fatal(visible, beforeVersion, err)
				}
				admit := func() {
					t.Helper()
					if receipt, err := databases[1].AdmitHumanInput(ctx, input); err != nil || receipt.ResponseID == "" {
						t.Fatal(receipt, err)
					}
				}
				api := &inputOverlayAPI{}
				var expiredLease *store.JobLease
				if mode == "expired" {
					old, err := database.ClaimWorkflowGitHubEffectJob(ctx, store.ReconcileGitHubLabelsJobKind, "old-worker", time.Minute)
					if err != nil || old == nil || old.ID != labelJob {
						t.Fatal(old, err)
					}
					expiredLease = old
					for repeat := 0; repeat < 2; repeat++ {
						if err = database.BeginWorkflowGitHubLabelWrite(ctx, *old); err != nil {
							t.Fatal(err)
						}
					}

					observed, err := database.GetWorkflowGitHubEffectContext(ctx, *old)
					if err != nil || !observed.HumanInputWaiting {
						t.Fatal(observed, err)
					}
					// A completed remote write with lost acknowledgement survives process death.
					api.present = true
					admit()
					if _, err = pool.Exec(ctx, `UPDATE jobs SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, old.ID); err != nil {
						t.Fatal(err)
					}
					if _, err = database.AcknowledgeWorkflowGitHubEffect(ctx, *old, observed, json.RawMessage(`{}`)); !errors.Is(err, store.ErrWorkflowGitHubEffectFenceLost) {
						t.Fatal(err)
					}
					if err = database.BeginWorkflowGitHubLabelWrite(ctx, *old); !errors.Is(err, store.ErrWorkflowGitHubEffectFenceLost) {
						t.Fatal("expired write admitted", err)
					}
					forged := *old
					forged.LeaseToken = "00000000-0000-4000-8000-000000000001"
					if err = database.EnsureWorkflowGitHubLabelCorrection(ctx, forged); !errors.Is(err, store.ErrWorkflowGitHubEffectFenceLost) {
						t.Fatal("unproven correction", err)
					}
					for i := 0; i < 2; i++ {
						if err = databases[1].EnsureWorkflowGitHubLabelCorrection(ctx, *old); err != nil {
							t.Fatal(err)
						}
					}
					var retained int
					if err = pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE workflow_id=$1 AND idempotency_key LIKE 'human-input-lost-lease:%'`, fixture.workflowID).Scan(&retained); err != nil || retained != 1 {
						t.Fatal(retained, err)
					}

				} else {
					// Deterministic barrier: admission occurs inside the remote add, after
					// the worker's durable observation and before acknowledgement.
					if !strings.HasPrefix(mode, "late-expired") {
						api.onAdd = admit
					}
					api.unknown = mode == "unknown-outcome"
				}
				var workerStore githubeffects.VisibleEffectWorkerStore = databases[1]
				if strings.HasPrefix(mode, "late-expired-enqueue-failure") {
					workerStore = &failedLabelCorrectionStore{Store: databases[1]}
				}
				worker, err := githubeffects.NewLabelWorker(workerStore, handoffFixtureCredential{}, api, githubeffects.VisibleEffectWorkerConfig{ClaimOwner: "new-worker", LeaseDuration: time.Minute, IdlePollInterval: time.Millisecond, HeartbeatInterval: time.Second, RetryDelay: time.Millisecond})
				if err != nil {
					t.Fatal(err)
				}
				if strings.HasPrefix(mode, "late-expired") {
					api.beforeAdd = func() {
						admit()
						if _, err = pool.Exec(ctx, `UPDATE jobs SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, labelJob); err != nil {
							t.Fatal(err)
						}
						for n := 0; n < 10; n++ {
							done, err := worker.ProcessNext(ctx)
							if err != nil {
								t.Fatal(err)
							}
							if !done {
								break
							}
							if n == 9 {
								t.Fatal("unbounded newer-worker processing")
							}
						}
					}
				}
				processed, processErr := worker.ProcessNext(ctx)
				if !processed || (!strings.HasPrefix(mode, "late-expired") && processErr != nil) || (strings.HasPrefix(mode, "late-expired") && processErr == nil) {
					t.Fatal(processed, processErr)
				}
				api.beforeAdd = nil
				if mode == "late-expired" {
					var corrections int
					if err = pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE workflow_id=$1 AND idempotency_key LIKE 'human-input-lost-lease:%' AND status='AVAILABLE'`, fixture.workflowID).Scan(&corrections); err != nil || corrections != 1 {
						t.Fatal(corrections, err)
					}
				}
				if strings.HasPrefix(mode, "late-expired-enqueue-failure") {
					var obligations int
					if err = pool.QueryRow(ctx, `SELECT count(*) FROM workflow_github_label_writes WHERE workflow_id=$1`, fixture.workflowID).Scan(&obligations); err != nil || obligations != 1 {
						t.Fatal("missing durable uncertainty", obligations, err)
					}
					// Advance the durable probe deadline, without a timing-based sleep.
					if _, err = pool.Exec(ctx, `UPDATE workflow_github_label_writes SET next_probe_at=clock_timestamp() WHERE workflow_id=$1`, fixture.workflowID); err != nil {
						t.Fatal(err)
					}
				}
				// Start a healthy replacement, with no old in-memory retry state.
				worker, err = githubeffects.NewLabelWorker(databases[0], handoffFixtureCredential{}, api, githubeffects.VisibleEffectWorkerConfig{ClaimOwner: "restarted-worker", LeaseDuration: time.Minute, IdlePollInterval: time.Millisecond, HeartbeatInterval: time.Second, RetryDelay: time.Millisecond})
				if err != nil {
					t.Fatal(err)
				}
				api.onAdd = nil
				api.unknown = false
				// Drain ordinary durable corrections after the stale add/unknown response.
				for i := 0; i < 20; i++ {
					processed, err := worker.ProcessNext(ctx)
					if err != nil {
						t.Fatal(err)
					}
					if !processed {
						break
					}
					if i == 19 {
						t.Fatal("unbounded reconciliation")
					}
				}
				if api.present {
					t.Fatal("obsolete waiting label survived")
				}
				var outstanding int
				wantOutstanding := 0
				if strings.HasPrefix(mode, "late-expired-enqueue-failure") {
					wantOutstanding = 1
				}
				if err = pool.QueryRow(ctx, `SELECT count(*) FROM workflow_github_label_writes WHERE workflow_id=$1`, fixture.workflowID).Scan(&outstanding); err != nil || outstanding != wantOutstanding {
					t.Fatal("incorrect obligation discharge", outstanding, err)
				}
				admit() // source replay must not queue another continuation
				var version, stateRevision int64
				var prepares, turns, failures, reviews int
				var rawState []byte
				if err = pool.QueryRow(ctx, `SELECT w.human_input_waiting,w.human_input_presentation_revision,w.state_revision,(SELECT count(*) FROM jobs WHERE workflow_id=w.id AND kind='PREPARE_AGENT_TURN' AND status IN ('AVAILABLE','LEASED')),(SELECT count(*) FROM agent_turns WHERE workflow_id=w.id),a.infrastructure_failures,COALESCE((a.review_usage->>'review')::int,0),c.state FROM workflows w JOIN workflow_attempts a ON a.id=$2 JOIN work_item_collaboration c ON c.workflow_id=w.id WHERE w.id=$1`, fixture.workflowID, fixture.attemptID).Scan(&visible, &version, &stateRevision, &prepares, &turns, &failures, &reviews, &rawState); err != nil {
					t.Fatal(err)
				}
				var state collaboration.State
				if err = json.Unmarshal(rawState, &state); err != nil {
					t.Fatal(err)
				}
				if visible || version != 2 || stateRevision != int64(settled.Revision) || prepares != 1 || turns != 1 || failures != 0 || reviews != 0 || len(state.Inputs) != 1 || state.Inputs[0].ParticipantID != fixture.assignmentID || state.Inputs[0].DeliveredTo != "" {
					t.Fatalf("continuity changed: wait=%t v=%d state=%d jobs=%d turns=%d retries=%d reviews=%d inputs=%+v", visible, version, stateRevision, prepares, turns, failures, reviews, state.Inputs)
				}

				if strings.HasPrefix(mode, "late-expired-enqueue-failure") {
					// The old process never recorded its return. A successful
					// probe must not erase that uncertainty: a still-late write
					// after the first repair must be repaired on the next tick.
					api.present = true
					if _, err = pool.Exec(ctx, `UPDATE workflow_github_label_writes SET next_probe_at=clock_timestamp() WHERE workflow_id=$1`, fixture.workflowID); err != nil {
						t.Fatal(err)
					}
					if done, err := worker.ProcessNext(ctx); err != nil || !done || api.present {
						t.Fatal("lost recurring recovery", done, err, api.present)
					}
					if done, err := worker.ProcessNext(ctx); err != nil || done {
						t.Fatal("probe was not throttled", done, err)
					}

					// Exhaust an ordinary probe's three attempts. Recurrence
					// cannot create a fresh generation to bypass that policy.
					if _, err = pool.Exec(ctx, `UPDATE workflow_github_label_writes SET next_probe_at=clock_timestamp() WHERE workflow_id=$1`, fixture.workflowID); err != nil {
						t.Fatal(err)
					}
					var probeLeases []store.JobLease
					for attempt := 1; attempt <= 3; attempt++ {
						probe, err := database.ClaimWorkflowGitHubEffectJob(ctx, store.ReconcileGitHubLabelsJobKind, "failing-probe", time.Minute)
						if err != nil || probe == nil || probe.Attempt != attempt {
							t.Fatal(probe, err)
						}
						observed, err := database.GetWorkflowGitHubEffectContext(ctx, *probe)
						if err != nil {
							t.Fatal(err)
						}
						if err = database.BeginWorkflowGitHubLabelWrite(ctx, *probe); err != nil {
							t.Fatal(err)
						}
						probeLeases = append(probeLeases, *probe)
						if mode == "late-expired-enqueue-failure-crash" {
							if attempt > 1 && probe.ID != probeLeases[0].ID {
								t.Fatal("fresh descendant bypassed source recovery budget", probe.ID, probeLeases[0].ID)
							}
							if _, err = pool.Exec(ctx, `UPDATE jobs SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, probe.ID); err != nil {
								t.Fatal(err)
							}
							if _, err = pool.Exec(ctx, `UPDATE workflow_github_label_writes SET next_probe_at=clock_timestamp() WHERE workflow_id=$1`, fixture.workflowID); err != nil {
								t.Fatal(err)
							}
							continue
						}
						ack, err := database.AcknowledgeWorkflowGitHubEffectFailure(ctx, *probe, observed, errors.New("probe API unavailable"), true, 0)
						if err != nil || ack.RetryScheduled != (attempt < 3) {
							t.Fatal(ack, err)
						}
					}
					for tick := 0; tick < 2; tick++ {
						if _, err = pool.Exec(ctx, `UPDATE workflow_github_label_writes SET next_probe_at=clock_timestamp() WHERE workflow_id=$1`, fixture.workflowID); err != nil {
							t.Fatal(err)
						}
						if next, err := database.ClaimWorkflowGitHubEffectJob(ctx, store.ReconcileGitHubLabelsJobKind, "healthy-after-exhaustion", time.Minute); err != nil || next != nil {
							t.Fatal("reset exhausted correction budget", next, err)
						}
					}

					if mode == "late-expired-enqueue-failure-crash" {
						var status string
						var attempts, descendants, retained int
						if err = pool.QueryRow(ctx, `SELECT status,attempt_count,(SELECT count(*) FROM jobs WHERE idempotency_key LIKE ANY(SELECT 'human-input-uncertain:'||lease_token::text||':%' FROM job_attempts WHERE job_id=$1)),(SELECT count(*) FROM workflow_github_label_writes WHERE job_id=$1) FROM jobs WHERE id=$1`, probeLeases[0].ID).Scan(&status, &attempts, &descendants, &retained); err != nil || status != "FAILED" || attempts != 3 || descendants != 0 || retained != 3 {
							t.Fatal("expired recovery reset policy", status, attempts, descendants, err)
						}
						// Returning historical probe owners cannot bypass the
						// same cap through the explicit late-return helper.
						for _, old := range probeLeases {
							if err = database.EnsureWorkflowGitHubLabelCorrection(ctx, old); err != nil {
								t.Fatal(err)
							}
						}
						if next, err := database.ClaimWorkflowGitHubEffectJob(ctx, store.ReconcileGitHubLabelsJobKind, "after-late-probe-return", time.Minute); err != nil || next != nil {
							t.Fatal("late return reset exhausted budget", next, err)
						}
					}
				}

				if expiredLease != nil {
					closeWorkflowForLiveness(t, database, ctx, fixture, 1200+20*n+m)
					// Replay is still the same correction after lifecycle revision
					// movement; its payload never freezes a desired add boolean.
					if err = databases[1].EnsureWorkflowGitHubLabelCorrection(ctx, *expiredLease); err != nil {
						t.Fatal(err)
					}
					var retained int
					if err = pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE workflow_id=$1 AND idempotency_key LIKE 'human-input-lost-lease:%'`, fixture.workflowID).Scan(&retained); err != nil || retained != 1 {
						t.Fatal(retained, err)
					}
				}

				if role == workflow.RoleDeveloper && mode == "success" {
					var prepareID string
					if err = pool.QueryRow(ctx, `SELECT id::text FROM jobs WHERE workflow_id=$1 AND kind='PREPARE_AGENT_TURN' AND status='AVAILABLE'`, fixture.workflowID).Scan(&prepareID); err != nil {
						t.Fatal(err)
					}
					next := claimSettlementSuccessorJob(t, database, pool, ctx, prepareID, "continue-input")
					original := fixture.turnSpec()
					spec := store.AgentTurnPreparationSpec{Stages: map[workflow.StageID]store.ParticipantPreparation{workflow.StageImplementation: {ProfilePath: ".omnigrex/team/developer.md", Binding: store.ParticipantRuntimeBinding{AgentProfileName: "developer", RuntimeProfileName: "pi-rpc", RuntimeProfileVersion: "v2", RuntimeProfileContentSHA256: strings.Repeat("a", 64), RuntimeImageDigest: "sha256:test"}, Profile: store.AgentProfileSnapshot{CommitSHA: original.AgentProfileCommitSHA, ContentSHA256: original.AgentProfileContentSHA256, Config: original.AgentProfileConfig}}}}
					prepared, err := prepareWithFixtureAdmission(t, database, ctx, *next, spec)
					if err != nil {
						t.Fatal(err)
					}
					if prepared.Participant.ID != fixture.assignmentID || prepared.Session.ID != fixture.sessionID || prepared.Turn.WorkflowAttemptID != fixture.attemptID {
						t.Fatal("continuation changed ownership")
					}
					nextLease, err := claimAndAcquireFixtureAgentTurn(t, database, pool, ctx, prepared.Turn, "continued-runtime", time.Minute, 100)
					if err != nil {
						t.Fatal(err)
					}
					if err = database.OpenMutationAdmission(ctx, nextLease); err != nil {
						t.Fatal(err)
					}
					mutation, err := database.ReserveMutation(ctx, nextLease, store.MutationSpec{ToolName: "request_clarification", OperationID: "next-question", Request: json.RawMessage(`{"operation_id":"next-question","questions":[{"id":"Q1","body":"Compatibility?"},{"id":"Q2","body":"Retention?"},{"id":"Q3","body":"Retention choice?"}]}`), ExternalService: "github", ExternalResourceID: "fixture"})
					if err != nil {
						t.Fatal(err)
					}
					if _, err = database.StartMutation(ctx, nextLease, mutation.ID); err != nil {
						t.Fatal(err)
					}
					nextRound, err := database.RequestClarification(ctx, nextLease, mutation.ID, []collaboration.Question{{ID: "Q1", Body: "Compatibility?"}, {ID: "Q2", Body: "Retention?"}, {ID: "Q3", Body: "Retention choice?"}}, nil)
					if err != nil {
						t.Fatal(err)
					}
					if err = database.ConfirmClarificationPublication(ctx, fixture.workflowID, nextRound.ID, collaboration.Source{Channel: "fixture", ID: "new-publication"}); err != nil {
						t.Fatal(err)
					}
					raw, _ := json.Marshal(map[string]any{"outcome": "CLARIFICATION_WAIT", "round_id": nextRound.ID})
					if err = database.CompleteMutation(ctx, nextLease, mutation.ID, raw); err != nil {
						t.Fatal(err)
					}
					if err = database.CloseMutationAdmission(ctx, nextLease); err != nil {
						t.Fatal(err)
					}
					if _, err = settleLiveTurn(t, database, ctx, nextLease, store.AgentTurnSettlementObservation{ObservedAt: time.Now(), Outcome: workflow.TurnOutcomeClarificationWait, Completion: store.AgentTurnCompletion{Status: store.AgentTurnSucceeded}}); err != nil {
						t.Fatal(err)
					}
					admit() // replay of the old partial answer cannot clear the restored wait
					if err = pool.QueryRow(ctx, `SELECT human_input_waiting,human_input_presentation_revision FROM workflows WHERE id=$1`, fixture.workflowID).Scan(&visible, &version); err != nil || !visible || version != 3 {
						t.Fatal(visible, version, err)
					}
					closeWorkflowForLiveness(t, database, ctx, fixture, 1200+20*n+m)
					if err = pool.QueryRow(ctx, `SELECT human_input_waiting,human_input_presentation_revision FROM workflows WHERE id=$1`, fixture.workflowID).Scan(&visible, &version); err != nil || visible || version != 4 {
						t.Fatal(visible, version, err)
					}
				}

			})
		}
	}
}

type inputOverlayAPI struct {
	present, unknown bool
	onAdd            func()
	beforeAdd        func()
}

func (a *inputOverlayAPI) ListRepositoryLabels(context.Context, string, string, string) ([]githubapi.Label, error) {
	return []githubapi.Label{{Name: githubeffects.WaitingForInput}}, nil
}
func (a *inputOverlayAPI) CreateRepositoryLabel(context.Context, string, string, string, githubapi.Label) (githubapi.Label, error) {
	return githubapi.Label{}, errors.New("unexpected label creation")
}
func (a *inputOverlayAPI) ListIssueLabels(context.Context, string, string, string, int) ([]githubapi.Label, error) {
	if a.present {
		return []githubapi.Label{{Name: githubeffects.WaitingForInput}}, nil
	}
	return nil, nil
}
func (a *inputOverlayAPI) AddIssueLabels(_ context.Context, _, _, _ string, _ int, names []string) ([]githubapi.Label, error) {
	if a.beforeAdd != nil {
		a.beforeAdd()
	}
	if len(names) != 1 || names[0] != githubeffects.WaitingForInput {
		return nil, errors.New("unexpected Stage mutation")
	}
	a.present = true
	if a.onAdd != nil {
		a.onAdd()
	}
	if a.unknown {
		return nil, errors.New("lost add response")
	}
	return nil, nil
}
func (a *inputOverlayAPI) RemoveIssueLabel(_ context.Context, _, _, _ string, _ int, name string) error {
	if name != githubeffects.WaitingForInput {
		return errors.New("unexpected Stage removal")
	}
	a.present = false
	return nil
}
func (a *inputOverlayAPI) GetPullRequest(context.Context, string, string, string, int) (githubapi.PullRequest, error) {
	return githubapi.PullRequest{}, errors.New("unexpected PR read")
}

func TestHumanInputUpgradeReconciliationUsesCurrentRecords(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for i, status := range []string{"DEVELOPING", "QUEUED", "CLOSED", "CLOSING", "DORMANT", "NEEDS_HUMAN", "PLAN_READY", "PR_READY"} {
		t.Run(status, func(t *testing.T) {
			fixture := seedAgentSession(t, pool, 1300+i)
			current := status
			if status == "QUEUED" {
				current = "DEVELOPING"
			}
			if _, err := pool.Exec(ctx, `UPDATE workflows SET status=$2,state_revision=7,clarification_waiting=true WHERE id=$1`, fixture.workflowID, current); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `INSERT INTO stage_assignments(workflow_id,assignment_generation,stage_id,role,agent_participant_id) VALUES($1,1,'implementation','DEVELOPER',$2)`, fixture.workflowID, fixture.assignmentID); err != nil {
				t.Fatal(err)
			}
			state := collaboration.State{Waiting: true, CurrentRound: "R1", Rounds: []collaboration.Round{{ID: "R1", ParticipantID: fixture.assignmentID, Published: true, Source: &collaboration.Source{Channel: "fixture", ID: "published"}, Questions: []collaboration.Question{{ID: "Q1", Body: "Policy?"}}}}}
			raw, _ := json.Marshal(state)
			if _, err := pool.Exec(ctx, `INSERT INTO work_item_collaboration(workflow_id,state) VALUES($1,$2)`, fixture.workflowID, raw); err != nil {
				t.Fatal(err)
			}
			if status == "QUEUED" {
				insertJob(t, pool, ctx, jobSeed{Queue: store.WorkflowActionQueue, Kind: store.PrepareAgentTurnJobKind, Payload: json.RawMessage(`{"revision":7}`), MaxAttempts: 3, IdempotencyKey: "queued:" + fixture.workflowID, WorkflowID: fixture.workflowID})
			}
			job := insertJob(t, pool, ctx, jobSeed{Queue: store.WorkflowActionQueue, Kind: store.ReconcileGitHubLabelsJobKind, Payload: json.RawMessage(`{"revision":7,"human_input_only":true}`), MaxAttempts: 3, IdempotencyKey: "human-input-upgrade:" + fixture.workflowID, WorkflowID: fixture.workflowID})
			if err := prioritizeFixtureJob(pool, ctx, job, store.WorkflowActionQueue, store.ReconcileGitHubLabelsJobKind); err != nil {
				t.Fatal(err)
			}
			api := &inputOverlayAPI{present: true}
			worker, err := githubeffects.NewLabelWorker(database, handoffFixtureCredential{}, api, githubeffects.VisibleEffectWorkerConfig{ClaimOwner: "upgrade-worker", LeaseDuration: time.Minute, HeartbeatInterval: time.Second, IdlePollInterval: time.Millisecond, RetryDelay: time.Millisecond})
			if err != nil {
				t.Fatal(err)
			}
			for n := 0; n < 4; n++ {
				done, err := worker.ProcessNext(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if !done {
					break
				}
				if n == 3 {
					t.Fatal("unbounded upgrade jobs")
				}
			}
			if api.present != (status == "DEVELOPING") {
				t.Fatalf("stale upgrade projection for %s: %t", status, api.present)
			}
			var turns, preparations int
			var history []byte
			if err = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM agent_turns WHERE workflow_id=$1),(SELECT count(*) FROM jobs WHERE workflow_id=$1 AND kind='PREPARE_AGENT_TURN'),state FROM work_item_collaboration WHERE workflow_id=$1`, fixture.workflowID).Scan(&turns, &preparations, &history); err != nil {
				t.Fatal(err)
			}
			var preserved collaboration.State
			if err = json.Unmarshal(history, &preserved); err != nil {
				t.Fatal(err)
			}
			before, _ := json.Marshal(state)
			after, _ := json.Marshal(preserved)
			wantPrepares := 0
			if status == "QUEUED" {
				wantPrepares = 1
			}
			if turns != 0 || preparations != wantPrepares || string(before) != string(after) {
				t.Fatal("upgrade allocated work or rewrote history")
			}
		})
	}
}

// A failed return-path enqueue must not be the only recovery mechanism.
type failedLabelCorrectionStore struct{ *store.Store }

func (s *failedLabelCorrectionStore) EnsureWorkflowGitHubLabelCorrection(context.Context, store.JobLease) error {
	return errors.New("injected correction persistence failure")
}

func TestRecoveryLabelLateReturnRetainsUncertaintyUntilSourceSucceeds(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx := t.Context()
	for n, prefix := range []string{"human-input-uncertain:", "human-input-lost-lease:", "human-input-correction:"} {
		for c, closed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/closed=%t", prefix, closed), func(t *testing.T) {
				fixture := seedAgentSession(t, pool, 1500+10*n+c)
				if closed {
					if _, err := pool.Exec(ctx, `UPDATE workflows SET status='CLOSED' WHERE id=$1`, fixture.workflowID); err != nil {
						t.Fatal(err)
					}
				}
				id := insertJob(t, pool, ctx, jobSeed{Queue: store.WorkflowActionQueue, Kind: store.ReconcileGitHubLabelsJobKind, Payload: json.RawMessage(`{"revision":1,"human_input_only":true}`), MaxAttempts: 3, IdempotencyKey: prefix + fixture.workflowID, WorkflowID: fixture.workflowID})
				old, err := database.ClaimWorkflowGitHubEffectJob(ctx, store.ReconcileGitHubLabelsJobKind, "old-recovery", time.Minute)
				if err != nil || old == nil || old.ID != id {
					t.Fatal(old, err)
				}
				if err = database.BeginWorkflowGitHubLabelWrite(ctx, *old); err != nil {
					t.Fatal(err)
				}
				if _, err = pool.Exec(ctx, `UPDATE jobs SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, id); err != nil {
					t.Fatal(err)
				}
				replacement, err := database.ClaimWorkflowGitHubEffectJob(ctx, store.ReconcileGitHubLabelsJobKind, "replacement-recovery", time.Minute)
				if err != nil || replacement == nil || replacement.ID != id || replacement.Attempt != 2 {
					t.Fatal(replacement, err)
				}
				observed, err := database.GetWorkflowGitHubEffectContext(ctx, *replacement)
				if err != nil {
					t.Fatal(err)
				}
				if err = database.BeginWorkflowGitHubLabelWrite(ctx, *replacement); err != nil {
					t.Fatal(err)
				}
				// The newer HTTP removal finished, but its acknowledgement has not. The
				// old add now returns. Do not discharge its obligation or mint a new job
				// while the replacement still owns the same recovery budget.
				api := &inputOverlayAPI{present: true}
				if err = database.EnsureWorkflowGitHubLabelCorrection(ctx, *old); err != nil {
					t.Fatal(err)
				}
				var pending, jobs int
				if err = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM workflow_github_label_writes WHERE workflow_id=$1),(SELECT count(*) FROM jobs WHERE workflow_id=$1 AND kind='RECONCILE_GITHUB_LABELS')`, fixture.workflowID).Scan(&pending, &jobs); err != nil || pending != 2 || jobs != 1 {
					t.Fatal("premature return-path repair/discharge", pending, jobs, err)
				}
				if _, err = database.AcknowledgeWorkflowGitHubEffect(ctx, *replacement, observed, json.RawMessage(`{}`)); err != nil {
					t.Fatal(err)
				}
				if _, err = pool.Exec(ctx, `UPDATE workflow_github_label_writes SET next_probe_at=clock_timestamp() WHERE workflow_id=$1`, fixture.workflowID); err != nil {
					t.Fatal(err)
				}
				worker, err := githubeffects.NewLabelWorker(database, handoffFixtureCredential{}, api, githubeffects.VisibleEffectWorkerConfig{ClaimOwner: "after-success", LeaseDuration: time.Minute, HeartbeatInterval: time.Second, IdlePollInterval: time.Millisecond, RetryDelay: time.Millisecond})
				if err != nil {
					t.Fatal(err)
				}
				if done, err := worker.ProcessNext(ctx); err != nil || !done || api.present {
					t.Fatal("successful source lost late-write recovery", done, err, api.present)
				}
				// A durable success now permits the idempotent return-path correction and
				// discharge. No history rewrite or reactivation is needed, even if closed.
				if err = database.EnsureWorkflowGitHubLabelCorrection(ctx, *old); err != nil {
					t.Fatal(err)
				}
				for drain := 0; drain < 5; drain++ {
					done, err := worker.ProcessNext(ctx)
					if err != nil {
						t.Fatal(err)
					}
					if !done {
						break
					}
					if drain == 4 {
						t.Fatal("unbounded repair")
					}
				}
				var turns, prepares int
				var status string
				if err = pool.QueryRow(ctx, `SELECT status,(SELECT count(*) FROM workflow_github_label_writes WHERE workflow_id=$1),(SELECT count(*) FROM agent_turns WHERE workflow_id=$1),(SELECT count(*) FROM jobs WHERE workflow_id=$1 AND kind='PREPARE_AGENT_TURN') FROM workflows WHERE id=$1`, fixture.workflowID).Scan(&status, &pending, &turns, &prepares); err != nil || pending != 0 || turns != 0 || prepares != 0 || (closed && status != "CLOSED") {
					t.Fatal(status, pending, turns, prepares, err)
				}
				if closed {
					exhaustedID := insertJob(t, pool, ctx, jobSeed{Queue: store.WorkflowActionQueue, Kind: store.ReconcileGitHubLabelsJobKind, Payload: json.RawMessage(`{"revision":1,"human_input_only":true}`), MaxAttempts: 3, IdempotencyKey: prefix + fixture.workflowID + ":closed-exhaustion", WorkflowID: fixture.workflowID})
					var expired []store.JobLease
					for attempt := 1; attempt <= 3; attempt++ {
						next, err := database.ClaimWorkflowGitHubEffectJob(ctx, store.ReconcileGitHubLabelsJobKind, "closed-expiring-recovery", time.Minute)
						if err != nil || next == nil || next.ID != exhaustedID || next.Attempt != attempt {
							t.Fatal(next, err)
						}
						if err = database.BeginWorkflowGitHubLabelWrite(ctx, *next); err != nil {
							t.Fatal(err)
						}
						expired = append(expired, *next)
						if _, err = pool.Exec(ctx, `UPDATE jobs SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, next.ID); err != nil {
							t.Fatal(err)
						}
					}
					if next, err := database.ClaimWorkflowGitHubEffectJob(ctx, store.ReconcileGitHubLabelsJobKind, "closed-after-exhaustion", time.Minute); err != nil || next != nil {
						t.Fatal("closed repair reset budget", next, err)
					}
					for _, lease := range expired {
						if err = database.EnsureWorkflowGitHubLabelCorrection(ctx, lease); err != nil {
							t.Fatal(err)
						}
					}
					if next, err := database.ClaimWorkflowGitHubEffectJob(ctx, store.ReconcileGitHubLabelsJobKind, "closed-after-return", time.Minute); err != nil || next != nil {
						t.Fatal("closed late return reset budget", next, err)
					}
				}

			})
		}
	}
}
