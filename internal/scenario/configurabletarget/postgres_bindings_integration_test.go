//go:build integration

package configurabletarget_test

// V1 PostgreSQL part, review fix round 1. The PostgreSQL target composes
// the coordinator over the production Store bindings: store.CoordinatorSessions
// provisions its Participants' Agent Sessions, and store.CoordinatorExecutions
// binds its claimed Turns (TurnSource) and its recovered mutations
// (MutationReconciliationJobs), as cmd/omnigrex wires them.
//
// T1: a complete_stage or open_pr reservation whose outcome the live Turn
// could not learn is left UNKNOWN; the Turn hands itself to recovery, and
// mutation reconciliation rebuilds its recovery scope through the production
// binding, with the reservation's persisted publication evidence, and
// reconciles it through the coordinator's reconcilers: FOUND for a recorded
// declaration or a published Pull Request, DEFINITELY_FAILED for a
// declaration that was not recorded. The production binding refuses the
// recovery of a Turn of another owner.
//
// T4 (decision D-OWN): the platform owner of the coordinator's work is the
// Work Item, not the Participant. Every Participant Session of a coordinator
// Work Item is bound to the owner (coordinator, <Work Item ID>), and the
// production binding refuses to bind or recover a Turn of any other owner,
// including the Participant-keyed owner of the first V1 composition.

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/postgrestarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/store"
)

// newProbedRun starts a walking-skeleton Run on a probed PostgreSQL target.
func newProbedRun(t *testing.T) (*scenario.Run, fakegithub.User, int, *postgrestarget.Probe) {
	t.Helper()
	var probe *postgrestarget.Probe
	target := func(t testing.TB, observed *configurabletarget.Intake) scenario.TargetFactory {
		var factory scenario.TargetFactory
		factory, probe = postgrestarget.NewProbed(t, observed)
		return factory
	}
	run := scenario.New(t, scenario.Config{Target: observedOn(t, target), Files: repositoryFiles(map[string]string{"x": walkingSkeleton})})
	maintainer := run.User(baseline.Maintainer, fakegithub.Write)
	return run, maintainer, run.OpenIssue(maintainer, "Add a greeting", "Add a file with a friendly greeting for new contributors."), probe
}

// arm is a Hook that arms a fault of the target while the Turn is live.
func arm(fault func()) scriptedagent.Intent {
	return scriptedagent.Hook(func(context.Context) error {
		fault()
		return nil
	})
}

// ledgerMutation is one mutation in the PostgreSQL mutation ledger.
type ledgerMutation struct{ tool, state, lastError string }

// ledgerMutations returns the target's mutations in admission order.
func ledgerMutations(t *testing.T, probe *postgrestarget.Probe) []ledgerMutation {
	t.Helper()
	rows, err := probe.Pool().Query(t.Context(), `SELECT tool_name, state, COALESCE(last_error, '') FROM tool_invocations
WHERE kind = 'MUTATION' ORDER BY admitted_at, invocation_number`)
	if err != nil {
		t.Fatalf("read the mutation ledger: %v", err)
	}
	defer rows.Close()
	var mutations []ledgerMutation
	for rows.Next() {
		var mutation ledgerMutation
		if err := rows.Scan(&mutation.tool, &mutation.state, &mutation.lastError); err != nil {
			t.Fatalf("read the mutation ledger: %v", err)
		}
		mutations = append(mutations, mutation)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read the mutation ledger: %v", err)
	}
	return mutations
}

// onlyMutation returns the one ledger mutation of tool.
func onlyMutation(t *testing.T, probe *postgrestarget.Probe, tool string) ledgerMutation {
	t.Helper()
	mutations := ledgerMutations(t, probe)
	var found []ledgerMutation
	for _, mutation := range mutations {
		if mutation.tool == tool {
			found = append(found, mutation)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%s mutations = %+v of %+v, want exactly one", tool, found, mutations)
	}
	return found[0]
}

// wantReconciledThroughTheBinding requires that mutation reconciliation
// asked the production binding to rebuild the recovery of the one
// reservation of tool while it was unresolved, and that no recovery the
// binding was asked for was refused. It returns that recovery.
func wantReconciledThroughTheBinding(t *testing.T, probe *postgrestarget.Probe, tool string) postgrestarget.RecoveredMutation {
	t.Helper()
	var unresolved []postgrestarget.RecoveredMutation
	for _, recovered := range probe.Recovered() {
		if recovered.Err != nil {
			t.Errorf("the production binding refused the recovery of %s (%s): %v", recovered.Reservation.ToolName, recovered.Reservation.State, recovered.Err)
		}
		state := recovered.Reservation.State
		if recovered.Reservation.ToolName == tool && (state == mcp.MutationUnknown || state == mcp.MutationReconciling) {
			unresolved = append(unresolved, recovered)
		}
	}
	if len(unresolved) == 0 {
		t.Fatalf("recoveries = %+v, want the unresolved %s reservation recovered through the production binding", probe.Recovered(), tool)
	}
	return unresolved[0]
}

// workItemOf returns the one coordinator Work Item of the Run.
func workItemOf(t *testing.T, probe *postgrestarget.Probe) repository.WorkItem {
	t.Helper()
	var id string
	if err := probe.Pool().QueryRow(t.Context(), `SELECT id FROM coordinator_work_items`).Scan(&id); err != nil {
		t.Fatalf("read the one coordinator Work Item: %v", err)
	}
	item, err := probe.Database().CoordinatorRepositories().WorkItems.Get(t.Context(), id)
	if err != nil {
		t.Fatalf("read Work Item %s: %v", id, err)
	}
	return item
}

// T1: a complete_stage declaration whose commit outcome is unknown, as a
// connection lost during COMMIT leaves it, stays UNKNOWN when the Turn ends.
// Mutation reconciliation recovers it through the production binding and
// the coordinator's reconciler reads the activation: FOUND when the
// declaration was recorded, so the recovered result completes the Attempt,
// and DEFINITELY_FAILED when it was not, so the activation ends without an
// outcome and its Work Item moves to Human Handoff for the recovery-stopped
// Turn (TURN_FAILED).
func TestPostgresReconcilesAnUnknownDeclarationThroughTheProductionBinding(t *testing.T) {
	t.Parallel()
	for name, recorded := range map[string]bool{"recorded": true, "not recorded": false} {
		t.Run(name, func(t *testing.T) {
			run, maintainer, issue, probe := newProbedRun(t)
			scriptProposal(run, arm(func() { probe.AmbiguousDeclaration(recorded) }))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()

			declaration := onlyMutation(t, probe, "complete_stage")
			wantReconciledThroughTheBinding(t, probe, "complete_stage")
			item := workItemOf(t, probe)
			if len(item.Attempts) != 1 || len(item.Attempts[0].Activations) != 1 {
				t.Fatalf("Attempts = %+v, want one Attempt with one activation", item.Attempts)
			}
			attempt, activation := item.Attempts[0], item.Attempts[0].Activations[0]
			if activation.State != repository.ActivationEnded {
				t.Errorf("activation = %+v, want it ENDED by the recovered result", activation)
			}
			labels := projectedIssue(t, run.Effects()).Labels
			if recorded {
				if declaration.state != "SUCCEEDED" {
					t.Errorf("complete_stage = %+v, want SUCCEEDED: reconciliation FOUND the recorded declaration", declaration)
				}
				if attempt.State != repository.AttemptCompleted || activation.Outcome != baseline.OutcomePublished {
					t.Errorf("Attempt = %+v, want it COMPLETED with the recorded published declaration", attempt)
				}
				if !slices.Contains(labels, completedLabel) {
					t.Errorf("Issue labels = %q, want the Attempt projected %s", labels, completedLabel)
				}
			} else {
				if declaration.state != "FAILED" || declaration.lastError == "" {
					t.Errorf("complete_stage = %+v, want FAILED with its reason: reconciliation found no declaration (DEFINITELY_FAILED)", declaration)
				}
				// The Turn handed itself to recovery, which reconciled
				// its mutations: a recovery-stopped Turn failed in the
				// runtime (V3 fix round 1, C1).
				if attempt.State != repository.AttemptHumanHandoff || attempt.Handoff == nil || attempt.Handoff.Cause != repository.HandoffTurnFailed || activation.Outcome != "" {
					t.Errorf("Attempt = %+v, want it in Human Handoff for TURN_FAILED with no recorded outcome (V3)", attempt)
				}
				if slices.Contains(labels, completedLabel) {
					t.Errorf("Issue labels = %q, want no %s", labels, completedLabel)
				}
			}
		})
	}
}

// T1: the response to open_pr is lost after GitHub opened the Pull
// Request, so open_pr stays UNKNOWN when the Turn ends. Mutation
// reconciliation recovers it through the production binding, which hands
// the GitHub reconciler the reservation's persisted publication evidence,
// and the reconciler FINDS the Pull Request by its operation marker instead
// of opening another. The live Turn could not verify its Change Proposal,
// so its published declaration was refused and the Attempt is not
// completed.
func TestPostgresReconcilesALostPullRequestResponseThroughTheProductionBinding(t *testing.T) {
	t.Parallel()
	run, maintainer, issue, probe := newProbedRun(t)
	run.Script(baseline.Developer,
		arm(probe.LosePullRequestResponse),
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
		scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."),
	)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()

	if opened := onlyMutation(t, probe, "open_pr"); opened.state != "SUCCEEDED" {
		t.Errorf("open_pr = %+v, want SUCCEEDED: reconciliation FOUND the published Pull Request", opened)
	}
	wantReconciledThroughTheBinding(t, probe, "open_pr")
	effects := run.Effects()
	if pull := changeProposal(t, effects); pull.State != "open" || pull.Author != developerBot {
		t.Errorf("Change Proposal = %+v, want the Developer App's open Pull Request", pull)
	}
	creations := 0
	for _, mutation := range omnigrexMutations(effects) {
		if mutation == publication[1] {
			creations++
		}
	}
	if creations != 1 {
		t.Errorf("Pull Request creations = %d in %q, want exactly one: recovery never repeats open_pr", creations, omnigrexMutations(effects))
	}
	if labels := projectedIssue(t, effects).Labels; slices.Contains(labels, completedLabel) {
		t.Errorf("Issue labels = %q, want no %s", labels, completedLabel)
	}
}

// T1 and T4: the production recovery binding refuses the recovery of an
// execution of any owner but the configurable coordinator's owner of the
// Turn's Work Item, before it rebuilds any scope.
func TestPostgresRecoveryBindingRefusesAnotherOwner(t *testing.T) {
	t.Parallel()
	run, maintainer, issue, probe := newProbedRun(t)
	scriptProposal(run, arm(func() { probe.AmbiguousDeclaration(true) }))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()

	recovered := wantReconciledThroughTheBinding(t, probe, "complete_stage")
	item := workItemOf(t, probe)
	owner := store.Owner{Kind: coordinator.OwnerKind, ID: item.ID}
	if recovered.Execution.Owner != owner {
		t.Errorf("recovered execution owner = %+v, want the Work Item's %+v", recovered.Execution.Owner, owner)
	}
	for name, other := range otherOwners(item) {
		t.Run(name, func(t *testing.T) {
			execution := recovered.Execution
			execution.Owner = other
			if _, err := probe.Executions().Recovery(t.Context(), execution, recovered.Reservation); !errors.Is(err, store.ErrInvalidOwner) {
				t.Errorf("Recovery() of an execution of owner %+v error = %v, want store.ErrInvalidOwner", other, err)
			}
		})
	}
}

// T4: every Participant Session of the coordinator's Work Item is bound to
// the Work Item's owner, every claimed Turn reaches the production binding
// as a Turn of that owner, and the binding refuses to bind a Turn of any
// other owner.
func TestPostgresBindsParticipantSessionsToTheirWorkItem(t *testing.T) {
	t.Parallel()
	run, maintainer, issue, probe := newProbedRun(t)
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	wantCompletedWalkingSkeleton(t, run)

	item := workItemOf(t, probe)
	owner := store.Owner{Kind: coordinator.OwnerKind, ID: item.ID}
	rows, err := probe.Pool().Query(t.Context(), `
SELECT participant.id, participant.session_id, COALESCE(platform.owner_kind, ''), COALESCE(platform.owner_id, '')
FROM coordinator_participants AS participant
LEFT JOIN agent_sessions AS session ON session.id::text = participant.session_id
LEFT JOIN agent_participants AS platform ON platform.id = session.agent_participant_id
WHERE participant.work_item_id = $1`, item.ID)
	if err != nil {
		t.Fatalf("read the Participant Sessions of Work Item %s: %v", item.ID, err)
	}
	defer rows.Close()
	sessions := 0
	for rows.Next() {
		var participant, session string
		var bound store.Owner
		if err := rows.Scan(&participant, &session, &bound.Kind, &bound.ID); err != nil {
			t.Fatal(err)
		}
		sessions++
		if bound != owner {
			t.Errorf("Session %s of Participant %s is bound to owner %+v, want the Work Item's owner %+v", session, participant, bound, owner)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if sessions != len(item.Participants) || sessions == 0 {
		t.Fatalf("Participant Sessions = %d of %d Participants %+v, want every Participant's Session", sessions, len(item.Participants), item.Participants)
	}

	claimed := probe.Claimed()
	if len(claimed) != 1 {
		t.Fatalf("claimed Turns = %+v, want the Developer Turn", claimed)
	}
	if claimed[0].Owner != owner {
		t.Errorf("claimed Turn owner = %+v, want the Work Item's owner %+v", claimed[0].Owner, owner)
	}
	for name, other := range otherOwners(item) {
		t.Run(name, func(t *testing.T) {
			turn := claimed[0]
			turn.Owner = other
			if _, err := probe.Executions().Bind(turn); !errors.Is(err, store.ErrInvalidOwner) {
				t.Errorf("Bind() of a Turn of owner %+v error = %v, want store.ErrInvalidOwner", other, err)
			}
		})
	}
}

// otherOwners are owners that are not the configurable coordinator's owner
// of item: the owner keyed by its Participant (the first V1 composition's
// owner model, which D-OWN replaces), another Work Item's owner, and the
// owner of another coordinator kind.
func otherOwners(item repository.WorkItem) map[string]store.Owner {
	others := map[string]store.Owner{
		"another Work Item":        {Kind: coordinator.OwnerKind, ID: item.ID + "-other"},
		"another coordinator kind": {Kind: "test", ID: item.ID},
	}
	for _, participant := range item.Participants {
		others["Participant "+participant.Profile] = store.Owner{Kind: coordinator.OwnerKind, ID: participant.ID}
	}
	return others
}
