// Package baseline defines the phase-two baseline scenarios (plan sections
// 6.3, 6.4, and 8) once, in target-neutral form. It is test support and never
// imported by production code.
//
// F0b records every scenario on the legacy coordinator as a golden
// transcript; later slices replay the same definitions on the configurable
// coordinator and compare with those goldens and the reviewed divergence
// map. A scenario says only what humans, CI, and scripted agents do: human
// actions and CI results in the fake GitHub, clock advances, and the intents
// of each scripted Turn. Everything a coordinator needs besides that comes
// from its Setup: the repository files that configure it and the labels a
// human uses to start and to resume work.
//
// The scripted Agent Profiles are Developer and Reviewer. Each scenario
// scripts their Turns with the portable intent vocabulary and ends a Turn
// with Finish and one of these outcomes, which every target binds to its own
// tools:
//
//   - OutcomePublished: the Developer hands its Change Proposal to review.
//   - OutcomeApproved and OutcomeChangesRequested: the Reviewer's native
//     review verdict on the current head, with the summary as review body.
//   - OutcomeNeedsInput: the agent asks the summary as one clarification
//     question on the Issue and waits for an answer.
//   - OutcomeBlocked: the agent stops with the summary as the reason a human
//     must resolve.
//
// CI is one check run named CheckName on the Change Proposal head. Scenarios
// report its results and then advance the clock by CIPollInterval, because
// CI is polled, never driven by check webhooks; a CI wait ends at
// CIDeadline.
package baseline

import (
	"context"
	"encoding/json"
	"maps"
	"time"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// The scripted Agent Profiles.
const (
	Developer = "developer"
	Reviewer  = "reviewer"
)

// The outcomes a scripted Turn finishes with.
const (
	OutcomePublished        = "published"
	OutcomeApproved         = "approved"
	OutcomeChangesRequested = "changes_requested"
	OutcomeNeedsInput       = "needs_input"
	OutcomeBlocked          = "blocked"
)

const (
	// Maintainer is the login of the human with write permission who opens,
	// starts, answers, resumes, pushes to, and closes the Work Item.
	Maintainer = "alice"
	// CheckName is the one CI check run of the repository.
	CheckName = "ci"
	// CIPollInterval is the longest time between two CI observations of a
	// waiting coordinator.
	CIPollInterval = time.Minute
	// CIDeadline is how long a coordinator waits for complete CI results.
	CIDeadline = time.Hour
	// Question is the clarification question a Developer asks, and Answer
	// the maintainer's answer command to its first round, R1.
	Question = "Should the greeting be in English or in Polish?"
	Answer   = "/omnigrex answer R1\nUse English."
)

const (
	issueTitle    = "Add a greeting"
	issueBody     = "Add a file with a friendly greeting for new contributors."
	proposalTitle = "Add a greeting"
	proposalBody  = "Adds the greeting requested in the Issue."
)

// Setup is what a coordinator contributes to the baseline scenarios.
type Setup struct {
	// Files are the repository files of the initial default-branch commit
	// that configure the coordinator, such as Agent Profiles, review
	// scheduling, and Workflow Definitions.
	Files map[string]string
	// StartLabel is the label a write-permission human adds to an Issue to
	// start work on it.
	StartLabel string
	// ResumeLabel is the label a write-permission human adds to an Issue to
	// resume work after a Human Handoff.
	ResumeLabel string
}

// Names are the baseline scenarios in the order Scenarios returns them.
var Names = []string{
	"activation-to-pr",
	"duplicate-binding-delivery",
	"review-approve",
	"changes-requested-loop",
	"review-limit-exhausted-handoff",
	"ci-pass-then-review",
	"ci-fail-repair-limit",
	"ci-timeout",
	"stale-review-on-push",
	"handoff-and-resume",
	"clarification-round-trip",
	"non-user-comment-not-an-answer",
	"closure-mid-activity",
	"blocked-outcome-handoff",
	"infra-retry-limit",
}

// Scenarios returns every baseline scenario on setup, in Names order.
func Scenarios(setup Setup) []scenario.Scenario {
	plays := map[string]func(*scenario.Run, Setup){
		"activation-to-pr":               activationToPR,
		"duplicate-binding-delivery":     duplicateBindingDelivery,
		"review-approve":                 reviewApprove,
		"changes-requested-loop":         changesRequestedLoop,
		"review-limit-exhausted-handoff": reviewLimitExhaustedHandoff,
		"ci-pass-then-review":            ciPassThenReview,
		"ci-fail-repair-limit":           ciFailRepairLimit,
		"ci-timeout":                     ciTimeout,
		"stale-review-on-push":           staleReviewOnPush,
		"handoff-and-resume":             handoffAndResume,
		"clarification-round-trip":       clarificationRoundTrip,
		"non-user-comment-not-an-answer": nonUserCommentNotAnAnswer,
		"closure-mid-activity":           closureMidActivity,
		"blocked-outcome-handoff":        blockedOutcomeHandoff,
		"infra-retry-limit":              infraRetryLimit,
	}
	scenarios := make([]scenario.Scenario, 0, len(Names))
	for _, name := range Names {
		play := plays[name]
		files := map[string]string{"README.md": "# widgets\n"}
		maps.Copy(files, setup.Files)
		scenarios = append(scenarios, scenario.Scenario{Name: name, Files: files, Play: func(run *scenario.Run) { play(run, setup) }})
	}
	return scenarios
}

// activationToPR: a maintainer opens an Issue and starts work; the Developer
// opens a Change Proposal and hands it to review. CI never reports, so the
// scenario ends with review waiting for CI.
func activationToPR(run *scenario.Run, setup Setup) {
	maintainer, issue := openIssue(run)
	scriptProposal(run)
	run.AddLabel(maintainer, issue, setup.StartLabel)
	run.Step()
}

// duplicateBindingDelivery is activationToPR with the start label's webhook
// delivered three times: once more before the original reaches the target,
// and again after the target has processed it. Duplicates add nothing.
func duplicateBindingDelivery(run *scenario.Run, setup Setup) {
	maintainer, issue := openIssue(run)
	scriptProposal(run)
	run.AddLabel(maintainer, issue, setup.StartLabel)
	delivery := labeledDelivery(run, setup.StartLabel)
	run.Redeliver(delivery)
	run.Step()
	run.Redeliver(delivery)
	run.Step()
}

// reviewApprove: the Developer opens a Change Proposal, CI passes, and the
// Reviewer approves its head.
func reviewApprove(run *scenario.Run, setup Setup) {
	maintainer, issue := openIssue(run)
	scriptProposal(run)
	scriptReview(run, OutcomeApproved, "The greeting matches the Issue.")
	run.AddLabel(maintainer, issue, setup.StartLabel)
	run.Step()
	reportCI(run, "success")
}

// changesRequestedLoop: the Reviewer requests changes once, the Developer
// publishes a fix to the same Change Proposal, CI passes again, and the
// Reviewer approves the new head.
func changesRequestedLoop(run *scenario.Run, setup Setup) {
	maintainer, issue := openIssue(run)
	scriptProposal(run)
	scriptReview(run, OutcomeChangesRequested, "Name the greeting file greeting.txt.")
	scriptFix(run, "Renamed the greeting file to greeting.txt.")
	scriptReview(run, OutcomeApproved, "The rename is done.")
	run.AddLabel(maintainer, issue, setup.StartLabel)
	run.Step()
	reportCI(run, "success")
	reportCI(run, "success")
}

// reviewLimitExhaustedHandoff: the Reviewer requests changes three times;
// after the third request the review limit hands the Work Item to a human
// instead of starting a third fix.
func reviewLimitExhaustedHandoff(run *scenario.Run, setup Setup) {
	maintainer, issue := openIssue(run)
	scriptProposal(run)
	for round := 1; round <= 3; round++ {
		scriptReview(run, OutcomeChangesRequested, "The greeting is still not friendly enough.")
	}
	scriptFix(run, "Made the greeting friendlier.")
	scriptFix(run, "Made the greeting friendlier again.")
	run.AddLabel(maintainer, issue, setup.StartLabel)
	run.Step()
	for round := 1; round <= 3; round++ {
		reportCI(run, "success")
	}
}

// ciPassThenReview: review waits while CI is in progress and starts only
// once CI has passed on the Change Proposal head; the Reviewer approves.
func ciPassThenReview(run *scenario.Run, setup Setup) {
	maintainer, issue := openIssue(run)
	scriptProposal(run)
	scriptReview(run, OutcomeApproved, "The greeting matches the Issue and CI passed.")
	run.AddLabel(maintainer, issue, setup.StartLabel)
	run.Step()
	run.SetCheckRun(changeProposalHead(run), CheckName, "in_progress", "")
	run.AdvanceClock(CIPollInterval)
	run.Step()
	reportCI(run, "success")
}

// ciFailRepairLimit: CI fails on every head. The Developer repairs the
// Change Proposal three times; the fourth failure hands the Work Item to a
// human instead of starting a fourth repair, and no review ever starts.
func ciFailRepairLimit(run *scenario.Run, setup Setup) {
	maintainer, issue := openIssue(run)
	scriptProposal(run)
	for repair := 1; repair <= 3; repair++ {
		scriptFix(run, "Fixed the failing check.")
	}
	run.AddLabel(maintainer, issue, setup.StartLabel)
	run.Step()
	for failure := 1; failure <= 4; failure++ {
		reportCI(run, "failure")
	}
}

// ciTimeout: CI starts but never completes; once the CI deadline passes the
// Work Item is handed to a human without a review.
func ciTimeout(run *scenario.Run, setup Setup) {
	maintainer, issue := openIssue(run)
	scriptProposal(run)
	run.AddLabel(maintainer, issue, setup.StartLabel)
	run.Step()
	run.SetCheckRun(changeProposalHead(run), CheckName, "in_progress", "")
	run.AdvanceClock(CIDeadline + CIPollInterval)
	run.Step()
}

// staleReviewOnPush: the Reviewer approves the head, then the maintainer
// pushes a commit to the Change Proposal branch. The approval no longer
// covers the head, so review runs again once CI passes on the new head, and
// the Reviewer approves the new head.
func staleReviewOnPush(run *scenario.Run, setup Setup) {
	maintainer, issue := openIssue(run)
	scriptProposal(run)
	scriptReview(run, OutcomeApproved, "The greeting matches the Issue.")
	scriptReview(run, OutcomeApproved, "The maintainer's change keeps the greeting correct.")
	run.AddLabel(maintainer, issue, setup.StartLabel)
	run.Step()
	reportCI(run, "success")
	run.PushBranch(maintainer, changeProposalBranch(run), map[string]string{"greeting.txt": "Hello, and welcome!\n"})
	run.Step()
	reportCI(run, "success")
}

// handoffAndResume: the Developer opens a Change Proposal and then reports
// itself blocked, handing the Work Item to a human. The maintainer answers
// with an ordinary comment, which resumes nothing, and then resumes work;
// the Developer continues on the same Change Proposal and hands it to
// review.
func handoffAndResume(run *scenario.Run, setup Setup) {
	maintainer, issue := openIssue(run)
	run.Script(Developer,
		scriptedagent.OpenChangeProposal(proposalTitle, proposalBody),
		scriptedagent.Finish(OutcomeBlocked, "The Issue does not say which language the greeting uses."),
	)
	scriptFix(run, "Wrote the greeting in English, as the maintainer decided.")
	run.AddLabel(maintainer, issue, setup.StartLabel)
	run.Step()
	run.Comment(maintainer, issue, "Use English for the greeting.")
	run.Step()
	run.AddLabel(maintainer, issue, setup.ResumeLabel)
	run.Step()
}

// clarificationRoundTrip: the Developer asks the maintainer a question and
// waits; the maintainer answers it; the Developer continues in a new Turn,
// assesses the answer, opens a Change Proposal, and hands it to review.
func clarificationRoundTrip(run *scenario.Run, setup Setup) {
	maintainer, issue := openIssue(run)
	run.Script(Developer, scriptedagent.Finish(OutcomeNeedsInput, Question))
	run.Script(Developer,
		scriptedagent.AssessInput("The maintainer chose English."),
		scriptedagent.OpenChangeProposal(proposalTitle, proposalBody),
		scriptedagent.Finish(OutcomePublished, "Added the English greeting."),
	)
	run.AddLabel(maintainer, issue, setup.StartLabel)
	run.Step()
	run.Comment(maintainer, issue, Answer)
	run.Step()
}

// nonUserCommentNotAnAnswer: the Developer asks a question; the bot of a
// third-party App, which is neither a human nor an Omnigrex App, posts the
// answer command. A comment whose author is not a User is no answer, so the
// Developer keeps waiting and no Turn starts. The author is deliberately no
// Omnigrex App, so the scenario tells "the author is not a User" apart from
// "Omnigrex ignores the events it caused".
func nonUserCommentNotAnAnswer(run *scenario.Run, setup Setup) {
	maintainer, issue := openIssue(run)
	run.Script(Developer, scriptedagent.Finish(OutcomeNeedsInput, Question))
	run.AddLabel(maintainer, issue, setup.StartLabel)
	run.Step()
	run.BotComment(scenario.ThirdPartyApp, issue, Answer)
	run.Step()
}

// closureMidActivity: the maintainer closes the Issue while the Developer's
// Turn is live, after it opened a Change Proposal and before it hands it to
// review. The hook closes the Issue and then lets the target handle the
// closure while the Turn stays live, as a production coordinator does
// concurrently with the Turn: StepOthers delivers the closure webhook and
// runs every target worker except the one running the Turn. The scripted
// Finish after the hook therefore meets a coordinator that has already
// stopped the work: either its Runtime Process is gone and the prompt ends,
// or its tools refuse the hand-off. Work on the Work Item stops: no review
// starts.
func closureMidActivity(run *scenario.Run, setup Setup) {
	maintainer, issue := openIssue(run)
	run.Script(Developer,
		scriptedagent.OpenChangeProposal(proposalTitle, proposalBody),
		scriptedagent.Hook(func(ctx context.Context) error {
			if err := run.GitHub().CloseIssue(maintainer, issue); err != nil {
				return err
			}
			return run.StepOthers(ctx)
		}),
		scriptedagent.Finish(OutcomePublished, "Added the greeting."),
	)
	run.AddLabel(maintainer, issue, setup.StartLabel)
	run.Step()
}

// blockedOutcomeHandoff: the Developer reports itself blocked before
// changing anything, which hands the Work Item to a human.
func blockedOutcomeHandoff(run *scenario.Run, setup Setup) {
	maintainer, issue := openIssue(run)
	run.Script(Developer, scriptedagent.Finish(OutcomeBlocked, "The Issue does not say which greeting to add."))
	run.AddLabel(maintainer, issue, setup.StartLabel)
	run.Step()
}

// infraRetryLimit: the Developer's Runtime Process crashes, the retry
// crashes too, and the infrastructure retry limit hands the Work Item to a
// human.
func infraRetryLimit(run *scenario.Run, setup Setup) {
	maintainer, issue := openIssue(run)
	run.Script(Developer, scriptedagent.Crash())
	run.Script(Developer, scriptedagent.Crash())
	run.AddLabel(maintainer, issue, setup.StartLabel)
	run.Step()
}

// openIssue adds the maintainer and opens the Work Item Issue as them.
func openIssue(run *scenario.Run) (fakegithub.User, int) {
	maintainer := run.User(Maintainer, fakegithub.Write)
	return maintainer, run.OpenIssue(maintainer, issueTitle, issueBody)
}

// scriptProposal scripts a Developer Turn that opens the Change Proposal and
// hands it to review.
func scriptProposal(run *scenario.Run) {
	run.Script(Developer,
		scriptedagent.OpenChangeProposal(proposalTitle, proposalBody),
		scriptedagent.Finish(OutcomePublished, "Added the greeting."),
	)
}

// scriptFix scripts a Developer Turn that publishes a fix to the Change
// Proposal and hands it to review again.
func scriptFix(run *scenario.Run, summary string) {
	run.Script(Developer, scriptedagent.PublishChanges(summary), scriptedagent.Finish(OutcomePublished, summary))
}

// scriptReview scripts a Reviewer Turn with a verdict.
func scriptReview(run *scenario.Run, outcome, summary string) {
	run.Script(Reviewer, scriptedagent.Finish(outcome, summary))
}

// reportCI completes the check run on the Change Proposal head with
// conclusion, lets the next CI observation happen, and steps.
func reportCI(run *scenario.Run, conclusion string) {
	run.SetCheckRun(changeProposalHead(run), CheckName, "completed", conclusion)
	run.AdvanceClock(CIPollInterval)
	run.Step()
}

// changeProposalHead is the head commit of the open Change Proposal, or ""
// when there is none, which the fake rejects as an unknown commit.
func changeProposalHead(run *scenario.Run) string {
	for _, pull := range run.GitHub().Projection().PullRequests {
		if pull.State == "open" {
			return pull.HeadSHA
		}
	}
	return ""
}

// changeProposalBranch is the head branch of the open Change Proposal.
func changeProposalBranch(run *scenario.Run) string {
	for _, pull := range run.GitHub().Projection().PullRequests {
		if pull.State == "open" {
			return pull.Head
		}
	}
	return ""
}

// labeledDelivery is the ID of the issues.labeled delivery that added label,
// or "" when there is none, which Redeliver rejects.
func labeledDelivery(run *scenario.Run, label string) string {
	for _, delivery := range run.GitHub().Deliveries() {
		if delivery.Event != "issues" || delivery.Action != "labeled" {
			continue
		}
		var payload struct {
			Label struct {
				Name string `json:"name"`
			} `json:"label"`
		}
		if json.Unmarshal(delivery.Payload, &payload) == nil && payload.Label.Name == label {
			return delivery.ID
		}
	}
	return ""
}

// Divergence is one reviewed difference class of the divergence map,
// testdata/baseline/DIVERGENCES.md of package scenario: a class of
// transcript lines in which a coordinator may differ from the legacy goldens.
// Its ID is the title of its map entry, whose heading is "## <n>. <ID>";
// the number only orders the entries. Normalize, when set, rewrites a
// transcript so that the lines of the class compare equal between
// coordinators; it is nil when the class needs no mechanical waiver, such as
// a difference no baseline transcript shows, or one that a scenario's Setup
// already absorbs. Goldens stay the raw transcripts: a parity check
// normalizes both the golden and the replayed transcript.
type Divergence struct {
	ID          string
	Description string
	Normalize   func(transcript []byte) []byte
}

// Divergences returns the divergence map as code, in the map's order, as a
// fresh slice on every call, so no caller can change the reviewed waivers.
// Every entry is declared here; the normalizers of the mechanical waivers
// are dropCommentEdits and dropLabelProvisioning:
//
//   - dropCommentEdits drops every edit of an Omnigrex comment, a PATCH of
//     /repos/{owner}/{repo}/issues/comments whose class is omnigrex, and
//     nothing else: an edit of a human's or another App's comment stays.
//   - dropLabelProvisioning drops every repository label creation, a POST
//     of /repos/{owner}/{repo}/labels, and nothing else.
//
// Each normalizer numbers the remaining mutations consecutively from 1 and
// leaves the other sections unchanged. A waiver whose normalizer rewrites no
// golden is dead and does not belong in the map: after F1 it could only
// rewrite the configurable coordinator's replay and hide real differences.
func Divergences() []Divergence {
	return []Divergence{
		{ID: "Binding label", Description: "A coordinator starts work with the start label of its Setup."},
		{ID: "Comment text", Description: "Transcripts compare comments by author, target, and marker class, never by text."},
		{ID: "`omnigrex:run` actor-check gap", Description: "Legacy accepts omnigrex:run from any actor; later coordinators require write permission."},
		{ID: "Stage names", Description: "Admissions name the Stages of the coordinator's Definition."},
		{ID: "`omnigrex:run` as both start and resume label", Description: "Legacy resumes with its start label."},
		{ID: "State labels on the Change Proposal", Description: "Legacy mirrors its Workflow state label on the Change Proposal."},
		{ID: "Wait labels and edited progress comments", Description: "Legacy presents CI and input waits with wait labels and edited progress comments.", Normalize: dropCommentEdits},
		{ID: "Assessing human input before handing off", Description: "Legacy Developers assess answers and resolve questions before their terminal tool."},
		{ID: "No separate CI Stage", Description: "Legacy waits for CI inside its review Stage."},
		{ID: "Change Proposal left open on closure", Description: "Legacy leaves the Change Proposal open when the Issue closes."},
		{ID: "Comment wording, count, and placement", Description: "Each coordinator decides which comments it posts and where."},
		{ID: "Repository label provisioning", Description: "Legacy creates its repository labels on first use.", Normalize: dropLabelProvisioning},
		{ID: "Infrastructure retry count", Description: "Legacy retries a crashed Runtime Process once."},
		{ID: "Review-loop budget", Description: "Legacy hands off on the third change request, after two fixes."},
		{ID: "Review as a fix Turn input", Description: "Legacy fix Turns do not reference the review that requested the changes."},
		{ID: "CI result as a Turn input", Description: "Legacy CI repair and review Turns do not reference the CI result."},
		{ID: "CI repair budget per Attempt", Description: "Legacy resets its CI repair count when CI passes after a repair."},
		{ID: "Change Proposal as a resumed Turn input", Description: "Legacy resumed Developer Turns reference the open Change Proposal."},
		{ID: "A person's request for changes", Description: "Legacy starts nothing for a person's review."},
	}
}

// Normalize applies the normalizer of every Divergence that has one, in
// Divergences order, to transcript.
func Normalize(transcript []byte) []byte {
	for _, divergence := range Divergences() {
		if divergence.Normalize != nil {
			transcript = divergence.Normalize(transcript)
		}
	}
	return transcript
}
