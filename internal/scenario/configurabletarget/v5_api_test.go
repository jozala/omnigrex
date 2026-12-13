package configurabletarget_test

// Phase-two slice V5: the queue's recorded reasons, with the repository API
// of internal/coordinator/repository/repositorytest/queue.go
// (Activation.Revision, Activation.Dropped, DropSuperseded, and
// DropStaleRevision). This file names that API, so it fails to compile until
// V5 adds it.

import (
	"slices"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// The queued requests that never ran record why: the first notes request
// and the reviews of earlier heads were SUPERSEDED (queued-same-stage-
// superseded), and the human_fix request of a reviewed commit that was no
// longer the head at dequeue is STALE_REVISION, with the reviewed commit as
// its revision. An activation that ran was dropped for no reason.
func TestQueuedRequestsRecordWhyTheyNeverRan(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		scriptProposal(run, meanwhile(run, func() {
			run.Comment(maintainer, issue, "/omnigrex notes")
			run.Comment(maintainer, issue, "/omnigrex polish")
			run.Comment(maintainer, issue, "/omnigrex notes")
		}))
		scriptPublication(run, "Polished the greeting.")
		scriptPublication(run, "Added the release notes.")
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		var dropped []string
		for _, activation := range mustRead(t, read).Attempts[0].Activations {
			switch {
			case activation.Outcome != "" && activation.Dropped != "":
				t.Errorf("activation %+v ran and is dropped, want no reason", activation)
			case activation.Outcome == "":
				if activation.Dropped != repository.DropSuperseded {
					t.Errorf("activation %+v never ran, want it dropped SUPERSEDED", activation)
				}
				dropped = append(dropped, activation.Stage)
			}
		}
		slices.Sort(dropped)
		if !slices.Equal(dropped, []string{"notes", "review", "review"}) {
			t.Errorf("superseded activations = %q, want the first notes request and two reviews", dropped)
		}
	})
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		var reviewed string
		run.Script(baseline.Developer,
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			meanwhile(run, func() {
				reviewed = run.GitHub().Projection().PullRequests[0].HeadSHA
				run.SubmitReview(maintainer, pullRequest, githubapi.ReviewRequestChanges, "Please use English.")
			}),
			scriptedagent.PublishChanges("Wrote the greeting in English."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		activations := mustRead(t, read).Attempts[0].Activations
		fix := slices.IndexFunc(activations, func(activation repository.Activation) bool { return activation.Stage == "human_fix" })
		if fix < 0 {
			t.Fatalf("activations = %+v, want the human_fix request", activations)
		}
		if got := activations[fix]; got.Dropped != repository.DropStaleRevision || got.Revision != reviewed || got.Outcome != "" {
			t.Errorf("human_fix activation = %+v, want it dropped STALE_REVISION with the reviewed commit %s as its revision", got, reviewed)
		}
	})
}
