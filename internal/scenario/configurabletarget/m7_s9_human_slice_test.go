package configurabletarget_test

// A slice that a human binds (M7-Q23: the shipped slice template admits a
// human binding label beside workflow: milestone). It has no Source Work
// Item, so its slice.asks and slice.stopped are recorded and logged and
// start nothing, and the slice still runs as on a milestone: the question
// waits on the slice Issue, the plan and the ATDD commit are posted there
// (section 3.12, M7-Q53), and a stop hands it off with its comment.

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/coordinator/workitem"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// s9ATDDOutput is the ATDD agent's Stage output: the ATDD commit and the
// failing output.
const s9ATDDOutput = "ATDD commit: 0123456789abcdef0123456789abcdef01234567\n\n" +
	"FAIL TestGreeting: greeting.md does not exist\n"

func TestHumanBoundSliceRunsWithoutAMilestone(t *testing.T) {
	t.Parallel()
	onIssuesTargets(t, func(t *testing.T, target issuesTarget) {
		run := newS9Run(t, target)
		slice := run.OpenIssue(run.maintainer, "Greeting file", "Write the greeting file, test first.")
		run.Script(planner, run.ask(run.sliceDefinition, "planning", sliceQuestion)...)
		run.AddLabel(run.maintainer, slice, sliceLabel)
		run.Step()
		settle(run.Run)

		planning := fmt.Sprintf("planning PLANNER #%d", slice)
		wantIssueAdmissions(t, run.Run, planning)
		if waits := run.item(slice).Waits; len(waits) != 1 || !waits[0].Open() {
			t.Fatalf("slice Waits = %+v, want its planning waiting for an answer on the slice Issue", waits)
		}

		run.Script(planner, scriptedagent.AssessInput("The maintainer chose English."), planned(s9SlicePlan))
		run.Script(atddProfile,
			scriptedagent.OpenChangeProposal("Acceptance tests of the slice", "Adds the failing acceptance tests of the slice."),
			scriptedagent.FinishWithOutput(run.outcomeOfKind(run.sliceDefinition, "atdd", "change_proposal_published"), "Committed the failing acceptance tests.", s9ATDDOutput))
		run.Script(baseline.Developer, run.block(run.sliceDefinition, "development", "The greeting's wording needs a human."))
		run.comment(slice, baseline.Answer)

		wantIssueAdmissions(t, run.Run, planning, planning,
			fmt.Sprintf("atdd DEVELOPER #%d", slice), fmt.Sprintf("development DEVELOPER #%d", slice))
		if state := run.latest(slice).State; state != repository.AttemptHumanHandoff {
			t.Errorf("the slice's latest Attempt = %s, want HUMAN_HANDOFF after development blocked", state)
		}
		comments := omnigrexCommentsOn(t, run.Run, slice)
		for what, text := range map[string]string{
			"the slice plan":                     planPhrase(s9SlicePlan),
			"the ATDD commit and failing output": "ATDD commit: 0123456789abcdef0123456789abcdef01234567",
			"the Human Handoff comment":          "stopped working on this slice",
		} {
			if !slices.ContainsFunc(comments, func(body string) bool { return strings.Contains(body, text) }) {
				t.Errorf("Omnigrex comments on the slice #%d lack %s %q:\n%s", slice, what, text, strings.Join(comments, "\n----\n"))
			}
		}
		if _, err := run.read(t.Context(), run.milestone); err == nil {
			t.Errorf("the unbound milestone #%d has a Work Item, want the slice's events to start nothing there", run.milestone)
		}
	})
}

// The integrity Reviewer finds the ATDD commit where its instructions and
// its Profile send it: list_conversation returns the Stage output of atdd
// whole, and the entry of Omnigrex's comment does not hold it (UI-Q7).
func TestTheIntegrityReviewerReadsTheATDDCommit(t *testing.T) {
	t.Parallel()
	const found = `Stage output that starts with "ATDD commit:"`
	profile := readTemplate(t, ".omnigrex/team/"+integrityReviewer+".md")
	if !strings.Contains(profile, found) || !strings.Contains(profile, "`list_conversation` returns") {
		t.Errorf("the Profile does not send the Reviewer to the %s:\n%s", found, profile)
	}
	onIssuesTargets(t, func(t *testing.T, target issuesTarget) {
		run := newS9Run(t, target)
		slice := run.OpenIssue(run.maintainer, "Greeting file", "Write the greeting file, test first.")
		run.Script(planner, planned(s9SlicePlan))
		run.Script(atddProfile,
			scriptedagent.OpenChangeProposal("Acceptance tests of the slice", "Adds the failing acceptance tests of the slice."),
			scriptedagent.FinishWithOutput(run.outcomeOfKind(run.sliceDefinition, "atdd", "change_proposal_published"), "Committed the failing acceptance tests.", s9ATDDOutput))
		run.Script(baseline.Developer, run.publishing("development", "Implemented the slice.", scriptedagent.PublishChanges("Implement the slice."), run.passCI())...)
		run.Script(integrityReviewer, scriptedagent.Read(listConversation, nil), run.block(run.sliceDefinition, "integrity_review", "The scenario ends here."))
		run.AddLabel(run.maintainer, slice, sliceLabel)
		run.Step()
		settle(run.Run)

		prompt := onlyPrompt(t, profilePrompts(run.Run, integrityReviewer), 0, "integrity Reviewer")
		wantInOrder(t, "the prompt", prompt, "planner (agent) declared the plan revision P1; get_plan reads it.", "atdd (agent) declared a Stage output; list_conversation reads it.")
		if stage, _ := run.sliceDefinition.Stage("integrity_review"); !strings.Contains(stage.Instructions(), found+" names; list_conversation returns it.") {
			t.Errorf("the instructions do not send the Reviewer to the %s:\n%s", found, stage.Instructions())
		}
		var outputs []string
		for _, entry := range conversationRead(t, run.Run, integrityReviewer) {
			if strings.HasPrefix(entry.Text, "ATDD commit: ") {
				outputs = append(outputs, entry.Author+": "+entry.Text)
			}
		}
		if want := []string{"atdd (agent): " + s9ATDDOutput}; !slices.Equal(outputs, want) {
			t.Errorf("list_conversation returns the ATDD commit in %q, want %q", outputs, want)
		}
	})
}

// conversationRead are the entries that the first list_conversation call of
// profile returned.
func conversationRead(t *testing.T, run *scenario.Run, profile string) []workitem.Entry {
	t.Helper()
	calls := toolResults(run, profile, listConversation)
	if len(calls) == 0 || calls[0].Status != scriptedagent.Succeeded {
		t.Fatalf("list_conversation calls of %s = %+v, want one with a result", profile, calls)
	}
	var answer struct{ Entries []workitem.Entry }
	if err := json.Unmarshal([]byte(calls[0].Text), &answer); err != nil {
		t.Fatalf("the result of list_conversation: %v in %s", err, calls[0].Text)
	}
	return answer.Entries
}
