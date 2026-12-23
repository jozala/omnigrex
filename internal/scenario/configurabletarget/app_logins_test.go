package configurabletarget_test

// Phase-two V2 review fix round 1, test T-C4 (C4), written before the fix:
// each Omnigrex App's authority follows its configured bot login
// (githubprovider.Config DeveloperLogin and ReviewerLogin), never the order of
// Apps(), which only lists Omnigrex's own Apps, whose events never trigger
// (Q16). On the composed memory target the Apps are listed Reviewer first:
// the Reviewer App's native review is still the review authority of
// review_approved (Q5), and only the Developer App's comment still carries
// Omnigrex's marker, so a Reviewer App copy of a configured comment does
// not suppress it (C3).

import (
	"context"
	"slices"
	"strings"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// approvedComment is the github_comment of announcedReview's approval.
const approvedComment = "The review is approved."

// announcedReview is the review chain whose approval also comments on the
// Issue.
var announcedReview = strings.Replace(reviewWorkflow, "        ends_attempt: true\n",
	"        ends_attempt: true\n        actions:\n          - github_comment: "+approvedComment+"\n", 1)

// T-C4 (red): the Apps listed in reverse order change no App's authority.
func TestTheAppAuthoritiesFollowTheConfiguredLogins(t *testing.T) {
	t.Parallel()
	if !strings.Contains(announcedReview, approvedComment) {
		t.Fatal("the review chain's approval has no comment")
	}
	control, maintainer, issue := composedRun(t, &composition{}, workflowFile(announcedReview))
	scriptProposal(control)
	control.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
	control.AddLabel(maintainer, issue, bindingLabelX)
	control.Step()
	settle(control)
	copied := developerComment(t, control, approvedComment)
	if len(githubapi.ParseMarkers(copied)) != 1 {
		t.Fatalf("the configured comment %q carries no Omnigrex marker", copied)
	}

	reversed := &composition{configure: func(config *configurabletarget.Composition) {
		config.Provider.Apps = func(context.Context) ([]string, error) { return []string{reviewerBot, developerBot}, nil }
		config.Provider.DeveloperLogin = func(context.Context) (string, error) { return developerBot, nil }
		config.Provider.ReviewerLogin = func(context.Context) (string, error) { return reviewerBot, nil }
	}}
	run, maintainer, issue := composedRun(t, reversed, workflowFile(announcedReview))
	scriptProposal(run)
	client, token := developerClient(t, run)
	var own string
	var copyErr error
	run.Script(baseline.Reviewer,
		scriptedagent.Hook(func(context.Context) error {
			if own, copyErr = ownCopy(client, token, copied); copyErr == nil {
				copyErr = run.GitHub().BotComment(scenario.ReviewerApp, issue, own)
			}
			return copyErr
		}),
		scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	if copyErr != nil {
		t.Fatalf("copy the comment: %v", copyErr)
	}

	// Review authority: the Reviewer App's approval declares the outcome.
	wantCalls(t, run, append(slices.Clone(proposalCalls), reviewCalls...)...)
	if labels := issueLabelsOf(run); !slices.Contains(labels, completedLabel) {
		t.Errorf("Issue labels = %q, want %s: the Reviewer App's approval is the review authority", labels, completedLabel)
	}
	// Comment dedup: the Developer App still posts its own comment, once.
	if got := developerComment(t, run, approvedComment); got != own {
		t.Errorf("the Developer App's comment = %q, want %q", got, own)
	}
	// Q16: neither App's events trigger, whatever the order of Apps().
	var stages []string
	for _, admission := range run.Effects().Admissions {
		stages = append(stages, admission.Stage)
	}
	if !slices.Equal(stages, []string{"development", "review"}) {
		t.Errorf("admitted Stages = %q, want development and review once each", stages)
	}
}
