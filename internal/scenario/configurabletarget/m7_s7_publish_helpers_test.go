package configurabletarget_test

// M7 slice S7: helpers that the S7 publish scenarios share: the resumable
// milestone, handoff and push checks, and the git data API paths of the
// fake.

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// recoveryAdvice is what a handoff of a Side Pull Request the Stage cannot
// build on or merge tells the human to do.
const recoveryAdvice = "Close the Side Pull Request and resume"

// s7ResumableMilestone is the milestone Workflow whose /omnigrex replan
// also starts a new Attempt from Human Handoff.
func s7ResumableMilestone(merge string) string {
	planning := strings.Replace(s7Planning, "      - github_command: replan\n", "      - github_command: replan\n        reactivates: [human_handoff]\n", 1)
	return planning + publishDefinition("plan", merge) + s7Dispatch
}

// latestHandoff checks that the Work Item's latest Attempt, its attempts-th,
// handed off with cause on a publish activation, with a detail that
// contains detail, and returns it.
func latestHandoff(t *testing.T, run *scenario.Run, read workItemReader, attempts int, cause repository.HandoffCause, detail string) repository.Attempt {
	t.Helper()
	item := mustRead(t, read)
	if len(item.Attempts) != attempts {
		t.Fatalf("Attempts = %s, want %d; Omnigrex reported %q", described(item.Attempts), attempts, omnigrexCommentBodies(t, run))
	}
	attempt := item.Attempts[attempts-1]
	if attempt.State != repository.AttemptHumanHandoff || attempt.Handoff == nil || attempt.Handoff.Cause != cause {
		t.Fatalf("Attempt %d = %s, Handoff %+v, want a Human Handoff with cause %s; Omnigrex reported %q",
			attempts, described(item.Attempts), attempt.Handoff, cause, omnigrexCommentBodies(t, run))
	}
	publish := activationsOf(attempt, publishStage)
	if len(publish) == 0 || attempt.Handoff.Activation != publish[len(publish)-1].ID {
		t.Errorf("Handoff %+v, %s activations %+v: want the publish activation handed off", attempt.Handoff, publishStage, publish)
	}
	if !strings.Contains(attempt.Handoff.Detail, detail) {
		t.Errorf("Handoff detail %q, want it to contain %q", attempt.Handoff.Detail, detail)
	}
	return attempt
}

// resume adds omnigrex:run to the Issue #1, removing it first when it is
// still there, and runs to quiescence.
func resume(run *scenario.Run, maintainer fakegithub.User) {
	if slices.Contains(issueLabelsOf(run), legacyStartLabel) {
		run.RemoveLabel(maintainer, workItem, legacyStartLabel)
		run.Step()
	}
	run.AddLabel(maintainer, workItem, legacyStartLabel)
	run.Step()
	settle(run)
}

// passChecks reports the required check ci passed on head and polls.
func passChecks(run *scenario.Run, head string) {
	run.SetCheckRun(head, baseline.CheckName, "completed", "success")
	run.AdvanceClock(publishWait)
	run.Step()
	settle(run)
}

// wantMainLacks checks that the default branch holds no file at path.
func wantMainLacks(t *testing.T, run *scenario.Run, path string) {
	t.Helper()
	client, token := developerClient(t, run)
	if content, err := client.FetchRepositoryFile(t.Context(), token, scenario.Owner, scenario.Repository, path, run.GitHub().DefaultBranchHead()); err == nil {
		t.Errorf("main holds %s = %q, which Omnigrex never pushed: want no merge of a foreign commit", path, content)
	}
}

// sidePushes are the Developer App's pushes onto sideBranch, in order.
func sidePushes(run *scenario.Run) []string {
	var heads []string
	for _, push := range pushesOf(run, sideBranch) {
		if push.Actor == developerBot {
			heads = append(heads, push.Details["after"])
		}
	}
	return heads
}

// wantNoMergeOf checks that no Omnigrex App merged the Side Pull Request
// number, and that main never got path.
func wantNoMergeOf(t *testing.T, run *scenario.Run, number int, path string) {
	t.Helper()
	if merges := sideMerges(run, number); len(merges) != 0 {
		t.Errorf("merge calls = %+v, want none of a head no activation pushed", merges)
	}
	if path != "" {
		wantMainLacks(t, run, path)
	}
}

// publishedMessageOne is the Stage's commit message for P1 of #1.
const publishedMessageOne = "Add revision 1 of the plan for #1"

// resetSideBranchToMain resets the Side Pull Request's branch to the
// default branch's head, as a human may.
func resetSideBranchToMain(t *testing.T, run *scenario.Run, maintainer fakegithub.User) {
	t.Helper()
	if err := run.GitHub().ResetBranch(maintainer, sideBranch, run.GitHub().DefaultBranchHead()); err != nil {
		t.Fatal(err)
	}
}

// untrustedHead is the handoff detail of a Side Pull Request at a head that
// no activation of the Stage recorded.
const untrustedHead = "which no activation of the Stage publish_plan recorded"

// gitAPI is the path of the git data API of the scenario's repository.
const gitAPI = "/repos/" + scenario.Owner + "/" + scenario.Repository + "/git"

// createdCommits are the commits that the Developer App created through
// the git data API, in order.
func createdCommits(run *scenario.Run) []string {
	var commits []string
	for _, mutation := range run.GitHub().Mutations() {
		if mutation.Method == http.MethodPost && mutation.Path == gitAPI+"/commits" && mutation.Actor == developerBot {
			commits = append(commits, mutation.Details["sha"])
		}
	}
	return commits
}

// publishOntoOpenSidePullRequest publishes P1 without merge into a Side
// Pull Request, then replans P2 and publishes it onto that open Side Pull
// Request, after arrange, and runs past the poll interval. It returns the
// Run, the Work Item's reader, the Side Pull Request, and the Developer
// App's pushes onto its branch before P2.
func publishOntoOpenSidePullRequest(t *testing.T, target readableTarget, arrange func(*scenario.Run, fakegithub.User)) (*scenario.Run, workItemReader, fakegithub.ProjectedPullRequest, []string) {
	t.Helper()
	run, maintainer, read := s7Run(t, target, s7ResumableMilestone(""), milestonePlanOne)
	run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
	publishCommand(run, maintainer)
	side := wantSidePulls(t, run, 1)[0]
	pushed := sidePushes(run)

	advanceDefaultBranch(run, maintainer, "redesign-two")
	run.Script(planner, planned(milestonePlanTwo))
	omnigrexCommand(run, maintainer, workItem, "replan")
	arrange(run, maintainer)
	run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
	publishCommand(run, maintainer)
	run.AdvanceClock(publishWait)
	run.Step()
	settle(run)
	return run, read, side, pushed
}

// pullsAPI is the path of the Pull Requests of the scenario's repository.
const pullsAPI = "/repos/" + scenario.Owner + "/" + scenario.Repository + "/pulls"

// wantPublishHandoff checks that the Work Item's one Attempt handed off with
// cause on its one publish activation, and that nothing merged the Side
// Pull Request number.
func wantPublishHandoff(t *testing.T, run *scenario.Run, read workItemReader, cause repository.HandoffCause, number int) {
	t.Helper()
	item := mustRead(t, read)
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptHumanHandoff || item.Attempts[0].Handoff == nil {
		t.Fatalf("Attempts = %s, want one in HUMAN_HANDOFF; Omnigrex reported %q", described(item.Attempts), omnigrexCommentBodies(t, run))
	}
	attempt := item.Attempts[0]
	publish := activationsOf(attempt, publishStage)
	if attempt.Handoff.Cause != cause || len(publish) != 1 || attempt.Handoff.Activation != publish[0].ID {
		t.Errorf("Handoff %+v, %s activations %+v: want cause %s on the publish activation", attempt.Handoff, publishStage, publish, cause)
	}
	if number != 0 {
		if merges := sideMerges(run, number); len(merges) != 0 {
			t.Errorf("merge calls = %+v, want none", merges)
		}
	}
	wantOnlyMergedIntoMain(t, run, 0)
}

// publishAndWait publishes P1 with merge and returns the Side Pull Request
// and the head the Stage pushed, while the required check ci has not
// reported.
func publishAndWait(t *testing.T, run *scenario.Run, maintainer fakegithub.User) (fakegithub.ProjectedPullRequest, string) {
	t.Helper()
	publishCommand(run, maintainer)
	return wantSidePulls(t, run, 1)[0], pushedHead(t, run)
}
