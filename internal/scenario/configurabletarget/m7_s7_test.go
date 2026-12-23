package configurabletarget_test

// M7 slice S7 "Side Pull Requests" (M7 plan section 2: M7-Q43, Q51, Q54,
// Q65, Q68, with Q34 and Q42 for pins; design sections 3.8 and 3.9;
// decisions 0100 and 0101). The scenarios run on every target (memory, and
// postgres in the integration tier). They are written from the plan before
// the implementation.
//
// Expected behaviour of the targets:
//
//   - A non-agent repository_publish Stage writes an Omnigrex-held plan,
//     document: plan, the Work Item's own latest plan revision, or
//     document: pinned_plan, its nearest pinned plan, verbatim to path, with
//     the fixed placeholders {work_item}, {source_work_item}, and {revision}, and
//     with message, through the GitHub API with the Developer App (M7-Q43,
//     Q54).
//   - It pushes to its own branch omnigrex/publish/w-<N>/<stage>, with
//     its own marker, and opens a Side Pull Request that is never the Work
//     Item's Change Proposal: CI gates, review and push triggers, the merge
//     Stage, and the merged-Change-Proposal rule ignore it, and a Turn never
//     adopts it (M7-Q54, section 3.9).
//   - With merge: {method, deadline}, it waits for the base branch's required
//     checks and mergeability, merges only the head it pushed, and deletes
//     the branch; without it, the Stage ends once the Pull Request is open
//     and a human merges it. Its one outcome published means merged with
//     merge and opened without it; a missing plan, a refused push, failed
//     checks, a conflict, the deadline, or a refused merge hand off with the
//     cause (M7-Q43, Q54).
//   - A later activation adds a commit to its still-open Side Pull Request,
//     never force-pushing, or opens a new one when the earlier one was
//     merged or closed; a comment on the Issue links each Side Pull Request
//     (M7-Q54).
//   - A plan reaches main only through a Pull Request, never through a direct
//     push (M7-Q43).
//   - A Work Item's current plan is its latest revision that a
//     repository_publish Stage published, or its latest revision when none
//     was published. Pins take the source's current plan, and get_plan
//     returns its text by default, with the index marking each own revision
//     as published or unpublished (M7-Q68, section 3.8).
//
// The plan settles neither the poll interval of a publish that waits to
// merge nor the wording of a handoff cause or of the published marks, so the
// scenarios advance the clock well within the deadline, assert a Human
// Handoff with a cause on the publish activation, and accept any mark that
// says published or unpublished. The scenarios quote message, since a YAML
// plain scalar ends at " #", and accept {revision} rendered as 1 or P1.
//
// The fake GitHub serves the contents API and branch creation, the
// natural way to write one file through the GitHub API; a write onto the
// default branch is refused there, as a protected branch refuses a direct
// push.

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	// publishStage is the repository_publish Stage of the scenarios, and
	// sideBranch the branch of its Side Pull Requests on the Issue #1
	// (M7-Q54).
	publishStage = "publish_plan"
	sideBranch   = "omnigrex/publish/w-1/" + publishStage
	// publishedPath is the path the Stage writes the plan of W-1 to.
	publishedPath = "docs/plans/milestone-w-1.md"

	// publishWait is how long a scenario lets a publish that waits to merge
	// poll, well within its deadline of 2h; the plan settles no interval.
	publishWait = time.Minute

	// The plans of the milestone. milestonePlanOne holds Markdown, a
	// mention, a command line, non-ASCII text, and trailing spaces, which
	// any rendering or normalization would change: a verbatim write keeps
	// it byte for byte.
	milestonePlanOne = "# Milestone plan\n\n" +
		"Deliver the greeting in two slices: `greeting.txt`, then the README link.\n\n" +
		"- [ ] S1: write *Grüße* and \"hello\" <greeting>\n" +
		"- [ ] S2: link it\n\n" +
		"> Approved by @alice.\n\n" +
		"/omnigrex run\n\n" +
		"Trailing spaces stay.  \n"
	milestonePlanTwo   = "## Milestone\n\nMilestone redesign two: deliver the greeting in three slices.\n"
	milestonePlanThree = "## Milestone\n\nMilestone redesign three: deliver the greeting in four slices.\n"
	milestonePlanFour  = "## Milestone\n\nMilestone redesign four: deliver the greeting in five slices.\n"
)

// publishedMessage matches the commit message of revision of the plan of W-1,
// "Add revision {revision} of the plan for {work_item}".
func publishedMessage(revision int) *regexp.Regexp {
	return regexp.MustCompile(fmt.Sprintf(`^Add revision P?%d of the plan for w-1$`, revision))
}

// s7Planning is the milestone's Planner Stage, which plans on
// workflow.started and again on /omnigrex replan; its outcome leaves the
// Attempt idle, so each command wakes a Stage again.
const s7Planning = `version: 1
stages:
  planning:
    profile: planner
    instructions: Investigate the milestone and write its plan.
    inputs: [work_item]
    max_activations_per_attempt: 6
    triggers:
      - omnigrex_event: workflow.started
      - omnigrex_action: replan
        description: Runs replan.
    outcomes:
      planned:
        kind: plan_published
`

// s7Dispatch is the milestone's Dispatcher Stage, which plan.published and
// /omnigrex dispatch wake.
const s7Dispatch = `  dispatch:
    profile: dispatcher
    instructions: Start the Work Items of the published plan that can start now.
    inputs: [work_item]
    max_activations_per_attempt: 6
    triggers:
      - omnigrex_event: plan.published
      - omnigrex_action: dispatch
        description: Runs dispatch.
    outcomes:
      dispatched:
        kind: done
`

// withMerge is the merge member of a publish Stage that merges its Side
// Pull Request (M7-Q54).
const withMerge = "    merge: {method: squash, deadline: 2h}\n"

// publishDefinition is a repository_publish Stage of document, with the
// optional merge member, which /omnigrex publish activates and whose
// published outcome emits plan.published (section 3.9).
func publishDefinition(document, merge string) string {
	return `  ` + publishStage + `:
    kind: repository_publish
    document: ` + document + `
    path: docs/plans/milestone-{work_item}.md
    message: "Add revision {revision} of the plan for {work_item}"
` + merge + `    triggers:
      - omnigrex_action: publish
        description: Runs publish.
    outcomes:
      published:
        actions:
          - omnigrex_event: plan.published
`
}

// s7Milestone is the milestone Workflow: it plans, publishes its own plan
// with the optional merge member, and dispatches, with the other Stages.
func s7Milestone(merge string, others ...string) string {
	return s7Planning + publishDefinition("plan", merge) + s7Dispatch + strings.Join(others, "")
}

// s7Files are the Profiles of the scenarios and the milestone Workflow
// milestone, with the slice Workflow of S6, which milestone starts.
func s7Files(milestone string) map[string]string {
	files := s6Files()
	delete(files, ".omnigrex/workflows/task.yaml")
	delete(files, ".omnigrex/workflows/leaf.yaml")
	files[".omnigrex/workflows/milestone.yaml"] = milestone
	return files
}

// s7Run starts a readable Run of the milestone Workflow milestone, with the
// required check ci on main, and binds the Issue #1, whose Planner declares
// plan as P1.
func s7Run(t *testing.T, target readableTarget, milestone, plan string) (*scenario.Run, fakegithub.User, workItemReader) {
	t.Helper()
	run, maintainer, issue, read := readableRun(t, target, s7Files(milestone))
	run.ProtectBranch("main", fakegithub.RequiredCheck{Context: baseline.CheckName})
	run.Script(planner, planned(plan))
	run.AddLabel(maintainer, issue, milestoneLabel)
	run.Step()
	wantBound(t, run)
	settle(run)
	return run, maintainer, read
}

// publishCommand comments /omnigrex publish on the Issue #1 and runs to
// quiescence, an hour of scenario time, within a merge deadline of 2h.
func publishCommand(run *scenario.Run, maintainer fakegithub.User) {
	omnigrexCommand(run, maintainer, workItem, "publish")
}

// sidePulls are the Pull Requests from sideBranch, in number order.
func sidePulls(run *scenario.Run) []fakegithub.ProjectedPullRequest {
	var pulls []fakegithub.ProjectedPullRequest
	for _, pull := range run.GitHub().Projection().PullRequests {
		if pull.Head == sideBranch {
			pulls = append(pulls, pull)
		}
	}
	return pulls
}

// wantSidePulls returns the Side Pull Requests, wanting count of them, each
// opened by the Developer App onto main with an Omnigrex marker of its own
// (M7-Q54).
func wantSidePulls(t *testing.T, run *scenario.Run, count int) []fakegithub.ProjectedPullRequest {
	t.Helper()
	pulls := sidePulls(run)
	if len(pulls) != count {
		t.Fatalf("Pull Requests from %s = %+v, want %d; all Pull Requests %+v; Omnigrex reported %q",
			sideBranch, pulls, count, run.GitHub().Projection().PullRequests, omnigrexCommentBodies(t, run))
	}
	client, token := developerClient(t, run)
	for _, pull := range pulls {
		if pull.Author != developerBot || pull.Base != "main" {
			t.Errorf("Side Pull Request %+v, want it opened by %s onto main", pull, developerBot)
		}
		read, err := client.GetPullRequest(t.Context(), token, scenario.Owner, scenario.Repository, pull.Number)
		if err != nil {
			t.Fatal(err)
		}
		if markers := githubapi.ParseMarkers(read.Body); len(markers) == 0 {
			t.Errorf("Side Pull Request #%d body %q has no Omnigrex marker, want its own marker", pull.Number, read.Body)
		}
	}
	return pulls
}

// fileAt is the content of the file at path in the commit sha.
func fileAt(t *testing.T, run *scenario.Run, sha, path string) string {
	t.Helper()
	client, token := developerClient(t, run)
	content, err := client.FetchRepositoryFile(t.Context(), token, scenario.Owner, scenario.Repository, path, sha)
	if err != nil {
		t.Fatalf("read %s at %s: %v", path, sha, err)
	}
	return string(content)
}

// wantPublishedFile checks that the file at publishedPath in the commit sha
// is plan, byte for byte (M7-Q43).
func wantPublishedFile(t *testing.T, run *scenario.Run, label, sha, plan string) {
	t.Helper()
	if got := fileAt(t, run, sha, publishedPath); got != plan {
		t.Errorf("%s: %s = %q, want the plan verbatim %q", label, publishedPath, got, plan)
	}
}

// wantCommitMessage checks the message of the commit sha that the Developer
// App wrote.
func wantCommitMessage(t *testing.T, run *scenario.Run, sha string, want *regexp.Regexp) {
	t.Helper()
	message, found := run.GitHub().CommitMessage(sha)
	if !found || !want.MatchString(message) {
		t.Errorf("message of the commit %s = %q (found %t), want one matching %s", sha, message, found, want)
	}
}

// pushesOf are the pushes onto branch, in order.
func pushesOf(run *scenario.Run, branch string) []fakegithub.Mutation {
	var pushes []fakegithub.Mutation
	for _, mutation := range run.GitHub().Mutations() {
		if mutation.Method == "PUSH" && mutation.Details["branch"] == branch {
			pushes = append(pushes, mutation)
		}
	}
	return pushes
}

// pushedHead is the head of the last push of the Developer App onto
// sideBranch: the head the Stage pushed.
func pushedHead(t *testing.T, run *scenario.Run) string {
	t.Helper()
	pushes := pushesOf(run, sideBranch)
	for index := len(pushes) - 1; index >= 0; index-- {
		if pushes[index].Actor == developerBot {
			return pushes[index].Details["after"]
		}
	}
	t.Fatalf("pushes onto %s = %+v, want one by %s", sideBranch, pushes, developerBot)
	return ""
}

// wantNeverForced checks that every push of the Developer App onto
// sideBranch created it or moved it forward, so none rewrote what an
// earlier push left there (M7-Q54).
func wantNeverForced(t *testing.T, run *scenario.Run) {
	t.Helper()
	client, token := developerClient(t, run)
	for _, push := range pushesOf(run, sideBranch) {
		before, after := push.Details["before"], push.Details["after"]
		if push.Actor != developerBot || before == strings.Repeat("0", 40) {
			continue
		}
		behind, err := client.CommitsBehind(t.Context(), token, scenario.Owner, scenario.Repository, before, after)
		if err != nil {
			t.Fatal(err)
		}
		if behind != 0 {
			t.Errorf("push %+v onto %s dropped %d commits, want no force push", push, sideBranch, behind)
		}
	}
}

// sideMerges are the merge calls of the Omnigrex Apps on the Pull Request
// number.
func sideMerges(run *scenario.Run, number int) []fakegithub.Mutation {
	path := fmt.Sprintf("/repos/%s/%s/pulls/%d/merge", scenario.Owner, scenario.Repository, number)
	var merges []fakegithub.Mutation
	for _, mutation := range run.GitHub().Mutations() {
		if mutation.Method == "PUT" && mutation.Path == path && omnigrexApp.MatchString(mutation.Actor) {
			merges = append(merges, mutation)
		}
	}
	return merges
}

// wantOnlyMergedIntoMain checks that every push of an Omnigrex App onto main
// is one of merges: a plan reaches main only through a Pull Request (M7-Q43).
func wantOnlyMergedIntoMain(t *testing.T, run *scenario.Run, merges int) {
	t.Helper()
	var pushes []fakegithub.Mutation
	for _, push := range pushesOf(run, "main") {
		if omnigrexApp.MatchString(push.Actor) {
			pushes = append(pushes, push)
		}
	}
	if len(pushes) != merges {
		t.Errorf("pushes of the Omnigrex Apps onto main = %+v, want only the %d merges", pushes, merges)
	}
}

// wantLinkedOnIssue checks that an Omnigrex comment on the Issue #1 links
// each Pull Request of numbers (M7-Q54).
func wantLinkedOnIssue(t *testing.T, run *scenario.Run, numbers ...int) {
	t.Helper()
	bodies := omnigrexCommentBodies(t, run)
	for _, number := range numbers {
		link := regexp.MustCompile(fmt.Sprintf(`#%d\b|/pull/%d\b`, number, number))
		if !slices.ContainsFunc(bodies, link.MatchString) {
			t.Errorf("no Omnigrex comment on the Issue links the Side Pull Request #%d; Omnigrex commented %q", number, bodies)
		}
	}
}

// wantActive checks that the Work Item's one Attempt is still ACTIVE and
// returns it.
func wantActive(t *testing.T, run *scenario.Run, read workItemReader) repository.Attempt {
	t.Helper()
	item := mustRead(t, read)
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptActive {
		t.Fatalf("Attempts = %s, want one ACTIVE Attempt; Omnigrex reported %q", described(item.Attempts), omnigrexCommentBodies(t, run))
	}
	return item.Attempts[0]
}

// wantNoChangeProposal checks that the Work Item records no Change Proposal:
// a Side Pull Request is never one (M7-Q54).
func wantNoChangeProposal(t *testing.T, read workItemReader) {
	t.Helper()
	if item := mustRead(t, read); len(item.ChangeProposal) != 0 && string(item.ChangeProposal) != "null" {
		t.Errorf("Work Item Change Proposal = %s, want none: a Side Pull Request is never the Change Proposal", item.ChangeProposal)
	}
}

// wantPublishedWithoutTurn checks the outcomes of the Attempt's publish
// activations, and that none ran a Turn.
func wantPublishedWithoutTurn(t *testing.T, attempt repository.Attempt, want ...string) {
	t.Helper()
	if outcomes := outcomesOf(attempt, publishStage); !slices.Equal(outcomes, want) {
		t.Errorf("%s outcomes = %q, want %q", publishStage, outcomes, want)
	}
	for _, activation := range activationsOf(attempt, publishStage) {
		if activation.Participant != "" || activation.TurnRequestID != "" {
			t.Errorf("%s activation = %+v, want no Participant and no Turn", publishStage, activation)
		}
	}
}

// publish-merges-plan-verbatim (M7-Q43, Q54, Q51; section 3.9): the
// milestone plans P1, and /omnigrex publish, where the Definition places
// the Stage, publishes it. The Stage, which runs no Turn, writes P1 byte
// for byte to docs/plans/milestone-w-1.md with the message of its
// placeholders, through the Developer App, on its own branch, and opens a
// Side Pull Request onto main, which an Omnigrex comment on the Issue links.
// It waits while the required check ci has not reported; once ci passes,
// it squash-merges exactly the head it pushed, deletes the branch, and its
// published outcome emits plan.published, which wakes the Dispatcher. The
// plan reaches main only through that merge.
func TestPublishMergesPlanVerbatim(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)

		side := wantSidePulls(t, run, 1)[0]
		head := pushedHead(t, run)
		if side.State != "open" || side.Merged || side.HeadSHA != head {
			t.Errorf("Side Pull Request %+v while ci has not reported, want it open at the pushed head %s", side, head)
		}
		if got := sideMerges(run, side.Number); len(got) != 0 {
			t.Errorf("merge calls before the required check passed = %+v, want none", got)
		}
		wantPublishedFile(t, run, "the pushed head", head, milestonePlanOne)
		wantCommitMessage(t, run, head, publishedMessage(1))
		for _, push := range pushesOf(run, sideBranch) {
			if push.Actor != developerBot {
				t.Errorf("push %+v onto %s, want every push by the Developer App", push, sideBranch)
			}
		}
		client, token := developerClient(t, run)
		files, err := client.ListPullRequestFiles(t.Context(), token, scenario.Owner, scenario.Repository, side.Number)
		if err != nil {
			t.Fatal(err)
		}
		if len(files) != 1 || files[0].Filename != publishedPath {
			t.Errorf("files of the Side Pull Request = %+v, want only %s", files, publishedPath)
		}
		wantLinkedOnIssue(t, run, side.Number)
		wantNoChangeProposal(t, read)
		waiting := wantActive(t, run, read)
		if !slices.ContainsFunc(activationsOf(waiting, publishStage), func(activation repository.Activation) bool {
			return activation.State == repository.ActivationActive
		}) {
			t.Errorf("activations = %+v while ci has not reported, want the %s activation waiting", waiting.Activations, publishStage)
		}

		run.SetCheckRun(head, baseline.CheckName, "completed", "success")
		run.AdvanceClock(publishWait)
		run.Step()
		settle(run)

		merges := sideMerges(run, side.Number)
		if len(merges) != 1 || merges[0].Actor != developerBot || merges[0].Details["sha"] != head || merges[0].Details["merge_method"] != "squash" {
			t.Errorf("merge calls = %+v, want one by %s of the pushed head %s with merge_method squash; Omnigrex reported %q", merges, developerBot, head, omnigrexCommentBodies(t, run))
		}
		if merged := wantSidePulls(t, run, 1)[0]; !merged.Merged {
			t.Errorf("Side Pull Request %+v, want it merged", merged)
		}
		if _, found := run.GitHub().Branch(sideBranch); found {
			t.Errorf("branch %s still exists after the merge, want it deleted", sideBranch)
		}
		wantPublishedFile(t, run, "main after the merge", run.GitHub().DefaultBranchHead(), milestonePlanOne)
		wantOnlyMergedIntoMain(t, run, 1)

		attempt := wantActive(t, run, read)
		wantPublishedWithoutTurn(t, attempt, "published")
		if dispatch := activationsOf(attempt, "dispatch"); len(dispatch) != 1 || dispatch[0].Trigger != "plan.published" {
			t.Errorf("dispatch activations = %+v, want one that plan.published started", dispatch)
		}
		wantIssueAdmissions(t, run, "planning PLANNER #1", "dispatch DISPATCHER #1")
	})
}

// side-pull-request-is-not-change-proposal (M7-Q54, section 3.9): the
// milestone publishes P1 without merge. A human's approving review of the
// Side Pull Request, a push onto its branch, and an /omnigrex respond
// command on it start none of the Stages that subscribe to them on the
// Change Proposal, and the Work Item records no Change Proposal. A human
// merges it, and the Work Item goes on: /omnigrex replan runs the Planner,
// which declares P2, with no handoff for a merged Change Proposal. A later
// publish opens a new Side Pull Request, and a github_merge Stage that a
// human command wakes merges nothing: the Work Item has no Change Proposal
// a Reviewer approved, so it hands off, and the Side Pull Request stays
// open.
func TestSidePullRequestIsNotChangeProposal(t *testing.T) {
	t.Parallel()
	const respond = `  respond:
    profile: developer
    instructions: Respond to the review of the Change Proposal.
    inputs: [work_item]
    max_activations_per_attempt: 3
    triggers:
      - github_pull_request_review: approved
      - github_push: change_proposal
      - omnigrex_action: respond
        description: Runs respond.
    outcomes:
      responded:
        kind: done
  merge:
    kind: github_merge
    method: squash
    deadline: 2h
    triggers:
      - omnigrex_action: merge
        description: Runs merge.
    outcomes:
      merged:
        ends_attempt: true
      conflicted:
        ends_attempt: true
`
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone("", respond), milestonePlanOne)
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		first := wantSidePulls(t, run, 1)[0]

		run.SubmitReview(maintainer, first.Number, githubapi.ReviewApprove, "The plan reads well.")
		run.Step()
		settle(run)
		run.PushBranch(maintainer, sideBranch, map[string]string{"docs/plans/notes.md": "A human note on the plan.\n"})
		run.Step()
		settle(run)
		run.Comment(maintainer, first.Number, "/omnigrex respond")
		run.Step()
		settle(run)

		if stages := admittedStages(run); slices.Contains(stages, "respond") {
			t.Errorf("admitted Stages = %q, want no respond: review, push, and Change Proposal command triggers ignore a Side Pull Request", stages)
		}
		wantNoChangeProposal(t, read)
		wantActive(t, run, read)

		run.MergePullRequest(maintainer, first.Number)
		run.Step()
		settle(run)
		advanceDefaultBranch(run, maintainer, "redesign")
		run.Script(planner, planned(milestonePlanTwo))
		omnigrexCommand(run, maintainer, workItem, "replan")

		attempt := wantActive(t, run, read)
		if outcomes := outcomesOf(attempt, "planning"); !slices.Equal(outcomes, []string{"planned", "planned"}) {
			t.Errorf("planning outcomes = %q, want P1 and, after the human merged the Side Pull Request, P2: the merged-Change-Proposal rule ignores it", outcomes)
		}
		wantNoChangeProposal(t, read)

		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		pulls := wantSidePulls(t, run, 2)
		second := pulls[1]
		if second.State != "open" {
			t.Fatalf("second Side Pull Request %+v, want it open", second)
		}
		omnigrexCommand(run, maintainer, workItem, "merge")

		if got := sideMerges(run, second.Number); len(got) != 0 {
			t.Errorf("merge calls on the Side Pull Request = %+v, want none: the merge Stage ignores it", got)
		}
		if open := wantSidePulls(t, run, 2)[1]; open.State != "open" || open.Merged {
			t.Errorf("Side Pull Request %+v after the merge Stage, want it open", open)
		}
		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptHumanHandoff || item.Attempts[0].Handoff == nil || item.Attempts[0].Handoff.Cause == "" {
			t.Fatalf("Attempts = %s, want the merge Stage to hand off with a cause, since no Reviewer approved a Change Proposal; Omnigrex reported %q", described(item.Attempts), omnigrexCommentBodies(t, run))
		}
		if merge := activationsOf(item.Attempts[0], "merge"); len(merge) != 1 || item.Attempts[0].Handoff.Activation != merge[0].ID {
			t.Errorf("Handoff %+v, merge activations %+v: want the merge activation handed off", item.Attempts[0].Handoff, merge)
		}
	})
}

// republish-adds-commit-to-open-side-pr (M7-Q54, section 3.9): the
// milestone publishes P1 without merge, replans P2, and publishes again:
// the Stage adds a commit with P2 to the still-open Side Pull Request,
// whose new head descends from the old one, and opens no other. A human
// closes it; P3 is published in a new Side Pull Request. A human merges
// that one; P4 is published in a new one again. No push ever rewrites the
// branch, and an Omnigrex comment on the Issue links each Side Pull Request.
func TestRepublishAddsCommitToOpenSidePr(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(""), milestonePlanOne)
		replan := func(name, plan string) {
			advanceDefaultBranch(run, maintainer, name)
			run.Script(planner, planned(plan))
			omnigrexCommand(run, maintainer, workItem, "replan")
		}
		publish := func() {
			run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
			publishCommand(run, maintainer)
		}

		publish()
		first := wantSidePulls(t, run, 1)[0]
		firstHead := pushedHead(t, run)
		wantPublishedFile(t, run, "P1", firstHead, milestonePlanOne)

		replan("redesign-two", milestonePlanTwo)
		publish()
		pulls := wantSidePulls(t, run, 1)
		secondHead := pushedHead(t, run)
		if pulls[0].Number != first.Number || pulls[0].State != "open" || pulls[0].HeadSHA != secondHead || secondHead == firstHead {
			t.Errorf("Side Pull Requests %+v after the second publish, want #%d still open at a new head %s", pulls, first.Number, secondHead)
		}
		client, token := developerClient(t, run)
		if behind, err := client.CommitsBehind(t.Context(), token, scenario.Owner, scenario.Repository, firstHead, secondHead); err != nil || behind != 0 {
			t.Errorf("the second head lacks %d commits of the first (err %v), want a commit added on top", behind, err)
		}
		wantPublishedFile(t, run, "P2", secondHead, milestonePlanTwo)
		wantCommitMessage(t, run, secondHead, publishedMessage(2))

		run.ClosePullRequest(maintainer, first.Number)
		run.Step()
		settle(run)
		replan("redesign-three", milestonePlanThree)
		publish()
		pulls = wantSidePulls(t, run, 2)
		second := pulls[1]
		if second.State != "open" || second.HeadSHA != pushedHead(t, run) {
			t.Errorf("Side Pull Request %+v after the closed one, want a new one open at the pushed head", second)
		}
		wantPublishedFile(t, run, "P3", second.HeadSHA, milestonePlanThree)

		run.MergePullRequest(maintainer, second.Number)
		run.Step()
		settle(run)
		replan("redesign-four", milestonePlanFour)
		publish()
		pulls = wantSidePulls(t, run, 3)
		third := pulls[2]
		if third.State != "open" || third.HeadSHA != pushedHead(t, run) {
			t.Errorf("Side Pull Request %+v after the merged one, want a new one open at the pushed head", third)
		}
		wantPublishedFile(t, run, "P4", third.HeadSHA, milestonePlanFour)

		wantNeverForced(t, run)
		wantLinkedOnIssue(t, run, first.Number, second.Number, third.Number)
		wantPublishedWithoutTurn(t, wantActive(t, run, read), "published", "published", "published", "published")
	})
}

// publish-without-merge-leaves-pr-open (M7-Q54, section 3.9): without
// merge, the Stage ends with published once the Side Pull Request is open,
// although the required check ci never reports: it merges nothing, keeps
// the branch, and plan.published wakes the Dispatcher at once. A human
// merges the Side Pull Request later.
func TestPublishWithoutMergeLeavesPrOpen(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(""), milestonePlanOne)
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)

		side := wantSidePulls(t, run, 1)[0]
		head := pushedHead(t, run)
		if side.State != "open" || side.Merged || side.HeadSHA != head {
			t.Errorf("Side Pull Request %+v, want it open at the pushed head %s", side, head)
		}
		if got := sideMerges(run, side.Number); len(got) != 0 {
			t.Errorf("merge calls = %+v, want none: a human merges", got)
		}
		if kept, _ := run.GitHub().Branch(sideBranch); kept != head {
			t.Errorf("branch %s = %q, want it kept at the pushed head %s", sideBranch, kept, head)
		}
		wantPublishedFile(t, run, "the pushed head", head, milestonePlanOne)
		wantLinkedOnIssue(t, run, side.Number)
		wantOnlyMergedIntoMain(t, run, 0)

		attempt := wantActive(t, run, read)
		wantPublishedWithoutTurn(t, attempt, "published")
		if dispatch := activationsOf(attempt, "dispatch"); len(dispatch) != 1 || dispatch[0].Trigger != "plan.published" {
			t.Errorf("dispatch activations = %+v, want one that plan.published started", dispatch)
		}
		wantIssueAdmissions(t, run, "planning PLANNER #1", "dispatch DISPATCHER #1")
	})
}

// publish-missing-plan-hands-off (M7-Q43, Q54; section 3.9): a Work Item
// with no plan of its own publishes document: plan, and one that no
// Dispatcher started, so it pins nothing, publishes document: pinned_plan.
// Either Stage hands the Work Item off with the cause, on its activation,
// and writes nothing: no branch, no commit, and no Pull Request.
func TestPublishMissingPlanHandsOff(t *testing.T) {
	t.Parallel()
	for _, document := range []string{"plan", "pinned_plan"} {
		t.Run(document, func(t *testing.T) {
			definition := `version: 1
stages:
  dispatch:
    profile: dispatcher
    instructions: Start the Work Items that can start now.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      dispatched:
        kind: done
` + publishDefinition(document, withMerge)
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := readableRun(t, target, s7Files(definition))
				run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
				run.AddLabel(maintainer, issue, milestoneLabel)
				run.Step()
				wantBound(t, run)
				settle(run)
				wantActive(t, run, read)
				publishCommand(run, maintainer)

				item := mustRead(t, read)
				if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptHumanHandoff || item.Attempts[0].Handoff == nil || item.Attempts[0].Handoff.Cause == "" {
					t.Fatalf("Attempts = %s, want one in HUMAN_HANDOFF with a cause; Omnigrex reported %q", described(item.Attempts), omnigrexCommentBodies(t, run))
				}
				attempt := item.Attempts[0]
				publish := activationsOf(attempt, publishStage)
				if len(publish) != 1 || attempt.Handoff.Activation != publish[0].ID {
					t.Errorf("Handoff %+v, %s activations %+v: want the one publish activation handed off", attempt.Handoff, publishStage, publish)
				}
				if pulls := run.GitHub().Projection().PullRequests; len(pulls) != 0 {
					t.Errorf("Pull Requests = %+v, want none", pulls)
				}
				if _, found := run.GitHub().Branch(sideBranch); found {
					t.Errorf("branch %s exists, want nothing written", sideBranch)
				}
				for _, mutation := range run.GitHub().Mutations() {
					if mutation.Method == "PUSH" && omnigrexApp.MatchString(mutation.Actor) {
						t.Errorf("push %+v, want nothing written", mutation)
					}
				}
			})
		})
	}
}

// ownRevisionEntries returns, by revision name such as P1, the entries of
// the own revisions of the get_plan index in text.
func ownRevisionEntries(t *testing.T, label, text string) map[string]string {
	t.Helper()
	var index struct {
		Own []json.RawMessage `json:"own_revisions"`
	}
	start := strings.Index(text, "{")
	if start < 0 || json.NewDecoder(strings.NewReader(text[start:])).Decode(&index) != nil {
		t.Fatalf("%s: the get_plan answer is no index with own_revisions:\n%s", label, text)
	}
	entries := map[string]string{}
	for _, raw := range index.Own {
		var entry struct {
			Revision string `json:"revision"`
		}
		if err := json.Unmarshal(raw, &entry); err != nil {
			t.Fatalf("%s: own revision entry %s: %v", label, raw, err)
		}
		entries[entry.Revision] = string(raw)
	}
	return entries
}

var (
	// unpublishedMark marks an own revision that no repository_publish
	// Stage published.
	unpublishedMark = regexp.MustCompile(`(?i)unpublished|not[ _-]published|"published"\s*:\s*false`)
	// publishedMark marks an own revision that a repository_publish Stage
	// published, unless unpublishedMark matches too.
	publishedMark = regexp.MustCompile(`(?i)published`)
)

// wantPublishMarks checks that the get_plan index in text marks each own
// revision of published as published and each of unpublished as
// unpublished, and lists no other (M7-Q68, section 3.8).
func wantPublishMarks(t *testing.T, label, text string, published, unpublished []string) {
	t.Helper()
	entries := ownRevisionEntries(t, label, text)
	if len(entries) != len(published)+len(unpublished) {
		t.Errorf("%s: own revisions %q, want %q published and %q unpublished", label, entries, published, unpublished)
	}
	for _, revision := range published {
		entry, found := entries[revision]
		if !found || !publishedMark.MatchString(entry) || unpublishedMark.MatchString(entry) {
			t.Errorf("%s: own revision %s = %q, want it marked published", label, revision, entry)
		}
	}
	for _, revision := range unpublished {
		if entry, found := entries[revision]; !found || !unpublishedMark.MatchString(entry) {
			t.Errorf("%s: own revision %s = %q, want it marked unpublished", label, revision, entry)
		}
	}
}

// unpublished-redesign-is-not-pinned (M7-Q68, Q34, Q42; section 3.8): the
// milestone plans P1 and publishes it, then redesigns P2 without publishing
// it. A slice it starts now pins P1, its current plan, not P2. Once P2 is
// published, the next slice pins P2, and the first slice still pins P1.
func TestUnpublishedRedesignIsNotPinned(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, _ := s7Run(t, target, s7Milestone(""), rootPlanOne)
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)

		advanceDefaultBranch(run, maintainer, "redesign")
		run.Script(planner, planned(rootPlanTwo))
		omnigrexCommand(run, maintainer, workItem, "replan")

		advanceDefaultBranch(run, maintainer, "first-slice")
		run.Script(dispatcher, createWorkItem("S1", "slice", "S1: The greeting", "Write the greeting file."), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(slicePlanner, getPlan(nil), getPlan(map[string]any{"level": 1}), planned(slicePlanOne))
		omnigrexCommand(run, maintainer, workItem, "dispatch")
		first := createdNumber(t, run, "S1: The greeting")

		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)

		run.Script(dispatcher, createWorkItem("S2", "slice", "S2: The link", "Link the greeting file."), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(slicePlanner, getPlan(nil), getPlan(map[string]any{"level": 1}), planned(slicePlanTwo))
		omnigrexCommand(run, maintainer, workItem, "dispatch")
		second := createdNumber(t, run, "S2: The link")

		run.Script(sliceDispatcher, getPlan(nil), getPlan(map[string]any{"level": 1}), scriptedagent.Finish("dispatched", dispatchedSum))
		omnigrexCommand(run, maintainer, first, "dispatch")

		roots := wantCheckouts(t, run, planner, 2)
		rootOne, rootTwo := roots[0], roots[1]
		sliceCommits := wantCheckouts(t, run, slicePlanner, 2)
		wantDistinctCommits(t, rootOne, rootTwo, sliceCommits[0])

		calls := wantPlanCalls(t, run, slicePlanner, 4)
		wantPlanIndex(t, "S1's index at its start", calls[0], nil, []planEntry{{workItem, 1, rootOne}})
		wantNotListed(t, "S1's index at its start", calls[0], rootTwo)
		wantPlanText(t, "S1's level 1 at its start", calls[1], rootPlanOne, rootPlanTwo)

		wantPlanIndex(t, "S2's index", calls[2], nil, []planEntry{{workItem, 2, rootTwo}})
		wantNotListed(t, "S2's index", calls[2], rootOne)
		wantPlanText(t, "S2's level 1", calls[3], rootPlanTwo, rootPlanOne)

		later := wantPlanCalls(t, run, sliceDispatcher, 2)
		wantPlanIndex(t, "S1's index after P2 was published", later[0], []planEntry{{first, 1, sliceCommits[0]}}, []planEntry{{workItem, 1, rootOne}})
		wantNotListed(t, "S1's index after P2 was published", later[0], rootTwo)
		wantPlanText(t, "S1's level 1 after P2 was published", later[1], rootPlanOne, rootPlanTwo)
		if second == first {
			t.Errorf("S2 is #%d like S1, want two Started Work Items", second)
		}
	})
}

// get-plan-defaults-to-published-revision (M7-Q68; section 3.8): the
// milestone plans P1, publishes it, and redesigns P2 without publishing
// it. get_plan without arguments marks P1 published and P2 unpublished and
// returns the text of P1, the current plan. Once P2 is published, it marks
// both published and returns P2. A Work Item that never published returns
// its latest revision, with every revision marked unpublished.
func TestGetPlanDefaultsToPublishedRevision(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		t.Run("published", func(t *testing.T) {
			run, maintainer, _ := s7Run(t, target, s7Milestone(""), rootPlanOne)
			run.Script(dispatcher, getPlan(nil), scriptedagent.Finish("dispatched", dispatchedSum))
			publishCommand(run, maintainer)

			advanceDefaultBranch(run, maintainer, "redesign")
			run.Script(planner, planned(rootPlanTwo))
			omnigrexCommand(run, maintainer, workItem, "replan")

			run.Script(dispatcher, getPlan(nil), scriptedagent.Finish("dispatched", dispatchedSum))
			omnigrexCommand(run, maintainer, workItem, "dispatch")

			run.Script(dispatcher, getPlan(nil), scriptedagent.Finish("dispatched", dispatchedSum))
			publishCommand(run, maintainer)

			roots := wantCheckouts(t, run, planner, 2)
			wantDistinctCommits(t, roots[0], roots[1])
			own := []planEntry{{workItem, 2, roots[1]}, {workItem, 1, roots[0]}}

			calls := wantPlanCalls(t, run, dispatcher, 3)
			wantPublishMarks(t, "after P1 was published", calls[0], []string{"P1"}, nil)
			wantPlanText(t, "after P1 was published", calls[0], rootPlanOne)

			wantPlanIndex(t, "after the unpublished redesign", calls[1], own, nil)
			wantPublishMarks(t, "after the unpublished redesign", calls[1], []string{"P1"}, []string{"P2"})
			wantPlanText(t, "after the unpublished redesign", calls[1], rootPlanOne, rootPlanTwo)

			wantPublishMarks(t, "after P2 was published", calls[2], []string{"P1", "P2"}, nil)
			wantPlanText(t, "after P2 was published", calls[2], rootPlanTwo, rootPlanOne)
		})
		t.Run("never published", func(t *testing.T) {
			run, maintainer, _ := s7Run(t, target, s7Milestone(""), rootPlanOne)
			advanceDefaultBranch(run, maintainer, "redesign")
			run.Script(planner, planned(rootPlanTwo))
			omnigrexCommand(run, maintainer, workItem, "replan")

			run.Script(dispatcher, getPlan(nil), scriptedagent.Finish("dispatched", dispatchedSum))
			omnigrexCommand(run, maintainer, workItem, "dispatch")

			calls := wantPlanCalls(t, run, dispatcher, 1)
			wantPublishMarks(t, "never published", calls[0], nil, []string{"P1", "P2"})
			wantPlanText(t, "never published", calls[0], rootPlanTwo, rootPlanOne)
		})
	})
}
