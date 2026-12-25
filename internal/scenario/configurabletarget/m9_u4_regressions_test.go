package configurabletarget_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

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
// failure of it, neither in the log of the UI nor in that of the core.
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
	defer run.GitHub().InjectOutage(fakegithub.Fault{Status: http.StatusServiceUnavailable})()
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
		if log.String() != "" {
			t.Errorf("the log of %s %s by a person who left is %q, want nothing", request[0], request[1], log)
		}
	}
	// The person may also leave between the two reads of the list.
	if _, unknown, err := composed.coordinator().ReviewCommit(left, composedWorkItem(t, composed).ID); err == nil || unknown != "" || log.String() != "" {
		t.Errorf("the commit of a Review for a person who left = %q, %v with the log %q, want an error alone", unknown, err, log)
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
		across.StartSide = "above"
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
