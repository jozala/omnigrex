//go:build integration

package configurabletarget_test

// Phase-two V7 carry-over 5 (plan section 3.10, Q12): the Participants of a
// Work Item are retained, and their collection scheduled, only when the
// Work Item ends, which is when its Issue is closed. A COMPLETED or
// handed-off Attempt keeps them: a human may still act on the Work Item.
// The coordinator schedules the retention generation of its owner
// (coordinator.OwnerKind, the Work Item ID) through
// store.ScheduleParticipantRetention, and retries while the store answers
// ErrParticipantRetentionBusy because a Turn of the owner is unfinished, so
// a closure during a Turn schedules it once the stopped Turn finished. A
// binding after the Issue is reopened cancels the generation, so the new
// Attempt can provision and use its Participants again (carry-over 6).
//
// Only the PostgreSQL platform keeps retention generations, so these
// scenarios run on the postgres target alone, reading
// participant_retention_generations directly.

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/postgrestarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

type retentionRun struct {
	*scenario.Run
	maintainer fakegithub.User
	issue      int
	probe      *postgrestarget.Probe
}

func newRetentionRun(t *testing.T, definition string) retentionRun {
	t.Helper()
	intake := &configurabletarget.Intake{}
	t.Cleanup(func() {
		for _, failure := range intake.PermanentFailures() {
			t.Errorf("delivery %s (%s.%s) failed permanently: %s", failure.DeliveryID, failure.Event, failure.Action, failure.Cause)
		}
	})
	factory, probe := postgrestarget.NewProbed(t, intake)
	run := scenario.New(t, scenario.Config{Target: factory, Files: repositoryFiles(map[string]string{"x": definition})})
	maintainer := run.User(baseline.Maintainer, fakegithub.Write)
	issue := run.OpenIssue(maintainer, "Add a greeting", "Add a file with a friendly greeting for new contributors.")
	return retentionRun{Run: run, maintainer: maintainer, issue: issue, probe: probe}
}

func (run retentionRun) workItem(t *testing.T) repository.WorkItem {
	t.Helper()
	var id string
	if err := run.probe.Pool().QueryRow(t.Context(), `SELECT id FROM coordinator_work_items`).Scan(&id); err != nil {
		t.Fatalf("read the Work Item ID: %v", err)
	}
	item, err := run.probe.Database().CoordinatorRepositories().WorkItems.Get(t.Context(), id)
	if err != nil {
		t.Fatalf("read the Work Item: %v", err)
	}
	return item
}

// generations returns the statuses of every retention generation, in
// creation order, failing for one whose owner is not the Work Item.
func (run retentionRun) generations(t *testing.T) []string {
	t.Helper()
	workItem := run.workItem(t).ID
	rows, err := run.probe.Pool().Query(t.Context(), `SELECT owner_kind, owner_id, status FROM participant_retention_generations ORDER BY created_at, id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var statuses []string
	for rows.Next() {
		var kind, owner, status string
		if err := rows.Scan(&kind, &owner, &status); err != nil {
			t.Fatal(err)
		}
		if kind != "coordinator" || owner != workItem {
			t.Errorf("retention generation of owner %s/%s, want the Work Item coordinator/%s", kind, owner, workItem)
		}
		statuses = append(statuses, status)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return statuses
}

func wantGenerations(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("retention generations = %q, want %q", got, want)
	}
}

// A COMPLETED and a handed-off Work Item keep their Participants: no
// retention generation until the Issue is closed, then exactly one,
// SCHEDULED, however often the closure is redelivered.
func TestRetentionIsScheduledOnlyWhenTheIssueCloses(t *testing.T) {
	t.Parallel()
	for name, script := range map[string]func(run retentionRun){
		"COMPLETED":     func(run retentionRun) { scriptProposal(run.Run) },
		"Human Handoff": func(run retentionRun) { run.Script(baseline.Developer, scriptedagent.Crash()) },
	} {
		t.Run(name, func(t *testing.T) {
			run := newRetentionRun(t, walkingSkeleton)
			script(run)
			run.AddLabel(run.maintainer, run.issue, bindingLabelX)
			run.Step()
			settleForADay(run.Run)
			if state := run.workItem(t).Attempts[0].State; state == attemptCancelled || state == repository.AttemptActive {
				t.Fatalf("Attempt %s before the closure, want it ended", state)
			}
			wantGenerations(t, run.generations(t))

			run.CloseIssue(run.maintainer, run.issue)
			run.Step()
			settle(run.Run)
			for _, delivery := range run.GitHub().Deliveries() {
				if delivery.Event == "issues" && delivery.Action == "closed" {
					run.Redeliver(delivery.ID)
				}
			}
			run.Step()
			settle(run.Run)
			wantGenerations(t, run.generations(t), "SCHEDULED")
		})
	}
}

// A closure during a live Turn finds the owner busy: the coordinator retries
// the scheduling, which succeeds once the stopped Turn finished.
func TestRetentionIsRetriedWhileTheStoppedTurnFinishes(t *testing.T) {
	t.Parallel()
	run := newRetentionRun(t, reviewWorkflow)
	closeDuringTheTurn(run.Run, run.maintainer, run.issue)
	run.AddLabel(run.maintainer, run.issue, bindingLabelX)
	run.Step()
	settleForADay(run.Run)

	wantCancelled(t, run.workItem(t))
	wantGenerations(t, run.generations(t), "SCHEDULED")
}

// A binding after the Issue is reopened cancels the generation and starts a
// new Attempt, which provisions and uses the Work Item's Participant again
// and completes. Reopening alone cancels nothing: the Work Item is dormant.
func TestABindingAfterTheReopenCancelsTheRetention(t *testing.T) {
	t.Parallel()
	run := newRetentionRun(t, walkingSkeleton)
	scriptProposal(run.Run)
	run.AddLabel(run.maintainer, run.issue, bindingLabelX)
	run.Step()
	run.CloseIssue(run.maintainer, run.issue)
	run.Step()
	settle(run.Run)
	run.ReopenIssue(run.maintainer, run.issue)
	run.Step()
	settle(run.Run)
	wantGenerations(t, run.generations(t), "SCHEDULED")

	run.Script(baseline.Developer,
		scriptedagent.PublishChanges("Adds the greeting again."),
		scriptedagent.Finish(baseline.OutcomePublished, "Published the greeting again."))
	run.RemoveLabel(run.maintainer, run.issue, bindingLabelX)
	run.AddLabel(run.maintainer, run.issue, bindingLabelX)
	run.Step()
	settle(run.Run)

	wantGenerations(t, run.generations(t), "CANCELLED")
	item := run.workItem(t)
	if len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
		t.Errorf("Attempts = %+v, want the first Attempt and a COMPLETED second one", item.Attempts)
	}
	if admissions := run.Effects().Admissions; len(admissions) != 2 {
		t.Errorf("admissions = %+v, want one Turn per Attempt", admissions)
	}
}

// G3 on the PostgreSQL platform: closing, reopening, and closing the Issue
// again without a binding keeps the first closure's generation, the only
// one.
func TestAClosureAfterAReopenKeepsTheOneGeneration(t *testing.T) {
	t.Parallel()
	run := newRetentionRun(t, walkingSkeleton)
	scriptProposal(run.Run)
	run.AddLabel(run.maintainer, run.issue, bindingLabelX)
	run.Step()
	for range 2 {
		run.CloseIssue(run.maintainer, run.issue)
		run.Step()
		settle(run.Run)
		run.ReopenIssue(run.maintainer, run.issue)
		run.Step()
		settle(run.Run)
	}
	run.CloseIssue(run.maintainer, run.issue)
	run.Step()
	settle(run.Run)
	wantGenerations(t, run.generations(t), "SCHEDULED")
	if retained := retainEffects(run.workItem(t)); len(retained) != 1 || retained[0].State != repository.EffectDone {
		t.Errorf("retain effects = %+v, want the first closure's only, DONE", retained)
	}
}

// Round-1 nit on the PostgreSQL platform: a Work Item handed off before its
// first Turn, which provisioned no Participant, keeps no retention
// generation when its Issue is closed.
func TestNoGenerationWithoutPlatformParticipants(t *testing.T) {
	t.Parallel()
	started := strings.Replace(walkingSkeleton, "    profile: developer\n",
		"    profile: developer\n    on_start:\n      - github_label_add: work:started\n", 1)
	run := newRetentionRun(t, started)
	run.GitHub().InjectFault(fakegithub.Fault{
		Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/labels", Body: "work:started", Status: http.StatusBadGateway, Times: -1,
	})
	scriptProposal(run.Run)
	run.AddLabel(run.maintainer, run.issue, bindingLabelX)
	run.Step()
	settleForADay(run.Run)
	if state := run.workItem(t).Attempts[0].State; state != repository.AttemptHumanHandoff || len(run.Effects().Admissions) != 0 {
		t.Fatalf("Attempt %s with admissions %+v, want it handed off before any Turn", state, run.Effects().Admissions)
	}
	run.CloseIssue(run.maintainer, run.issue)
	run.Step()
	settleForADay(run.Run)
	wantGenerations(t, run.generations(t))
	if retained := retainEffects(run.workItem(t)); len(retained) != 0 {
		t.Errorf("retain effects = %+v, want none", retained)
	}
}
