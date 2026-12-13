package configurabletarget_test

// Phase-two V2 review fix round 2 on the composed memory target
// (composed_test.go): the guards J1, J3, and J4, and the red test of R2.
// They need a coordinator configuration, a restart, or a view of the
// coordinator's launch that the shared targets do not offer, so they run on
// memory; what they pin is the coordinator's own logic, which the PostgreSQL
// target composes unchanged.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	githubapi "github.com/jozala/omnigrex/internal/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/turnconfig"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// submittedTurns records every Turn request the coordinator submits, newly
// accepted or resolved to an accepted one, and calls committed, if set,
// with every newly accepted one.
type submittedTurns struct {
	turnexecution.TurnRequests
	committed func(coordinator.Turn)

	mutex     sync.Mutex
	submitted []coordinator.Turn
}

func (turns *submittedTurns) Submit(ctx context.Context, request turnexecution.TurnRequest) (turnexecution.TurnAcceptance, error) {
	acceptance, err := turns.TurnRequests.Submit(ctx, request)
	if err != nil {
		return acceptance, err
	}
	turn, decodeErr := coordinator.DecodeTurn(request.Intent)
	if decodeErr != nil {
		return acceptance, decodeErr
	}
	turns.mutex.Lock()
	turns.submitted = append(turns.submitted, turn)
	turns.mutex.Unlock()
	if !acceptance.Existing && turns.committed != nil {
		turns.committed(turn)
	}
	return acceptance, nil
}

// of returns the submissions of a Stage's Turn, in order.
func (turns *submittedTurns) of(stage string) []coordinator.Turn {
	turns.mutex.Lock()
	defer turns.mutex.Unlock()
	var submitted []coordinator.Turn
	for _, turn := range turns.submitted {
		if turn.Stage == stage {
			submitted = append(submitted, turn)
		}
	}
	return submitted
}

// launch is what one launch of a claimed Turn observed: the Role it
// described, the error of the coordinator's Launch, the Turn configuration
// it launched with, and the result of its Checkout hook.
type launch struct {
	role          string
	launchErr     error
	configuration json.RawMessage
	checkedOut    bool
	checkoutErr   error
}

// launches records every launch of the coordinator's claimed Turns.
type launches struct {
	mutex   sync.Mutex
	records []*launch
}

func (recorded *launches) wrap(application turnexecution.TurnApplication) turnexecution.TurnApplication {
	return launchingApplication{TurnApplication: application, launches: recorded}
}

// of returns the launches of a Role's Turns, in order.
func (recorded *launches) of(role string) []launch {
	recorded.mutex.Lock()
	defer recorded.mutex.Unlock()
	var of []launch
	for _, record := range recorded.records {
		if record.role == role {
			of = append(of, *record)
		}
	}
	return of
}

type launchingApplication struct {
	turnexecution.TurnApplication
	launches *launches
}

func (application launchingApplication) Launch(ctx context.Context) (turnexecution.LaunchIntent, error) {
	record := &launch{}
	if description, err := application.Describe(ctx); err == nil {
		record.role = description.Role
	}
	intent, err := application.TurnApplication.Launch(ctx)
	record.launchErr, record.configuration = err, intent.TurnConfiguration
	application.launches.mutex.Lock()
	application.launches.records = append(application.launches.records, record)
	application.launches.mutex.Unlock()
	if err == nil {
		intent.Hooks = launchingHooks{LaunchHooks: intent.Hooks, record: record, mutex: &application.launches.mutex}
	}
	return intent, err
}

type launchingHooks struct {
	turnexecution.LaunchHooks
	record *launch
	mutex  *sync.Mutex
}

func (hooks launchingHooks) Checkout(repository turnexecution.Repository) (string, error) {
	revision, err := hooks.LaunchHooks.Checkout(repository)
	hooks.mutex.Lock()
	hooks.record.checkedOut, hooks.record.checkoutErr = true, err
	hooks.mutex.Unlock()
	return revision, err
}

// J1 (guard, green by design): a chained Stage's Turn is requested with the
// operator's step budget fallback when its Agent Profile omits max_steps,
// exactly as the first Stage's (decision 0045). The review Turn's submission
// committed with the fallback 40, the process stopped before it recorded
// its effect, and the coordinator restarted with the fallback 80: the
// retried submission still requests 40, the fallback recorded when review
// was activated, and the review Turn launches with it.
func TestAChainedTurnIsRequestedWithTheOperatorStepBudgetFallback(t *testing.T) {
	t.Parallel()
	before, err := stepbudget.Parse("40")
	if err != nil {
		t.Fatal(err)
	}
	after, err := stepbudget.Parse("80")
	if err != nil {
		t.Fatal(err)
	}
	repositories := repositorymemory.New()
	crashing := &crashingWorkItems{WorkItems: repositories.WorkItems}
	repositories.WorkItems = crashing
	var once sync.Once
	submitted := &submittedTurns{committed: func(turn coordinator.Turn) {
		if turn.Stage == "review" {
			once.Do(crashing.arm)
		}
	}}
	recorded := &launches{}
	composed := &composition{
		repositories: repositories,
		configure:    func(config *configurabletarget.Composition) { config.Core.StepBudget = before },
		turns: func(inner turnexecution.TurnRequests) turnexecution.TurnRequests {
			submitted.TurnRequests = inner
			return submitted
		},
		application: recorded.wrap,
	}
	run, maintainer, issue := composedRun(t, composed, workflowFile(reviewWorkflow))
	scriptProposal(run)
	var hookErr error
	run.Script(baseline.Reviewer,
		scriptedagent.Hook(func(ctx context.Context) error {
			if hookErr = composed.restart(func(config *configurabletarget.Composition) { config.Core.StepBudget = after }); hookErr != nil {
				return hookErr
			}
			// Past the stopped effect's claim and the result's retry delay.
			run.AdvanceClock(2 * time.Minute)
			hookErr = run.StepOthers(ctx)
			return hookErr
		}),
		scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	if hookErr != nil {
		t.Fatalf("restart and retry during the review Turn: %v", hookErr)
	}
	if crashing.crashed() != 1 {
		t.Fatalf("the injected stop was hit %d times, want once after the review Turn's submission: the scenario must exercise it", crashing.crashed())
	}

	reviews := submitted.of("review")
	if len(reviews) < 2 {
		t.Fatalf("review Turn submissions = %+v, want the committed one and its retry after the restart", reviews)
	}
	for index, turn := range reviews {
		if turn.StepBudget.String() != before.String() {
			t.Errorf("review Turn submission %d requests the step budget %s, want the operator fallback %s of its activation", index+1, turn.StepBudget, before)
		}
	}
	if developments := submitted.of("development"); len(developments) != 1 || developments[0].StepBudget.String() != before.String() {
		t.Errorf("development Turn submissions = %+v, want one with the step budget %s", developments, before)
	}
	launched := recorded.of("REVIEWER")
	if len(launched) != 1 || launched[0].launchErr != nil {
		t.Fatalf("review launches = %+v, want one", launched)
	}
	var configuration turnconfig.Configuration
	if err := json.Unmarshal(launched[0].configuration, &configuration); err != nil || configuration.StepBudget == nil || configuration.StepBudget.String() != before.String() {
		t.Errorf("the review Turn launched with the configuration %s, %v, want the step budget %s", launched[0].configuration, err, before)
	}
	wantIssue(t, run, []string{completedLabel, bindingLabelX}, 0)
}

// changedPullRequests changes every Pull Request the coordinator reads once
// armed, as GitHub reports it after a human changed it.
type changedPullRequests struct {
	githubprovider.GitHub
	armed  *atomic.Bool
	change func(*githubapi.PullRequest)
}

func (github changedPullRequests) GetPullRequest(ctx context.Context, credential, owner, repository string, number int) (githubapi.PullRequest, error) {
	pullRequest, err := github.GitHub.GetPullRequest(ctx, credential, owner, repository, number)
	if err == nil && github.armed.Load() {
		github.change(&pullRequest)
	}
	return pullRequest, err
}

// launchOfReview runs the review chain on the composed target until the
// review Turn's launch, with arm called once the review Turn's request is
// committed, and returns the review Turn's one launch. No Reviewer script is
// given: a review Turn that launches and prompts fails the Run's step, which
// the caller's assertions on the launch then explain.
func launchOfReview(t *testing.T, composed *composition, arm func(run *scenario.Run)) (*scenario.Run, launch) {
	t.Helper()
	var run *scenario.Run
	submitted := &submittedTurns{}
	recorded := &launches{}
	composed.turns = func(inner turnexecution.TurnRequests) turnexecution.TurnRequests {
		submitted.TurnRequests = inner
		return submitted
	}
	composed.application = recorded.wrap
	var once sync.Once
	submitted.committed = func(turn coordinator.Turn) {
		if turn.Stage == "review" {
			once.Do(func() { arm(run) })
		}
	}
	run, maintainer, issue := composedRun(t, composed, workflowFile(reviewWorkflow))
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	// The failed launch of the review Turn fails the execution worker's
	// step, which StepOthers returns rather than failing the test.
	_ = run.StepOthers(t.Context())
	if reviews := submitted.of("review"); len(reviews) != 1 || reviews[0].ChangeProposal == nil {
		t.Fatalf("review Turn submissions = %+v, want one on the Change Proposal", reviews)
	}
	launched := recorded.of("REVIEWER")
	if len(launched) != 1 {
		t.Fatalf("review launches = %+v, want one", launched)
	}
	return run, launched[0]
}

// wantNotReviewed checks that the Change Proposal has no review and the
// Work Item is not COMPLETED. The review Turn was admitted, since its
// request was accepted before the launch failed.
func wantNotReviewed(t *testing.T, run *scenario.Run) {
	t.Helper()
	for _, pull := range run.Effects().GitHub.PullRequests {
		if len(pull.Reviews) != 0 {
			t.Errorf("Pull Request #%d has reviews %+v, want none", pull.Number, pull.Reviews)
		}
	}
	if slices.Contains(issueLabelsOf(run), completedLabel) {
		t.Error("the Work Item is COMPLETED")
	}
}

// J3 (guard, green by design): the Change Proposal is replaced between the
// review Turn's submission and its launch, so the Pull Request at its number
// has another identity. Launch revalidates the identity and fails closed
// with ErrRuntimeBinding: the Turn never runs on another Pull Request (Q20).
func TestAChangeProposalReplacedBeforeTheLaunchFailsClosed(t *testing.T) {
	t.Parallel()
	replaced := &atomic.Bool{}
	composed := &composition{configure: func(config *configurabletarget.Composition) {
		config.Provider.GitHub = changedPullRequests{GitHub: config.Provider.GitHub, armed: replaced, change: func(pullRequest *githubapi.PullRequest) {
			pullRequest.ID += 1_000_000
		}}
	}}
	run, review := launchOfReview(t, composed, func(*scenario.Run) { replaced.Store(true) })
	if !errors.Is(review.launchErr, turnexecution.ErrRuntimeBinding) {
		t.Errorf("the review Turn's Launch error = %v, want ErrRuntimeBinding", review.launchErr)
	}
	wantNotReviewed(t, run)
}

// J4 (guard, green by design): the Change Proposal is retargeted to another
// base branch between the review Turn's submission and its launch. Launch
// reads the current branches of the Change Proposal, and its Checkout hook
// fails closed with ErrRuntimeBinding: a Turn works only on a Change
// Proposal into the default branch.
func TestAChangeProposalRetargetedBeforeTheLaunchFailsClosed(t *testing.T) {
	t.Parallel()
	retargeted := &atomic.Bool{}
	composed := &composition{configure: func(config *configurabletarget.Composition) {
		config.Provider.GitHub = changedPullRequests{GitHub: config.Provider.GitHub, armed: retargeted, change: func(pullRequest *githubapi.PullRequest) {
			pullRequest.Base.Ref = "release"
		}}
	}}
	run, review := launchOfReview(t, composed, func(*scenario.Run) { retargeted.Store(true) })
	if review.launchErr != nil {
		t.Fatalf("the review Turn's Launch error = %v, want the launch to read the retargeted Change Proposal", review.launchErr)
	}
	if !review.checkedOut || !errors.Is(review.checkoutErr, turnexecution.ErrRuntimeBinding) {
		t.Errorf("the review Turn's Checkout ran %t with the error %v, want ErrRuntimeBinding", review.checkedOut, review.checkoutErr)
	}
	wantNotReviewed(t, run)
}

// R2 (red): GitHub fails the read of the Change Proposal at the review
// Turn's launch transiently (HTTP 502). That is no binding mismatch, which
// fails the Turn for good: Launch fails with the transient GitHub failure
// as its cause, and not with ErrRuntimeBinding. Only a replaced or
// retargeted Change Proposal is a binding mismatch (J3, J4).
func TestATransientChangeProposalReadAtLaunchIsNoBindingMismatch(t *testing.T) {
	t.Parallel()
	var hits func() int
	_, review := launchOfReview(t, &composition{}, func(run *scenario.Run) {
		hits = run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodGet, Path: "/repos/acme/widgets/pulls/2", Actor: developerBot, Status: http.StatusBadGateway, Times: 1,
		})
	})
	if hits == nil || hits() != 1 {
		t.Fatal("the injected GitHub failure was not hit by the review Turn's launch: the scenario must exercise it")
	}
	if review.launchErr == nil {
		t.Fatal("the review Turn launched although GitHub failed the read of its Change Proposal")
	}
	if errors.Is(review.launchErr, turnexecution.ErrRuntimeBinding) {
		t.Errorf("the review Turn's Launch error = %v, want no ErrRuntimeBinding for a transient GitHub failure", review.launchErr)
	}
	if !githubapi.ExtractSafeErrorMetadata(review.launchErr).Transient {
		t.Errorf("the review Turn's Launch error = %v, want the transient GitHub failure as its cause", review.launchErr)
	}
}
