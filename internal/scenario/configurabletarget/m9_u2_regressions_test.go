package configurabletarget_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// What the reviews of M9 slice U2 found.

// actedWorkflow has a Stage for each way in which a person makes Omnigrex work.
const actedWorkflow = `version: 1
` + startedByHuman + `stages:
  develop:
    profile: developer
    instructions: Implement the Work Item in one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
  respond:
    profile: developer
    instructions: Respond to the Review.
    inputs: [change_proposal, review]
    triggers:
      - review: changes_requested
    outcomes:
      responded:
        kind: done
  look:
    profile: planner
    instructions: Look at it again.
    inputs: [work_item]
    max_activations_per_attempt: 5
    triggers:
      - omnigrex_action: again
        description: Looks at it again.
    outcomes:
      planned:
        kind: plan_published
      stuck:
        kind: blocked
`

// causes are what a person did that changes the state. Each has the time of its
// change, so it comes before everything that it caused.
func (run *pageRun) wantCauses(state string, want ...string) {
	run.t.Helper()
	page, served := run.page(state)
	if !served {
		return
	}
	var told []string
	for index, entry := range page.Timeline {
		told = append(told, strings.TrimSpace(entry.Kind+" "+entry.Stage))
		// The note of a resume and its action are one cause.
		caused := index + 1
		for caused < len(page.Timeline) && page.Timeline[caused].Author != nil {
			caused++
		}
		byPerson := entry.Author != nil && (entry.Author.Kind == "user" || entry.Author.Kind == "code_host_user")
		if byPerson && caused < len(page.Timeline) && !entry.At.Equal(page.Timeline[caused].At) {
			run.t.Errorf("%s %q is at %s, want the time of the %s %s that it caused, %s",
				entry.Kind, entry.Text, entry.At, page.Timeline[caused].Kind, page.Timeline[caused].Stage, page.Timeline[caused].At)
		}
	}
	if !slices.Equal(told, want) {
		run.t.Errorf("the timeline tells\n%s\nwant\n%s", strings.Join(told, "\n"), strings.Join(want, "\n"))
	}
}

func TestTheTimelineTellsAnActionBeforeWhatItCaused(t *testing.T) {
	t.Parallel()
	files := map[string]string{".omnigrex/workflows/delivery.yaml": actedWorkflow}
	publishes := []scriptedagent.Intent{scriptedagent.OpenChangeProposal("Add the greeting", "Adds it."), scriptedagent.Finish("published", "Added.")}
	started := []string{"human_action", "attempt_started", "stage_started develop", "outcome develop", "stage_ended develop"}
	pageScenario(t, "in Omnigrex", files, func(t *testing.T, run *pageRun) {
		run.ClockRuns()
		run.create()
		run.Script(baseline.Developer, publishes...)
		run.acts(configurabletarget.ActionStart, "delivery", "")
		run.Script(baseline.Developer, scriptedagent.Finish("responded", "Shortened."))
		_, err := run.observed.SubmitReview(t.Context(), "W-1", configurabletarget.ReviewSubmission{
			Person: ann, Key: "review-1", Verdict: configurabletarget.VerdictChangesRequested, Text: "Shorten it.",
		})
		run.must(err)
		run.Step()
		run.Script(planner, scriptedagent.Finish("stuck", "Blocked."))
		run.acts(configurabletarget.ActionDeclared, "again", "")
		run.Script(planner, planned("The plan."))
		run.acts(configurabletarget.ActionResume, "", "Go on.")
		run.must(run.core.Close(t.Context(), ann, "W-1"))
		run.wantCauses("closed", append(slices.Clone(started),
			"review", "stage_started respond", "outcome respond", "stage_ended respond",
			"human_action", "stage_started look", "outcome look", "stage_ended look", "human_handoff",
			"human_action", "message", "attempt_started", "stage_started look", "outcome look", "stage_output look", "stage_ended look",
			"human_action", "attempt_cancelled")...)
	})
	for name, ends := range map[string]func(run *pageRun, issue int){
		"by closing the Linked Issue":    func(run *pageRun, issue int) { run.CloseIssue(run.bob, issue) },
		"by merging the Change Proposal": func(run *pageRun, issue int) { run.MergePullRequest(run.bob, issue+1) },
	} {
		pageScenario(t, "on GitHub and ended "+name, files, func(t *testing.T, run *pageRun) {
			run.ClockRuns()
			issue := run.openIssueAfter(run.GitHub(), 0, unlinkedTitle, unlinkedDescription)
			run.Script(baseline.Developer, publishes...)
			run.bind(run.GitHub(), issue, "omnigrex:workflow:delivery")
			ends(run, issue)
			run.Step()
			run.wantCauses("closed", append(slices.Clone(started), "human_action", "attempt_cancelled")...)
		})
	}
}
