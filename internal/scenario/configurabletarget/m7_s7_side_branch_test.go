package configurabletarget_test

// M7 slice S7: the Side Pull Request branch is omnigrex/publish/issue-<N>/
// <stage>, beside the Change Proposal branch omnigrex/issue-<N>, since git
// cannot hold a branch under another (M7-Q54, amended during S7).

import (
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// proposalAndPublish plans the Issue, opens its Change Proposal on the
// Work Item's branch, and then publishes the plan through a Side Pull
// Request; a push onto the Change Proposal would start respond.
const proposalAndPublish = `version: 1
stages:
  planning:
    profile: planner
    instructions: Plan the Issue.
    inputs: [issue]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      planned:
        kind: plan_published
        actions:
          - omnigrex_event: plan.ready
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [issue]
    triggers:
      - omnigrex_event: plan.ready
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  publish_plan:
    kind: repository_publish
    document: plan
    path: docs/plans/issue-{issue}.md
    message: "Publish the plan of #{issue}"
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      published: {}
  respond:
    profile: developer
    instructions: Respond to the push onto the Change Proposal.
    inputs: [issue]
    triggers:
      - github_push: change_proposal
    outcomes:
      responded:
        kind: done
`

// developerPulls are the Pull Requests the Developer App opened other than
// the Change Proposal, in number order.
func developerPulls(run *scenario.Run) []fakegithub.ProjectedPullRequest {
	var pulls []fakegithub.ProjectedPullRequest
	for _, pull := range run.GitHub().Projection().PullRequests {
		if pull.Author == developerBot && pull.Head != branch {
			pulls = append(pulls, pull)
		}
	}
	return pulls
}

// A Work Item whose Change Proposal is on its branch omnigrex/issue-<N>
// publishes its plan through a Side Pull Request on a branch that git can
// hold beside it, and a push onto that branch starts no Stage that
// subscribes to pushes onto the Change Proposal (M7-Q54).
func TestPublishOpensItsSidePullRequestBesideTheChangeProposal(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		files := workflowFile(proposalAndPublish)
		files[".omnigrex/team/planner.md"] = plannerProfile
		run, maintainer, issue, read := readableRun(t, target, files)
		run.Script(planner, planned(milestonePlanOne))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if _, found := run.GitHub().Branch(branch); !found {
			t.Fatalf("no Change Proposal branch %s; Omnigrex reported %q", branch, omnigrexCommentBodies(t, run))
		}
		pulls := developerPulls(run)
		if len(pulls) != 1 {
			t.Fatalf("Side Pull Requests = %+v, want one beside the Change Proposal; Omnigrex reported %q", pulls, omnigrexCommentBodies(t, run))
		}
		side := pulls[0]
		if strings.HasPrefix(side.Head, branch+"/") || side.State != "open" {
			t.Errorf("Side Pull Request %+v, want it open on a branch outside %s", side, branch)
		}
		if got := fileAt(t, run, side.HeadSHA, "docs/plans/issue-1.md"); got != milestonePlanOne {
			t.Errorf("docs/plans/issue-1.md = %q, want the plan", got)
		}
		attempt := wantActive(t, run, read)
		if outcomes := outcomesOf(attempt, "publish_plan"); !slices.Equal(outcomes, []string{"published"}) {
			t.Errorf("publish_plan outcomes = %q, want published", outcomes)
		}

		run.PushBranch(maintainer, side.Head, map[string]string{"docs/notes.md": "A human note.\n"})
		run.Step()
		settle(run)
		if stages := admittedStages(run); slices.Contains(stages, "respond") {
			t.Errorf("admitted Stages = %q, want no respond: a push onto the Side Pull Request is no push onto the Change Proposal", stages)
		}
	})
}
