package configurabletarget_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/ui"
)

// What the reviews of M9 slice U4 found.

// failingSaves fails each save of a Work Item with failure once it is set.
type failingSaves struct {
	repository.WorkItems
	failure error
}

func (items *failingSaves) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	if items.failure != nil {
		return repository.WorkItem{}, items.failure
	}
	return items.WorkItems.Save(ctx, item)
}

// The key of a write is text of the caller, so it stays out of the log, also when
// the write fails after the core made its operation of it.
func TestAFailedWriteIsLoggedWithoutItsKey(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	items := &failingSaves{WorkItems: repositories.WorkItems}
	repositories.WorkItems = items
	composed := &composition{repositories: repositories}
	run, maintainer, issue := composedRun(t, composed, actionFiles())
	run.Script(baseline.Developer, scriptedagent.Finish("looked", "Looked at the greeting."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	var log bytes.Buffer
	handler := ui.NewHandler(ui.Config{Coordinator: composed.coordinator(), Identity: proxied, Logger: slog.New(slog.NewTextHandler(&log, nil))})
	for _, items.failure = range []error{repository.ErrStale, errors.New("the store is away")} {
		for path, body := range map[string]string{
			actionsPath + "/polish":      `{}`,
			reviewsPath:                  `{"verdict": "approved"}`,
			workItemsPath + "/W-1/close": ``,
		} {
			log.Reset()
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://omnigrex.example"+path, strings.NewReader(body))
			for name, value := range annSigned {
				request.Header.Set(name, value)
			}
			request.Header.Set("Idempotency-Key", "ask-jan-kowalski")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusInternalServerError || !strings.Contains(log.String(), "a UI request failed") {
				t.Errorf("POST %s = %d %s with the log %q, want a failure of the store", path, response.Code, response.Body, &log)
			}
			if strings.Contains(log.String()+response.Body.String(), "kowalski") {
				t.Errorf("POST %s has the log %q and answers %s, want no key of the caller", path, &log, response.Body)
			}
		}
	}
}

// A person who leaves the page while Omnigrex waits for the Code Host makes no
// failure of it, neither in the log of the UI nor in that of the core. A write goes on
// without the person, so an outage that it meets then is a failure like any other.
func TestLeavingThePageIsNoFailureOfTheCodeHost(t *testing.T) {
	t.Parallel()
	log := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelWarn}))
	composed := &composition{configure: func(config *configurabletarget.Composition) { config.Core.Logger = logger }}
	run, maintainer, issue := composedRun(t, composed, actionFiles())
	run.Script(baseline.Developer, scriptedagent.Finish("looked", "Looked at the greeting."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	log.Reset()
	handler := ui.NewHandler(ui.Config{Coordinator: composed.coordinator(), Identity: proxied, Logger: logger})
	left, leave := context.WithCancel(t.Context())
	leave()
	back := run.GitHub().InjectOutage(fakegithub.Fault{Status: http.StatusServiceUnavailable})
	send := func(ctx context.Context, method, path, body string) {
		request := httptest.NewRequestWithContext(ctx, method, "https://omnigrex.example"+path, strings.NewReader(body))
		for name, value := range withKey(actingAnn, "key-1") {
			request.Header.Set(name, value)
		}
		handler.ServeHTTP(httptest.NewRecorder(), request)
	}
	for _, request := range [][3]string{{http.MethodGet, actionsPath, ""}, {http.MethodPost, reviewsPath, `{"verdict": "approved"}`}} {
		send(t.Context(), request[0], request[1], request[2])
		if !strings.Contains(log.String(), "Code Host") {
			t.Errorf("the log of %s %s during an outage is %q, want the failure", request[0], request[1], log)
		}
		log.Reset()
		send(left, request[0], request[1], request[2])
		if goesOn := request[0] == http.MethodPost; strings.Contains(log.String(), "Code Host") != goesOn || !goesOn && log.String() != "" {
			t.Errorf("the log of %s %s during an outage by a person who left is %q, want the failure: %t", request[0], request[1], log, goesOn)
		}
		log.Reset()
	}
	// The person may also leave during any read of the list, of which there are the most
	// for a new commit.
	back()
	send(left, http.MethodPost, reviewsPath, `{"verdict": "approved"}`)
	if log.String() != "" {
		t.Errorf("the log of a write by a person who left is %q, want nothing", log)
	}
	run.CommitDefaultBranch(maintainer, map[string]string{"README.md": "A new commit."})
	before := len(run.GitHub().Requests())
	send(t.Context(), http.MethodGet, actionsPath, "")
	reads := run.GitHub().Requests()[before:]
	for at := range reads {
		run.CommitDefaultBranch(maintainer, map[string]string{"README.md": fmt.Sprintf("The commit %d.", at)})
		leaving, leave := context.WithCancel(t.Context())
		beforeRead(run.GitHub(), reads, at, leave)
		send(leaving, http.MethodGet, actionsPath, "")
		if leaving.Err() == nil || log.String() != "" {
			t.Errorf("the log for a person who leaves during the read %d of %d (%v) is %q, want nothing", at+1, len(reads), leaving.Err(), log)
		}
		log.Reset()
	}
}

// Two people may have the same name. What the proxy calls the person tells them
// apart, so the API tells a person who repeats a write from another one, and shows
// no more of either than the name.
func TestTheAPITellsWhoseWriteWasRepeated(t *testing.T) {
	t.Parallel()
	movingScenario(t, "the-api-tells-whose-write-was-repeated", movingFiles(actionsWorkflow), func(t *testing.T, run *movingRun) {
		namesake := actor{maps.Clone(annSigned), actingAnn.author}
		namesake.signed["Remote-User"] = "anowak8"
		repeated := func(by actor) (told struct{ Repeated string }) {
			t.Helper()
			response := run.sends(workItemsPath+"/W-1/close", withKey(by, "close:0"), nil)
			if !run.wantAnswer(http.MethodPost, workItemsPath+"/W-1/close", response, http.StatusOK) {
				t.FailNow()
			}
			run.must(json.Unmarshal(response.Body.Bytes(), &told))
			return told
		}
		for _, step := range []struct {
			by   actor
			want string
		}{{actingAnn, ""}, {actingAnn, "by_you"}, {namesake, "by_somebody_else"}} {
			if told := repeated(step.by); told.Repeated != step.want {
				t.Errorf("the closing by %s is repeated %q, want %q", step.by.signed["Remote-User"], told.Repeated, step.want)
			}
		}
	})
}

// The name of an action comes from the caller, and the reason of its refusal has
// it, but no credential of the deployment.
func TestAReasonIsRedacted(t *testing.T) {
	t.Parallel()
	movingScenario(t, "a-reason-is-redacted", movingFiles(actionsWorkflow), func(t *testing.T, run *movingRun) {
		run.begins(scriptedagent.Finish("looked", "Looked at the greeting."))
		decided := run.writes(actingAnn, actionsPath+"/"+scenario.ProviderAPIKey, "key-1", map[string]string{})
		if decided.Accepted || !strings.Contains(decided.Reason, redacted) || strings.Contains(decided.Reason, scenario.ProviderAPIKey) {
			t.Errorf("an action with the name of a credential = %+v, want it refused with the name redacted", decided)
		}
	})
}

// So is what the list says of an action that is not possible, here because of a Stage
// with such a name, and what a 400 says is wrong, here in words of the store.
func TestTheListAndA400AreRedacted(t *testing.T) {
	t.Parallel()
	const secret = "hunter_two"
	repositories := repositorymemory.New()
	items := &failingSaves{WorkItems: repositories.WorkItems}
	repositories.WorkItems = items
	composed := &composition{repositories: repositories, configure: func(config *configurabletarget.Composition) {
		config.Core.Redact = func(text string) string { return strings.ReplaceAll(text, secret, redacted) }
	}}
	workflow := actedWorkflow + "  " + secret + `:
    profile: developer
    instructions: Check the Change Proposal.
    inputs: [change_proposal]
    triggers:
      - omnigrex_action: check
        description: Checks the Change Proposal.
    outcomes:
      responded:
        kind: done
`
	run, maintainer, issue := composedRun(t, composed, map[string]string{".omnigrex/workflows/x.yaml": workflow, ".omnigrex/team/planner.md": plannerProfile})
	run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Add the greeting", "Adds it."), scriptedagent.Finish("published", "Added."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	run.ClosePullRequest(maintainer, 2)
	run.Step()
	settle(run)
	items.failure = fmt.Errorf("the text %s is too long: %w", secret, repository.ErrInvalid)
	handler := ui.NewHandler(ui.Config{Coordinator: composed.coordinator(), Identity: proxied, Logger: slog.New(slog.DiscardHandler)})
	for _, tc := range []struct {
		method, path, want string
		status             int
	}{
		{http.MethodGet, actionsPath, "which the Stage `" + redacted + "` works on", http.StatusOK},
		{http.MethodPost, workItemsPath + "/W-1/close", "the text " + redacted + " is too long", http.StatusBadRequest},
	} {
		request := httptest.NewRequestWithContext(t.Context(), tc.method, "https://omnigrex.example"+tc.path, nil)
		for name, value := range withKey(actingAnn, "key-1") {
			request.Header.Set(name, value)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if body := response.Body.String(); response.Code != tc.status || !strings.Contains(body, tc.want) || strings.Contains(body, secret) {
			t.Errorf("%s %s = %d %s, want %d with %q", tc.method, tc.path, response.Code, body, tc.status, tc.want)
		}
	}
}

// A comment of a Review may begin on the other side of the diff than it ends, and a
// Review that cannot be recorded is refused with what is wrong with it.
func TestTheLinesOfAReviewComment(t *testing.T) {
	t.Parallel()
	movingScenario(t, "the-lines-of-a-review-comment", movingFiles(actionsWorkflow), func(t *testing.T, run *movingRun) {
		across := shownInlineComment{Path: "a.md", StartLine: 7, StartSide: "before", Line: 3, Side: "after", Text: "Say it once."}
		given := givenReview{Verdict: "commented", Comments: []shownInlineComment{across}}
		run.wantAccepted("the Review", run.writes(actingAnn, reviewsPath, "review-1", given), actingAnn)
		if reviews := run.entriesBy("review", actingAnn.author); len(reviews) != 1 || !slices.Equal(reviews[0].Review.Comments, given.Comments) {
			t.Errorf("the timeline has the Reviews\n%s\nwant one with the comment %+v", describedTimeline(reviews), across)
		}
		// Only the side is wrong: on one side of the diff these lines are fine.
		across.StartLine, across.StartSide = 2, "above"
		given.Comments = []shownInlineComment{{Path: "a.md", StartLine: 1, Line: 1, Side: "after", Text: "Fine."}, across}
		response := run.sends(reviewsPath, withKey(actingAnn, "review-2"), given)
		if want := "The request is no valid input: inline comment 2 is on lines or a side that a diff does not have."; response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), want) {
			t.Errorf("a Review of a side that there is not = %d %s, want 400 with %q", response.Code, response.Body, want)
		}
	})
}

// While the Definitions of the default branch are invalid, nothing can start. The
// core says so and why in place of the starts (UI-Q41), and the idle Attempt goes on
// with the actions of its own Definition.
func TestTheActionsTellThatTheDefinitionsAreInvalid(t *testing.T) {
	t.Parallel()
	movingScenario(t, "the-actions-tell-that-the-definitions-are-invalid", movingFiles(actionsWorkflow), func(t *testing.T, run *movingRun) {
		run.begins(scriptedagent.Finish("looked", "Looked at the greeting."))
		before := run.offered()
		run.CommitDefaultBranch(run.bob, map[string]string{".omnigrex/workflows/delivery.yaml": "version: 1\nstages: [\n"})
		available, err := run.core.Available(t.Context(), "W-1")
		run.must(err)
		starts := slices.DeleteFunc(available, func(action configurabletarget.AvailableAction) bool {
			return action.Kind != configurabletarget.ActionStart
		})
		if len(starts) != 1 || starts[0].Name != "" || starts[0].Admissible || !strings.Contains(starts[0].Reason, "the Workflow Definitions of the default branch do not load") {
			t.Errorf("the starts are %+v, want one without a name that says why there is none", starts)
		}
		if after := run.offered(); !reflect.DeepEqual(after, before) {
			t.Errorf("the API lists\n%+v\nwant what it listed before the Definitions were broken\n%+v", after, before)
		}
	})
}

// checkedWorkflow is actedWorkflow with CI checks of the Change Proposal, which a
// person can also ask for.
var checkedWorkflow = strings.Replace(actedWorkflow, "        kind: change_proposal_published\n", "        kind: change_proposal_published\n        actions:\n          - omnigrex_event: work.published\n", 1) + `  ci:
    kind: github_checks
    checks: [{name: test, app_id: 15368}]
    deadline: 2h
    triggers:
      - omnigrex_event: work.published
      - omnigrex_action: verify
        description: Checks the Change Proposal once more.
    outcomes:
      passed: {}
      failed:
        ends_attempt: true
`

// While CI checks run and a Review waits for its Stage behind them, no Stage starts,
// so an action whose Stage takes only the Work Item needs no Code Host: during a
// failure of it the action is offered and runs after what waited before it (UI-Q41).
func TestAnActionBehindAReviewNeedsNoCodeHost(t *testing.T) {
	t.Parallel()
	for how, failure := range codeHostFailures {
		movingScenario(t, "an-action-behind-a-review-while-the-code-host-"+how, movingFiles(checkedWorkflow), func(t *testing.T, run *movingRun) {
			head := run.proposes().Head.SHA
			review := givenReview{Verdict: "changes_requested", Text: "Say hello.", Commit: run.offered().ReviewCommit}
			run.wantAccepted("the Review", run.writes(actingAnn, reviewsPath, "review-1", review), actingAnn)
			before := run.sees("again")
			back := run.GitHub().InjectOutage(failure.fault)
			again := run.sees("again")
			if !again.Admissible || again != before {
				t.Errorf("behind a Review the API lists %+v while the Code Host %s, want %+v", again, how, before)
			}
			run.wantAccepted("the action", run.clicks(actingAnn, again, ""), actingAnn)
			back()
			run.Script(baseline.Developer, scriptedagent.Finish("responded", "Says hello."))
			run.Script(planner, scriptedagent.Finish("stuck", "Looked again."))
			run.must(run.GitHub().SetCheckRun(head, "test", "completed", "success"))
			run.Step()
			settle(run.Run)
			var stages []string
			for _, activation := range run.item(1).Attempts[0].Activations {
				stages = append(stages, activation.Stage)
			}
			if want := []string{"develop", "ci", "respond", "look"}; !slices.Equal(stages, want) {
				t.Errorf("the Stages were %q, want %q", stages, want)
			}
		})
	}
}

// Whenever the Code Host goes away while Omnigrex reads it for the list of actions,
// the person gets the list, and waits for one read alone (UI-Q41).
func TestTheActionsWaitForOneReadOfACodeHostThatGoesAway(t *testing.T) {
	t.Parallel()
	const byEvent, byAction = "      - omnigrex_event: work.published\n", "      - omnigrex_action: verify\n"
	workflow := strings.Replace(checkedWorkflow, byEvent+byAction, byAction, 1)
	movingScenario(t, "the-actions-wait-for-one-read-of-a-code-host-that-goes-away", movingFiles(workflow), func(t *testing.T, run *movingRun) {
		run.proposes()
		run.inState("idle")
		if verify := run.sees("verify"); !verify.Admissible {
			t.Fatalf("the API lists %+v, want it admissible", verify)
		}
		requests := func(during func()) []fakegithub.Request {
			before := len(run.GitHub().Requests())
			during()
			return run.GitHub().Requests()[before:]
		}
		// There are the most reads for a new commit.
		commits := func(which int) {
			run.CommitDefaultBranch(run.bob, map[string]string{"README.md": fmt.Sprintf("The commit %d.", which)})
		}
		commits(-1)
		reads := requests(func() { run.offered() })
		for at := range reads {
			commits(at)
			var back func()
			beforeRead(run.GitHub(), reads, at, func() { back = run.GitHub().InjectOutage(fakegithub.Fault{Status: http.StatusServiceUnavailable}) })
			// offered fails the test without a list.
			if tried := requests(func() { run.offered() }); len(tried) != at+1 {
				t.Errorf("while the Code Host is away from the read %d of %d on, the list tried %+v, want none after that one", at+1, len(reads), tried)
			}
			if back == nil {
				t.Fatalf("the list did not repeat the read %+v", reads[at])
			}
			back()
		}
	})
}

// beforeRead runs happens once, before the call number at of reads, which are the next
// ones, is served.
func beforeRead(github *fakegithub.Server, reads []fakegithub.Request, at int, happens func()) {
	for _, read := range reads[:at] {
		if read == reads[at] {
			github.BeforeCall(read.Method, read.Path, func() {})
		}
	}
	github.BeforeCall(reads[at].Method, reads[at].Path, happens)
}

// lateSave answers one save of a Work Item, once it is set, with that nobody knows
// whether it was stored, and hands it over to be stored later.
type lateSave struct {
	repository.WorkItems
	later func(store func() error)
}

func (items *lateSave) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	later := items.later
	if later == nil {
		return items.WorkItems.Save(ctx, item)
	}
	items.later = nil
	later(func() error {
		_, err := items.WorkItems.Save(context.WithoutCancel(ctx), item)
		return err
	})
	return repository.WorkItem{}, repository.ErrOutcomeUnknown
}

// The save of a submission may be stored while Omnigrex already tries the submission
// again, which is refused by then. It finds itself, which is no repetition.
func TestASubmissionThatIsStoredLateIsNoRepetition(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		submit func(core *coordinator.Coordinator, item repository.WorkItem, submission coordinator.Submission) (coordinator.ActionResult, error)
		// refuses is what makes Omnigrex refuse the submission from then on, if
		// anything. Without it the save is stored before the submission is tried again.
		refuses func(run *scenario.Run, by fakegithub.User)
	}{
		"an action": {func(core *coordinator.Coordinator, item repository.WorkItem, submission coordinator.Submission) (coordinator.ActionResult, error) {
			return core.RunAction(t.Context(), item.ID, "verify", submission)
		}, func(run *scenario.Run, by fakegithub.User) { run.MergePullRequest(by, 2) }},
		"an action that stays possible": {func(core *coordinator.Coordinator, item repository.WorkItem, submission coordinator.Submission) (coordinator.ActionResult, error) {
			return core.RunAction(t.Context(), item.ID, "again", submission)
		}, nil},
		"a Review": {func(core *coordinator.Coordinator, item repository.WorkItem, submission coordinator.Submission) (coordinator.ActionResult, error) {
			available, err := core.AvailableActions(t.Context(), item.ID)
			if err != nil {
				return coordinator.ActionResult{}, err
			}
			return core.SubmitReview(t.Context(), item.ID, submission, repository.Review{Verdict: definition.ReviewApproved, Commit: available.ReviewCommit})
		}, func(run *scenario.Run, by fakegithub.User) {
			run.PushBranch(by, run.GitHub().Projection().PullRequests[0].Head, map[string]string{"more.md": "More.\n"})
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repositories := repositorymemory.New()
			items := &lateSave{WorkItems: repositories.WorkItems}
			repositories.WorkItems = items
			composed := &composition{repositories: repositories}
			run, maintainer, issue := composedRun(t, composed, map[string]string{".omnigrex/workflows/x.yaml": checkedWorkflow, ".omnigrex/team/planner.md": plannerProfile})
			run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Add the greeting", "Adds it."), scriptedagent.Finish("published", "Added."))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)
			stored := false
			items.later = func(store func() error) {
				if stored = tc.refuses == nil; stored {
					if err := store(); err != nil {
						t.Error(err)
					}
					return
				}
				run.GitHub().BeforeCall(http.MethodGet, "/repos/acme/widgets/pulls/2", func() {
					if err := store(); err != nil {
						t.Error(err)
					}
					tc.refuses(run, maintainer)
					stored = true
				})
			}
			by := repository.Person{Kind: repository.PersonOmnigrexUser, Name: ann.Name, ExternalID: ann.ExternalID}
			result, err := tc.submit(composed.coordinator(), composedWorkItem(t, composed), coordinator.Submission{By: by, Key: "key-1"})
			if err != nil || !stored || result != (coordinator.ActionResult{Accepted: true, By: by}) {
				t.Errorf("%s that was stored late (%t) = %+v, %v, want it accepted and no repetition", name, stored, result, err)
			}
		})
	}
}
