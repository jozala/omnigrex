package configurabletarget_test

// Phase-two V2 review fix round 1: the scenario tests of the correctness
// findings (T-C2, T-C3) and the integrity findings I1-I4, on every target.
// The red tests are written before their fix; the guards pin V2 behaviour
// that no test pinned yet and are green by design.

import (
	"context"
	"fmt"
	"net/http"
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
	// publishedComment is the github_comment of labelActions.
	publishedComment = "The Change Proposal is published."
)

// T-C2 (red): the label that presents COMPLETED is Omnigrex's own label of
// the Work Item. Since V12 the Definition declares it (states.completed)
// instead of the removed GitHub settings file (Q31). A Definition whose
// Stage status or label action also names it, in any case, is rejected
// when the Issue is bound, like an invalid Definition (Q7): the binding label
// is removed and the rejection reported, and no Attempt starts. The same
// Definition with a label of its own binds.
func TestReservedLabelsRejectTheBinding(t *testing.T) {
	t.Parallel()
	const completed = "states:\n  completed: {github_label: done:shipped}\n"
	withStatusLabel := func(label string) string {
		return withStates(strings.Replace(walkingSkeleton, "    profile: developer\n", "    profile: developer\n    status: {github_label: "+label+"}\n", 1), completed)
	}
	for name, content := range map[string]string{
		"a Stage status label":           withStatusLabel("done:shipped"),
		"a Stage status label in a case": withStatusLabel("Done:Shipped"),
		"an on_start label addition": withStates(strings.Replace(walkingSkeleton, "    profile: developer\n",
			"    profile: developer\n    on_start:\n      - github_label_add: done:shipped\n", 1), completed),
		"an outcome label removal": withStates(strings.Replace(walkingSkeleton, "        ends_attempt: true\n",
			"        ends_attempt: true\n        actions:\n          - github_label_remove: done:shipped\n", 1), completed),
	} {
		t.Run(name, func(t *testing.T) {
			if content == walkingSkeleton {
				t.Fatal("the fixture changes nothing")
			}
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, issue := v2Run(t, target, map[string]string{".omnigrex/workflows/x.yaml": content})
				// A script, so that a binding that is not rejected fails the
				// assertions below rather than the Run.
				scriptProposal(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				if admissions := run.Effects().Admissions; len(admissions) != 0 {
					t.Errorf("admissions = %+v, want none", admissions)
				}
				wantOmnigrexMutations(t, run, removal(bindingLabelX), report)
			})
		})
	}
	t.Run("a label of the repository's own", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, issue := v2Run(t, target, map[string]string{".omnigrex/workflows/x.yaml": withStatusLabel("done:building")})
			scriptProposal(run)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			wantIssue(t, run, []string{"done:shipped", bindingLabelX}, 0)
		})
	})
}

// developerClient returns the fake's API client with a Developer App token.
func developerClient(t *testing.T, run *scenario.Run) (*githubapi.APIClient, string) {
	t.Helper()
	client, err := githubapi.NewAPIClient(nil, run.GitHub().URL())
	if err != nil {
		t.Fatal(err)
	}
	app, found := run.GitHub().App(scenario.DeveloperApp)
	if !found {
		t.Fatalf("no App %s", scenario.DeveloperApp)
	}
	token, err := client.CreateInstallationToken(t.Context(), run.GitHub().AppJWT(scenario.DeveloperApp), app.InstallationID)
	if err != nil {
		t.Fatal(err)
	}
	return client, token.Token
}

// issueComments lists the Work Item Issue's comments through the REST API.
func issueComments(t *testing.T, run *scenario.Run) []githubapi.IssueComment {
	t.Helper()
	client, token := developerClient(t, run)
	comments, err := client.ListIssueComments(t.Context(), token, scenario.Owner, scenario.Repository, workItem)
	if err != nil {
		t.Fatal(err)
	}
	return comments
}

// developerComment returns the body of the one Developer App comment of the
// Issue that contains text.
func developerComment(t *testing.T, run *scenario.Run, text string) string {
	t.Helper()
	var bodies []string
	for _, comment := range issueComments(t, run) {
		if comment.User.Login == developerBot && strings.Contains(comment.Body, text) {
			bodies = append(bodies, comment.Body)
		}
	}
	if len(bodies) != 1 {
		t.Fatalf("Developer App comments with %q = %q, want one", text, bodies)
	}
	return bodies[0]
}

// ownCopy is copied, a comment of another run's Work Item, as the comment of
// run's Work Item is: its marker names that Work Item, whose random ID the
// marker of its Change Proposal, open by now, gives.
func ownCopy(client *githubapi.APIClient, token, copied string) (string, error) {
	pull, err := client.GetPullRequest(context.Background(), token, scenario.Owner, scenario.Repository, pullRequest)
	if err != nil {
		return "", err
	}
	markers, other := githubapi.ParseMarkers(pull.Body), githubapi.ParseMarkers(copied)
	if len(markers) != 1 || len(other) != 1 {
		return "", fmt.Errorf("the Change Proposal %q or the comment %q carries no single Omnigrex marker", pull.Body, copied)
	}
	return strings.ReplaceAll(copied, other[0].WorkflowID, markers[0].WorkflowID), nil
}

// copier posts a copy of an Omnigrex comment, marker included, as someone
// other than the Developer App. An App's copy is itself an Omnigrex App
// mutation, so logged is how omnigrexMutations renders it; a human's copy
// renders as nothing.
type copier struct {
	post   func(run *scenario.Run, maintainer fakegithub.User, issue int, body string) error
	logged []string
}

// copiers are the authors of a copy that must not suppress the Developer
// App's own comment.
var copiers = map[string]copier{
	"a human": {post: func(run *scenario.Run, maintainer fakegithub.User, issue int, body string) error {
		return run.GitHub().Comment(maintainer, issue, body)
	}},
	"the Reviewer App": {post: func(run *scenario.Run, _ fakegithub.User, issue int, body string) error {
		return run.GitHub().BotComment(scenario.ReviewerApp, issue, body)
	}, logged: []string{report}},
}

// T-C3 (red): a configured github_comment is posted once, recognised by the
// Omnigrex marker of its idempotency key, but only a comment that the
// Developer App authored carries Omnigrex's marker. A copy of the comment,
// marker included, that a human or another App posts before the action runs
// does not suppress it: the Developer App still posts it, once.
func TestOnlyTheDeveloperAppsCommentSuppressesAConfiguredComment(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		control, maintainer, issue := v2Run(t, target, workflowFile(labelActions))
		scriptProposal(control)
		control.AddLabel(maintainer, issue, bindingLabelX)
		control.Step()
		settle(control)
		copied := developerComment(t, control, publishedComment)
		if len(githubapi.ParseMarkers(copied)) != 1 {
			t.Fatalf("the configured comment %q carries no Omnigrex marker", copied)
		}

		for name, copier := range copiers {
			t.Run(name, func(t *testing.T) {
				run, maintainer, issue := v2Run(t, target, workflowFile(labelActions))
				client, token := developerClient(t, run)
				var own string
				var copyErr error
				scriptProposal(run, scriptedagent.Hook(func(context.Context) error {
					if own, copyErr = ownCopy(client, token, copied); copyErr == nil {
						copyErr = copier.post(run, maintainer, issue, own)
					}
					return copyErr
				}))
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				settle(run)
				if copyErr != nil {
					t.Fatalf("copy the comment: %v", copyErr)
				}
				if got := developerComment(t, run, publishedComment); got != own {
					t.Errorf("the Developer App's comment = %q, want %q", got, own)
				}
				// The copy, posted in the development Turn after it published,
				// then the Developer App's own effects and comment.
				want := []string{`POST /repos/acme/widgets/issues/1/labels labels="work:started"`, publication[0], publication[1]}
				want = append(want, copier.logged...)
				wantEffectSequence(t, run, append(want,
					`DELETE /repos/acme/widgets/issues/1/labels/work:started labels="work:started"`,
					`POST /repos/acme/widgets/issues/1/labels labels="work:published"`,
					report,
					`POST /repos/acme/widgets/issues/1/labels labels="work:announced"`,
				))
			})
		}
	})
}

// T-C3 (red), for V1's rejection report: a copy of the report, marker
// included, that someone other than the Developer App posts does not
// suppress the Developer App's own report of the rejected binding.
func TestOnlyTheDeveloperAppsCommentSuppressesTheBindingRejection(t *testing.T) {
	t.Parallel()
	invalid := workflowFile("version: 2\n")
	onTargets(t, func(t *testing.T, target newTarget) {
		control, maintainer, issue := v2Run(t, target, invalid)
		control.AddLabel(maintainer, issue, bindingLabelX)
		control.Step()
		copied := developerComment(t, control, "did not bind")
		if len(githubapi.ParseMarkers(copied)) != 1 {
			t.Fatalf("the rejection report %q carries no Omnigrex marker", copied)
		}

		for name, copier := range copiers {
			t.Run(name, func(t *testing.T) {
				run, maintainer, issue := v2Run(t, target, invalid)
				run.AddLabel(maintainer, issue, bindingLabelX)
				if err := copier.post(run, maintainer, issue, copied); err != nil {
					t.Fatalf("copy the report: %v", err)
				}
				run.Step()
				if got := developerComment(t, run, "did not bind"); got != copied {
					t.Errorf("the Developer App's report = %q, want %q", got, copied)
				}
				// The copy, then the Developer App's own removal and report.
				wantOmnigrexMutations(t, run, append(slices.Clone(copier.logged), removal(bindingLabelX), report)...)
			})
		}
	})
}

// effectOf returns the effect of the Work Item's queue with kind and value.
func effectOf(t *testing.T, item repository.WorkItem, kind, value string) (int, repository.Effect) {
	t.Helper()
	index := slices.IndexFunc(item.Effects, func(effect repository.Effect) bool { return effect.Kind == kind && effect.Value == value })
	if index < 0 {
		t.Fatalf("effects = %+v, want one %s %s", item.Effects, kind, value)
	}
	return index, item.Effects[index]
}

// I1 (guard, green by design): an always-failing action is tried exactly
// eight times, a minute after the first failure and twice as long after
// each further one, then it is FAILED with its tries, last error, and finish
// time recorded (Q14). Nothing after it ever runs: V3 ends the effects
// queued after it SKIPPED when the Work Item moves to Human Handoff
// (v3_test.go), and Omnigrex makes no further call for it.
func TestAnAlwaysFailingEffectFailsAfterItsBoundedTries(t *testing.T) {
	t.Parallel()
	const maxTries = 8
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(labelActions))
		hits := run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/labels", Body: "work:published", Status: http.StatusBadGateway, Times: -1,
		})
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		if admissions := run.Effects().Admissions; len(admissions) != 1 {
			t.Fatalf("admissions = %+v, want the development Stage's", admissions)
		}
		// The schedule of eight tries spans 1+2+...+64 = 127 minutes.
		for range 30 {
			if _, effect := effectOf(t, mustRead(t, read), "github_label_add", "work:published"); effect.State != repository.EffectPending {
				break
			}
			run.AdvanceClock(10 * time.Minute)
			run.Step()
		}
		item := mustRead(t, read)
		index, failed := effectOf(t, item, "github_label_add", "work:published")
		if failed.State != repository.EffectFailed || failed.Tries != maxTries || failed.LastError == "" || failed.FinishedAt.IsZero() {
			t.Errorf("the failing effect = %+v, want FAILED after %d tries with its last error and finish time", failed, maxTries)
		}
		if hits() != maxTries {
			t.Errorf("the failing action was called %d times, want %d", hits(), maxTries)
		}
		for _, later := range item.Effects[index+1:] {
			if later.State != repository.EffectSkipped || later.Tries != 0 {
				t.Errorf("effect %+v after the FAILED one, want it SKIPPED and never tried", later)
			}
		}
		settle(run)
		item = mustRead(t, read)
		mutations := len(run.Effects().Mutations)
		for range 48 {
			run.AdvanceClock(time.Hour)
			run.Step()
		}
		if hits() != maxTries || len(run.Effects().Mutations) != mutations {
			t.Errorf("after two more days the failing action was called %d times and GitHub has %d mutations, want %d and %d",
				hits(), len(run.Effects().Mutations), maxTries, mutations)
		}
		if again := mustRead(t, read); again.Revision != item.Revision {
			t.Errorf("the Work Item changed from revision %d to %d after its Human Handoff settled", item.Revision, again.Revision)
		}
	})
}

// I2 (guard, green by design): an emitted event whose activation is refused
// is recorded with its refusal (plan section 3.4). An event that would
// activate a Stage beyond its budget of 1 in the Attempt records
// BUDGET_EXHAUSTED, V3's replacement of STAGE_ALREADY_ACTIVATED, and the
// Attempt moves to Human Handoff (Q11). Validation refuses an event that
// an outcome completing the Attempt emits to a subscribed Stage since M7
// (M7-Q38), so its ATTEMPT_COMPLETED refusal, which a snapshot of an
// earlier Definition still meets, is covered by the coordinator's engine
// tests.
func TestRefusedActivationsAreRecordedOnTheirEvents(t *testing.T) {
	t.Parallel()
	selfLoop := strings.Replace(strings.Replace(walkingSkeleton,
		"      - omnigrex_event: workflow.started\n", "      - omnigrex_event: workflow.started\n      - omnigrex_event: work.again\n", 1),
		"        ends_attempt: true\n", "        actions:\n          - omnigrex_event: work.again\n", 1)
	for name, tc := range map[string]struct {
		definition string
		event      string
		refusal    repository.Refusal
		attempt    repository.AttemptState
	}{
		"a second activation of a Stage": {selfLoop, "work.again", repository.RefusalBudgetExhausted, repository.AttemptHumanHandoff},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.definition == walkingSkeleton {
				t.Fatal("the fixture changes nothing")
			}
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := readableRun(t, target, workflowFile(tc.definition))
				scriptProposal(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				settle(run)
				item := mustRead(t, read)
				if len(item.Events) != 1 {
					t.Fatalf("events = %+v, want the one refused event", item.Events)
				}
				development := item.Attempts[0].Activations[0]
				got := item.Events[0]
				if got.Name != tc.event || got.Refusal != tc.refusal || got.Activation != "" || got.Attempt != 1 ||
					got.SourceActivation != development.ID || got.SourceStage != "development" || got.Revision != development.OutcomeHead || got.ID == "" {
					t.Errorf("event = %+v, want %s from the development activation %s at its head %s, refused %s, activating nothing",
						got, tc.event, development.ID, development.OutcomeHead, tc.refusal)
				}
				if len(item.Attempts) != 1 || len(item.Attempts[0].Activations) != 1 || item.Attempts[0].State != tc.attempt {
					t.Errorf("Attempts = %+v, want one %s Attempt with the development activation only", item.Attempts, tc.attempt)
				}
				if admissions := run.Effects().Admissions; len(admissions) != 1 {
					t.Errorf("admissions = %+v, want the development Stage's only", admissions)
				}
				settle(run)
				if again := mustRead(t, read); again.Revision != item.Revision {
					t.Errorf("the Work Item changed from revision %d to %d at quiescence", item.Revision, again.Revision)
				}
			})
		})
	}
}

// onStartChain is a development Stage whose on_start hook emits
// development.started, which activates the review Stage with the Issue and
// that event while development is still active. The event carries no Change
// Proposal head, so the review Turn has no Change Proposal to review and
// ends without an outcome; this test is about when it runs.
const onStartChain = "version: 1\n" + formerDefaultStates + `stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    on_start:
      - omnigrex_event: development.started
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
  review:
    profile: reviewer
    instructions: Review the Change Proposal and approve it when it is right.
    inputs: [work_item, event]
    triggers:
      - omnigrex_event: development.started
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
`

// I3 (guard, green by design): an event that an on_start hook emits while
// its Stage is active activates the subscribed Stage as a PENDING
// activation, which starts only once the active one ended: at most one
// active activation per Work Item (Q15, Q19).
func TestAnOnStartEventQueuesItsStageBehindTheActiveOne(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(onStartChain))
		var duringDevelopment, duringReview repository.WorkItem
		var developmentErr, reviewErr error
		scriptProposal(run, scriptedagent.Hook(func(ctx context.Context) error {
			duringDevelopment, developmentErr = read(ctx)
			return developmentErr
		}))
		run.Script(baseline.Reviewer,
			scriptedagent.Hook(func(ctx context.Context) error {
				duringReview, reviewErr = read(ctx)
				return reviewErr
			}),
			scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		if developmentErr != nil || reviewErr != nil {
			t.Fatalf("read the Work Item during the Turns: %v, %v", developmentErr, reviewErr)
		}

		stages := func(item repository.WorkItem) []string {
			var states []string
			for _, attempt := range item.Attempts {
				for _, activation := range attempt.Activations {
					states = append(states, activation.Stage+"="+string(activation.State)+" by "+activation.Trigger+" outcome "+activation.Outcome)
				}
			}
			return states
		}
		if got, want := stages(duringDevelopment), []string{
			"development=ACTIVE by workflow.started outcome ", "review=PENDING by development.started outcome ",
		}; !slices.Equal(got, want) {
			t.Errorf("activations during development = %q, want %q", got, want)
		}
		if got, want := stages(duringReview), []string{
			"development=ENDED by workflow.started outcome published", "review=ACTIVE by development.started outcome ",
		}; !slices.Equal(got, want) {
			t.Errorf("activations during review = %q, want %q", got, want)
		}
		if events := duringDevelopment.Events; len(events) != 1 || events[0].Name != "development.started" || events[0].SourceStage != "development" ||
			len(duringDevelopment.Attempts) != 1 || len(duringDevelopment.Attempts[0].Activations) != 2 || events[0].Activation != duringDevelopment.Attempts[0].Activations[1].ID {
			t.Errorf("events during development = %+v, want development.started activating review", events)
		}
		want := []scenario.Admission{
			{Profile: baseline.Developer, Role: "DEVELOPER", Stage: "development", Inputs: []scenario.Input{scenario.IssueInput(workItem)}},
			{Profile: baseline.Reviewer, Role: "REVIEWER", Stage: "review", Inputs: []scenario.Input{
				scenario.IssueInput(workItem), scenario.EventInput("development.started", "development", ""),
			}},
		}
		if got := run.Effects().Admissions; !slices.EqualFunc(got, want, func(left, right scenario.Admission) bool {
			return left.Profile == right.Profile && left.Role == right.Role && left.Stage == right.Stage && slices.Equal(left.Inputs, right.Inputs)
		}) {
			t.Errorf("admissions = %+v, want %+v", got, want)
		}
	})
}

// I3 (guard, green by design): the on_start hook runs before the Turn is
// submitted (Q19), so an on_start action that fails for good stops the
// activation's Turn: it is never submitted.
func TestAFailingOnStartActionStopsTheTurn(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(labelActions))
		hits := run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/labels", Body: "work:started", Status: http.StatusBadGateway, Times: -1,
		})
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		for range 30 {
			run.AdvanceClock(10 * time.Minute)
			run.Step()
		}
		if admissions := run.Effects().Admissions; len(admissions) != 0 {
			t.Errorf("admissions = %+v, want none: the failed on_start hook stops the Turn", admissions)
		}
		if _, failed := effectOf(t, mustRead(t, read), "github_label_add", "work:started"); failed.State != repository.EffectFailed || hits() == 0 {
			t.Errorf("the on_start effect = %+v after %d calls, want FAILED", failed, hits())
		}
	})
}

// I4 (guard, green by design): the coordinator reads the review evidence of
// review_approved with the Reviewer App's credential (Q5): with every read
// of the Change Proposal and its reviews by the Developer App failing during
// the Reviewer's Turn, the approval is still declared and completes the
// Attempt.
func TestReviewEvidenceIsReadWithTheReviewerCredential(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(reviewWorkflow))
		scriptProposal(run)
		run.Script(baseline.Reviewer,
			scriptedagent.Hook(func(context.Context) error {
				for _, path := range []string{"/repos/acme/widgets/pulls/2", "/repos/acme/widgets/pulls/2/reviews"} {
					run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: path, Actor: developerBot, Status: http.StatusBadGateway, Times: -1})
				}
				return nil
			}),
			scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		wantCalls(t, run, append(slices.Clone(proposalCalls), reviewCalls...)...)
		wantIssue(t, run, []string{completedLabel, bindingLabelX}, 0)
	})
}
