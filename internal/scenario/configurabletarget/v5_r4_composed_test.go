package configurabletarget_test

// Phase-two slice V5 review fix round 4 on the composed memory target,
// whose coordinator's Turn requests, GitHub reads, and Work Item repository
// a test may wrap: K2 (the head of an adopted Change Proposal is frozen with
// the Turn request), and the integrity gaps (a) (a stop that finds no
// submitted Turn ends the stopping) and (b) (a reactivated Stage whose
// change_proposal input cannot be provided hands off at once). They are
// written before the fixes; the pins hold on the current code and fail
// under the mutation each names.

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	githubapi "github.com/jozala/omnigrex/internal/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// K2: the head of the Change Proposal that a Turn without an association
// adopted is frozen with its Turn request, like any head (V5 r1 D6), so a
// retried submission of the same request is the request the platform
// accepted. Development of v5Triggers opens Pull Request #2 and waits; the
// continuation's submission, which adopted #2, is accepted by the platform,
// but the process stops before it records the effect. A maintainer pushes
// to omnigrex/issue-1, and the effect worker retries the submission: the
// platform resolves it to the accepted request, so the effect is DONE
// without a recorded failure, and no conflict hands the Attempt off.
func TestARetriedAdoptingSubmissionReusesItsFrozenHead(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	crashing := &crashingWorkItems{WorkItems: repositories.WorkItems}
	repositories.WorkItems = crashing
	var once sync.Once
	composed := &composition{
		repositories: repositories,
		turns: func(inner turnexecution.TurnRequests) turnexecution.TurnRequests {
			return committedTurns{TurnRequests: inner, committed: func(request turnexecution.TurnRequest) {
				if turn, err := coordinator.DecodeTurn(request.Intent); err == nil && turn.Stage == "development" && turn.ChangeProposal != nil {
					once.Do(crashing.arm)
				}
			}}
		},
	}
	run, maintainer, issue := composedRun(t, composed, workflowFile(v5Triggers))
	read := composed.items.read
	adopted := askOnAnOpenedProposal(t, run, maintainer, issue, read)

	var retried repository.WorkItem
	var pushed string
	var hookErr, retryErr error
	run.Script(baseline.Developer,
		scriptedagent.Hook(func(ctx context.Context) error {
			hookErr = func() error {
				var err error
				if pushed, err = run.GitHub().PushBranch(maintainer, changeProposalBranch, map[string]string{"human.txt": "Pushed by a human.\n"}); err != nil {
					return err
				}
				// Past the stopped effect's claim. A retry that fails is
				// recorded on its effect, checked below.
				run.AdvanceClock(2 * time.Minute)
				retryErr = run.StepOthers(ctx)
				retried, err = read(ctx)
				return err
			}()
			return hookErr
		}),
		scriptedagent.Finish(baseline.OutcomeBlocked, "The answer does not settle the language."))
	run.Comment(maintainer, issue, baseline.Answer)
	// The effect worker's step that the injected stop ends fails; the
	// next step runs the accepted Turn.
	for range 3 {
		err := run.StepOthers(t.Context())
		if err == nil {
			break
		}
		if !strings.Contains(err.Error(), errStopped.Error()) {
			t.Fatal(err)
		}
	}
	settle(run)
	if hookErr != nil {
		t.Fatalf("push and retry during the continuation: %v", hookErr)
	}
	if retryErr != nil {
		t.Logf("the retry's step failed: %v", retryErr)
	}
	if crashing.crashed() != 1 {
		t.Fatalf("the injected stop was hit %d times, want once after the continuation's submission: the scenario must exercise it", crashing.crashed())
	}
	if pushed == adopted {
		t.Fatalf("the maintainer's push left the head at %s, want it moved", adopted)
	}

	submits := effectsOf(retried, "submit_turn")
	if len(submits) != 2 {
		t.Fatalf("submit_turn effects after the retry = %+v, want the asking Turn's and the continuation's", submits)
	}
	for _, submit := range submits {
		if submit.State != repository.EffectDone || submit.LastError != "" {
			t.Errorf("submit_turn effect after the retry = %+v, want DONE without a recorded failure: the retry submits the accepted request at the frozen head %s", submit, adopted)
		}
	}
	if attempt := mustRead(t, read).Attempts[0]; attempt.Handoff != nil && attempt.Handoff.Cause == repository.HandoffEffectFailed {
		t.Errorf("Attempt 1 handed off for %s (%s), want no failed submission", attempt.Handoff.Cause, attempt.Handoff.Detail)
	}
}

// unansweredSubmissions is a platform whose first Turn submission fails
// before the platform receives it, with an outcome the coordinator cannot
// know; it accepts every later one.
type unansweredSubmissions struct {
	turnexecution.TurnRequests
	once sync.Once
}

func (submissions *unansweredSubmissions) Submit(ctx context.Context, request turnexecution.TurnRequest) (turnexecution.TurnAcceptance, error) {
	unanswered := false
	submissions.once.Do(func() { unanswered = true })
	if unanswered {
		return turnexecution.TurnAcceptance{}, errors.New("the platform did not answer")
	}
	return submissions.TurnRequests.Submit(ctx, request)
}

// (a) (pin, V5 r3 F1): a stop whose Turn request the platform does not know
// ends the stopping at once when no submission of it is in flight.
// development's first submission never reaches the platform; while it backs
// off, /omnigrex develop is refused by development's budget and hands the
// Attempt off, which stops development's Turn. The platform knows no such
// request, so the stop is DONE and development's stopping ends; omnigrex:run
// then starts Attempt 2, and nothing says that a stopped Turn is still
// finishing. Pins against a stop that ignores the platform's answer and
// leaves the stopping for ever (r4 integrity (a)).
func TestAStopOfAnUnsubmittedTurnEndsTheStopping(t *testing.T) {
	t.Parallel()
	composed := &composition{turns: func(turns turnexecution.TurnRequests) turnexecution.TurnRequests {
		return &unansweredSubmissions{TurnRequests: turns}
	}}
	run, maintainer, issue := composedRun(t, composed, workflowFile(v5RestartableDevelopment))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	submits := effectsOf(mustRead(t, composed.items.read), "submit_turn")
	if len(submits) != 1 || submits[0].State != repository.EffectPending || submits[0].Tries != 1 {
		t.Fatalf("submit_turn effects = %+v, want one PENDING after its failed first try", submits)
	}
	run.Comment(maintainer, issue, "/omnigrex develop")
	run.Step()

	item := mustRead(t, composed.items.read)
	wantHandoff(t, item, repository.HandoffLimitExhausted)
	if development := developmentOf(t, item); development.Stopping {
		t.Errorf("development = %+v, want its stopping ended: the platform knows no Turn of it", development)
	}
	if stops := effectsOf(item, "stop_turn"); len(stops) != 1 || stops[0].State != repository.EffectDone {
		t.Errorf("stop_turn effects = %+v, want one DONE", stops)
	}

	run.AddLabel(maintainer, issue, legacyStartLabel)
	run.Step()
	if item := mustRead(t, composed.items.read); len(item.Attempts) != 2 {
		t.Errorf("Attempts = %s, want omnigrex:run to start Attempt 2", described(item.Attempts))
	}
	if finishing := developerComments(t, run, "still finishing"); len(finishing) != 0 {
		t.Errorf("Developer App comments = %q, want none that says a stopped Turn is still finishing", finishing)
	}
}

// v5PushedFix is v5Triggers whose human_fix, which takes change_proposal
// and runs on the Developer Profile, whose Role can open a Pull Request,
// also runs on a push to the Change Proposal, from Human Handoff or
// COMPLETED.
var v5PushedFix = strings.Replace(v5Triggers,
	"      - github_pull_request_review: changes_requested\n",
	"      - github_pull_request_review: changes_requested\n      - github_push: change_proposal\n        reactivates: true\n", 1)

// replacedProposalGitHub reports Pull Request number as another Pull
// Request, of another identity, that login opened: GitHub's answer for a
// Change Proposal that is no longer the association's Pull Request.
type replacedProposalGitHub struct {
	githubprovider.GitHub
	number int
	login  string
}

func (github replacedProposalGitHub) replaced(pullRequest githubapi.PullRequest) githubapi.PullRequest {
	if pullRequest.Number == github.number {
		pullRequest.ID++
		pullRequest.User.Login = github.login
	}
	return pullRequest
}

func (github replacedProposalGitHub) GetPullRequest(ctx context.Context, credential, owner, repository string, number int) (githubapi.PullRequest, error) {
	pullRequest, err := github.GitHub.GetPullRequest(ctx, credential, owner, repository, number)
	return github.replaced(pullRequest), err
}

func (github replacedProposalGitHub) ListPullRequests(ctx context.Context, credential, owner, repository string, input githubapi.ListPullRequestsRequest) ([]githubapi.PullRequest, error) {
	pullRequests, err := github.GitHub.ListPullRequests(ctx, credential, owner, repository, input)
	for index := range pullRequests {
		pullRequests[index] = github.replaced(pullRequests[index])
	}
	return pullRequests, err
}

// (b) (pin, V5 r3 F3): a reactivated Stage whose change_proposal input
// cannot be provided fails its submission for good at once. Attempt 1 of
// v5PushedFix completes on Pull Request #2; GitHub then reports #2 as a
// maintainer's Pull Request of another identity, so the new Attempt that a
// push to omnigrex/issue-1 starts at human_fix drops the association (V5
// r2 E5) and adopts nothing; human_fix's Role can open a Pull Request, so it
// is not refused. Its first submission finds no Change Proposal for the
// input and hands Attempt 2 off with cause CHANGE_PROPOSAL_CHANGED, with no
// retry and no Turn. Pins against retrying the missing input as a transient
// failure for hours (r4 integrity (b)).
//
// The integrity review named a label reactivation, but a Definition
// rejects a github_label trigger on a Stage that takes change_proposal: only
// a trigger that carries a Change Proposal revision provides it. A push on
// a closed or merged association is refused before any Attempt starts (V5 r3
// F2, F3), so a replaced association is the reactivation that reaches the
// missing input.
func TestAReactivationWithoutTheChangeProposalInputHandsOffAtOnce(t *testing.T) {
	t.Parallel()
	if v5PushedFix == v5Triggers {
		t.Fatal("the Workflow's human_fix has no trigger to extend")
	}
	composed := &composition{}
	run, maintainer, issue := composedRun(t, composed, workflowFile(v5PushedFix))
	read := composed.items.read
	scriptProposal(run)
	scriptApproval(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptCompleted {
		t.Fatalf("Attempt = %+v, want COMPLETED", item.Attempts[0])
	}
	if err := composed.restart(func(config *configurabletarget.Composition) {
		config.Provider.GitHub = replacedProposalGitHub{GitHub: config.Provider.GitHub, number: pullRequest, login: baseline.Maintainer}
	}); err != nil {
		t.Fatal(err)
	}

	scriptPublication(run, "Fixed the greeting.")
	admitted := len(run.Effects().Admissions)
	humanPush(run, maintainer, "human.txt")
	run.Step()
	item := mustRead(t, read)
	if len(item.Attempts) != 2 || item.Attempts[1].Activations[0].Stage != "human_fix" {
		t.Fatalf("Attempts = %s, want Attempt 2 at human_fix", described(item.Attempts))
	}
	if _, found := association(t, item); found {
		t.Fatalf("association = %s, want none: the new Attempt drops a replaced association", item.ChangeProposal)
	}
	reactivated := item.Attempts[1]
	if reactivated.State != repository.AttemptHumanHandoff || reactivated.Handoff == nil || reactivated.Handoff.Cause != handoffChangeProposalChanged {
		t.Fatalf("Attempts = %s, want Attempt 2 in Human Handoff for %s at once", described(item.Attempts), handoffChangeProposalChanged)
	}
	var submits []repository.Effect
	for _, submit := range effectsOf(item, "submit_turn") {
		if submit.Attempt == 2 {
			submits = append(submits, submit)
		}
	}
	if len(submits) != 1 || submits[0].Tries != 1 {
		t.Errorf("Attempt 2's submit_turn effects = %+v, want one tried once", submits)
	}
	if got := len(run.Effects().Admissions); got != admitted {
		t.Errorf("admissions grew from %d to %d, want no Turn", admitted, got)
	}
}
