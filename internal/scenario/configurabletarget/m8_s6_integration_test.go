//go:build integration

package configurabletarget_test

import (
	"net/http"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// GitHub opens the Pull Request of a Work Item without a Linked Issue and the
// response is lost. Omnigrex finds that Pull Request, which closes no Issue, and
// the work goes on once a person resumes the interrupted Turn. The memory platform recovers no mutation of a completed
// Turn, so the scenario runs on PostgreSQL alone.
func TestALostPullRequestResponseWithoutAnIssueIsRecovered(t *testing.T) {
	t.Parallel()
	run := &lifecycleRun{newMirrorRun(t, conversationTargets["postgres"], lifecycleFiles(t, mergedActions), "")}
	lost := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: pullsAPI, Status: http.StatusBadGateway, AfterApply: true, Times: 1})
	finish := scriptedagent.Finish("published", "Published it.")
	run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), finish)
	run.begin(developmentFlow, false)
	settleForADay(run.Run)

	if lost() != 1 {
		t.Fatalf("GitHub lost %d responses, want one", lost())
	}
	run.inState(developmentFlow, 1, repository.AttemptHumanHandoff)
	run.Script(baseline.Developer, scriptedagent.PublishChanges("Adds the rest."), finish)
	result, err := run.core.Act(t.Context(), "W-1", configurabletarget.HumanAction{Kind: configurabletarget.ActionResume, By: ann, Key: "resume"})
	if run.must(err); !result.Accepted {
		t.Fatalf("resuming W-1 = %+v, want it accepted", result)
	}
	run.settled()
	run.wantProposal()
	run.inState(developmentFlow, 2, repository.AttemptCompleted)
}
