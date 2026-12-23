package configurabletarget_test

// M8 slice S3, scenarios of what its reviews found: closing while GitHub is
// down, what a mirrored question shows, and a Linked Issue whose Work Item
// nobody started.

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// closing-waits-for-nothing (UI-Q41): on_cancel acts on the Change Proposal,
// which only GitHub knows while the Work Item has recorded none. Ann closes the
// Work Item while GitHub answers nothing about Pull Requests, and that succeeds
// at once. When GitHub is back, the action looks for the Change Proposal, finds
// none, and is skipped, and the next one runs.
func TestClosingWaitsForNoAnswerOfGitHub(t *testing.T) {
	t.Parallel()
	const left = "Omnigrex left this Issue."
	workflow := strings.Replace(kindsWorkflow, "stages:\n", "on_cancel:\n  - github_label_add: work:ready\n    on: change_proposal\n  - github_comment: "+left+"\nstages:\n", 1)
	mirrorScenario(t, "closing-waits-for-nothing", workflowFile(workflow), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
		run.Script(baseline.Developer, scriptedagent.Ask("language", baseline.Question), scriptedagent.Finish("waiting", "Asked for the language."))
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)
		end := run.GitHub().InjectOutage(fakegithub.Fault{Method: http.MethodGet, Path: strings.TrimSuffix(issuesPath, "issues") + "pulls", Status: http.StatusServiceUnavailable})

		run.must(run.core.Close(t.Context(), ann, "W-1"))
		if item := run.item(1); !item.Closed || run.attemptState() != repository.AttemptCancelled {
			t.Errorf("W-1 is closed: %t with an Attempt that is %s, want Ann's closing to succeed without GitHub", item.Closed, run.attemptState())
		}
		run.Step()
		if _, effect := effectOf(t, run.item(1), "github_label_add", cpReadyLabel); effect.State != repository.EffectPending || effect.LastError == "" {
			t.Errorf("the action on the Change Proposal is %+v during the outage, want it to be tried again", effect)
		}
		end()
		run.AdvanceClock(time.Hour)
		run.Step()
		settle(run.Run)
		if _, effect := effectOf(t, run.item(1), "github_label_add", cpReadyLabel); effect.State != repository.EffectSkipped {
			t.Errorf("the action on the Change Proposal is %+v, want it SKIPPED without one", effect)
		}
		wantComments(t, run.mirrored(number), holds(baseline.Question), didBy(ann, "closed"), holds(left))
	})
}

// a-question-shows-no-secret (UI-Q17, Q43): the Developer asks a question that
// names the credential of the model provider. The Issue shows the question
// signed by the Developer, without the credential.
func TestAMirroredQuestionIsRedactedAndSigned(t *testing.T) {
	t.Parallel()
	mirrorScenario(t, "a-question-shows-no-secret", workflowFile(kindsWorkflow), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
		run.Script(baseline.Developer,
			scriptedagent.Ask("key", "May I use the key "+scenario.ProviderAPIKey+"?"), scriptedagent.Finish("waiting", "Asked for the key."))
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)
		comments := run.mirrored(number)
		wantComments(t, comments, holds("May I use the key ", "`"+baseline.Developer+"` [Developer]"))
		if shown := strings.Join(comments, "\n"); strings.Contains(shown, scenario.ProviderAPIKey) {
			t.Errorf("the Issue shows the credential of the model provider: %s", shown)
		}
	})
}

// a-work-item-that-nobody-started (UI-Q15): Ann linked her Work Item, which
// runs no Workflow, to an Issue. A label, a command, an unknown command, an
// answer, and omnigrex:run on it start nothing, and Omnigrex goes on. The
// comments are entries like any other.
func TestNothingStartsAWorkItemThatNobodyStarted(t *testing.T) {
	t.Parallel()
	commands := []string{"/omnigrex polish\nMake it shine.", "/omnigrex nonsense", "/omnigrex answer R1\nIn Polish.", "/omnigrex amend\nIn Polish.", "/omnigrex steer\nIn Polish."}
	mirrorScenario(t, "a-work-item-that-nobody-started", conversationFiles(), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Greeting?", "We never greet anyone.")
		run.storeUnlinked()
		run.must(run.core.LinkIssue(t.Context(), ann, "W-1", number))
		run.Step()
		settle(run.Run)

		for _, label := range []string{againLabel, legacyStartLabel} {
			run.AddLabel(run.alice, number, label)
			run.Step()
		}
		for _, command := range commands {
			run.commented(run.alice, number, command)
			run.Step()
		}
		settle(run.Run)
		if item := run.item(1); len(item.Attempts) != 0 || item.Closed || len(admittedStages(run.Run)) != 0 {
			t.Errorf("W-1 has %d Attempts and is closed: %t, with the Stages %q, want nothing started", len(item.Attempts), item.Closed, admittedStages(run.Run))
		}
		for _, command := range commands {
			if count := countEntries(run.conversation(), command); count != 1 {
				t.Errorf("entries of %q = %d, want one", command, count)
			}
		}
	})
}
