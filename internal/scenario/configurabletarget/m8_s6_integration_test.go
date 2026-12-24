//go:build integration

package configurabletarget_test

import (
	"net/http"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// GitHub opens the Pull Request of a Work Item, which closes no Issue, and the
// response is lost: the Work Item has none, or its Workflow keeps it open. Omnigrex
// finds that Pull Request, and the work goes on once a person resumes the
// interrupted Turn. The memory platform recovers no mutation of a completed
// Turn, so the scenario runs on PostgreSQL alone.
func TestALostPullRequestResponseThatClosesNoIssueIsRecovered(t *testing.T) {
	t.Parallel()
	for workflow, linked := range map[string]bool{developmentFlow: false, handmergedFlow: true} {
		t.Run(workflow, func(t *testing.T) {
			t.Parallel()
			run := &lifecycleRun{newMirrorRun(t, conversationTargets["postgres"], lifecycleFiles(t, mergedActions), "")}
			lost := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: pullsAPI, Status: http.StatusBadGateway, AfterApply: true, Times: 1})
			run.proposes("published")
			run.begin(workflow, linked)
			settleForADay(run.Run)

			if lost() != 1 {
				t.Fatalf("GitHub lost %d responses, want one", lost())
			}
			run.inState(workflow, 1, repository.AttemptHumanHandoff)
			run.Script(baseline.Developer, scriptedagent.PublishChanges("Adds the rest."), scriptedagent.Finish("published", "Published it."))
			run.resume()
			run.wantProposal()
			run.inState(workflow, 2, repository.AttemptCompleted)
		})
	}
}
