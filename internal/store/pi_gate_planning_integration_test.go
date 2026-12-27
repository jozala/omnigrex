//go:build integration

package store_test

// M6 P6 (M6 plan section 6.1, M6-Q16, Q18): the Pi gate case
// planning-publishes-plan. The gate binds its Issue to
// piGatePlanningDefinition, one planning Stage of the planner Profile, whose
// Role is PLANNER, and real Pi runs its Turn through the production
// execution worker, Pi adapter, backend, and MCP gateway. The fixture model
// (agent/pi/qualification/turn.mjs, PLANNER branch) reads the repository and
// declares the planned outcome, of kind plan_published, through
// complete_stage with piGatePlan as its output. The gate checks what it can
// observe: the accepted declaration recorded with its output as plan
// revision P1 and the default-branch commit the Turn investigated (M6-Q5,
// Q6), the plan published on the gate Issue as the outcome's github_comment
// with include_agent_output shows it, rendered as Markdown (M6-Q4, Q19,
// Q20), the completed Attempt, and the platform assertions of every gate
// Turn: no Pull Request opened, a discarded Planner workspace, a removed
// Runtime Process, and a secret-free retained Session.

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/role"
)

const (
	// piGatePlanningWorkflow is the M6 Workflow of the planning case.
	piGatePlanningWorkflow     = "planning"
	piGatePlanningWorkflowPath = ".omnigrex/workflows/" + piGatePlanningWorkflow + ".yaml"

	// piGatePlanComment is the text of the plan outcome's comment.
	piGatePlanComment = "The plan for this Issue."

	// piGatePlanningDefinition is one planning Stage of the planner Profile
	// whose plan_published outcome comments with the plan and ends the
	// Attempt: the simplest Definition that publishes a Stage output.
	piGatePlanningDefinition = `version: 1
states:
  completed: {github_label: omnigrex:completed}
  human_handoff: {github_label: omnigrex:human-handoff}
  waiting_for_input: {github_label: omnigrex:waiting-for-input}
stages:
  planning:
    profile: planner
    instructions: Investigate the controlled Issue and write an implementation plan.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      planned:
        kind: plan_published
        description: Declare when your output is the complete plan.
        ends_attempt: true
        actions:
          - github_comment:
              text: ` + piGatePlanComment + `
              include_agent_output: true
`

	// piGatePlannerProfile is the gate repository's planner Profile: the
	// PLANNER Role with the permissions of .omnigrex/team/planner.md, on the
	// gate's controlled model.
	piGatePlannerProfile = "---\nname: planner\nrole: PLANNER\nruntime: pi-rpc/v2\nmodel: controlled/workflow\npermissions:\n  read: allow\n  edit: allow\n  write: allow\n  bash: allow\n---\nAct as the Planner of the controlled Work Item.\n"

	// piGatePlan is the plan that the fixture model declares as the output
	// of its plan_published outcome; agent/pi/qualification/turn.mjs holds
	// the same text.
	piGatePlan = "## Requirements\n\n- Keep the controlled Work Item described in `README.md`.\n\n## Approach\n\n1. Read `README.md`, which says Controlled Work Item.\n2. Change nothing else.\n\n## Acceptance criteria\n\n- A reviewer finds `README.md` unchanged."

	// piGatePlanSummary is the summary of the fixture model's declaration.
	piGatePlanSummary = "Planned the controlled Work Item."
)

// testPlanningPublishesPlan runs the planning-publishes-plan case.
func (f *piWorkflowFixture) testPlanningPublishesPlan(t *testing.T) {
	f.github.workflow = piGatePlanningWorkflow
	planner := f.bindFirstStage(t, role.Planner)
	f.runTurn(t)
	f.requireCompleted(t, planner)
	f.requireStageOutcome(t, planner, "planned", true)

	activation := f.declaredActivation(t, planner)
	if activation.OutcomeOutput != piGatePlan || activation.OutcomeSummary != piGatePlanSummary {
		t.Errorf("recorded declaration = output %q, summary %q; want the output and summary real Pi declared through complete_stage:\n%s", activation.OutcomeOutput, activation.OutcomeSummary, piGatePlan)
	}
	if activation.PlanRevision != 1 || activation.InvestigatedCommit != f.head {
		t.Errorf("plan revision = P%d of commit %q, want P1 of the default-branch commit %s the Turn investigated", activation.PlanRevision, activation.InvestigatedCommit, f.head)
	}

	f.github.mutex.Lock()
	comments := slices.Clone(f.github.comments[int(f.issue.Number)])
	labels := slices.Clone(f.github.labels)
	openCalls := f.github.openCalls
	f.github.mutex.Unlock()
	if len(comments) != 1 {
		t.Fatalf("gate Issue comments = %+v, want the plan outcome's one comment", comments)
	}
	body := comments[0].Body
	if !strings.Contains(body, piGatePlanComment) {
		t.Errorf("plan comment = %q, want the action's text %q", body, piGatePlanComment)
	}
	// The output renders as Markdown, not quoted (M6-Q19): every line of the
	// plan is a whole line of the comment.
	lines := strings.Split(body, "\n")
	for _, line := range strings.Split(piGatePlan, "\n") {
		if line != "" && !slices.Contains(lines, line) {
			t.Errorf("plan comment has no line %q, want the output rendered as Markdown:\n%s", line, body)
		}
	}
	if !slices.Contains(labels, "omnigrex:completed") || slices.Contains(labels, "omnigrex:human-handoff") {
		t.Errorf("gate Issue labels = %q, want omnigrex:completed and no omnigrex:human-handoff", labels)
	}

	if openCalls != 0 {
		t.Errorf("the planning Turn opened %d Pull Requests, want none", openCalls)
	}
	if next, err := f.worker.ProcessNext(f.ctx); err != nil || next {
		t.Fatalf("the execution worker ran work after the plan ended the Attempt: %t %v", next, err)
	}
	paths, _ := f.workspaces.Paths(planner.participant.ID)
	if _, err := os.Lstat(paths.Workspace); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Planner workspace was not discarded: %v", err)
	}
	f.requireRuntimeRemoved(t, planner)
	f.requireSecretFreeHistory(t, planner.participant)
	if t.Failed() {
		return
	}
	t.Log("PASS: a real Pi planning Turn of the PLANNER Role declared plan_published with its output, recorded as P1 of the investigated commit and published as Markdown in the outcome's comment")
}

// declaredActivation returns the activation of turn's Turn request as the
// configurable coordinator recorded it in its PostgreSQL repositories.
func (f *piWorkflowFixture) declaredActivation(t *testing.T, turn piGateTurn) repository.Activation {
	t.Helper()
	var intent []byte
	if err := f.pool(t).QueryRow(f.ctx, `SELECT intent FROM agent_turn_requests WHERE agent_turn_id=$1`, turn.turnID).Scan(&intent); err != nil {
		t.Fatalf("read the Turn request of %s: %v", turn.turnID, err)
	}
	requested, err := coordinator.DecodeTurn(intent)
	if err != nil {
		t.Fatal(err)
	}
	item, err := f.database.CoordinatorRepositories().WorkItems.Get(f.ctx, requested.WorkItem)
	if err != nil {
		t.Fatalf("read Work Item %s: %v", requested.WorkItem, err)
	}
	for _, attempt := range item.Attempts {
		for _, activation := range attempt.Activations {
			if attempt.Number == requested.Attempt && activation.ID == requested.Activation {
				return activation
			}
		}
	}
	t.Fatalf("Work Item %s records no activation %s in Attempt %d", item.ID, requested.Activation, requested.Attempt)
	return repository.Activation{}
}
