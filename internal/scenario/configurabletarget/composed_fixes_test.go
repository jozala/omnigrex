package configurabletarget_test

// Phase-two V2 review fix round 1 on the composed memory target
// (composed_test.go): T-C1, and the guards I5 and I8. They need a
// coordinator configuration or a restart that the shared targets do not
// offer, so they run on memory; what they pin is the coordinator's own
// logic, which the PostgreSQL target composes unchanged.

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	githubapi "github.com/jozala/omnigrex/internal/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// The composed target plays the review chain like the shared targets, so a
// failure of the tests below is the coordinator's, not the composition's.
func TestTheComposedTargetPlaysTheReviewChain(t *testing.T) {
	t.Parallel()
	run, maintainer, issue := composedRun(t, &composition{}, workflowFile(reviewWorkflow))
	scriptProposal(run)
	run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	wantCalls(t, run, append(slices.Clone(proposalCalls), reviewCalls...)...)
	wantIssue(t, run, []string{completedLabel, bindingLabelX}, 0)
}

var errStopped = errors.New("injected: the process stopped before it recorded the write")

// crashingWorkItems fails the next Save once it is armed, as a process that
// stops after a committed side effect and before it records it.
type crashingWorkItems struct {
	repository.WorkItems

	mutex   sync.Mutex
	armed   bool
	crashes int
}

func (items *crashingWorkItems) arm() {
	items.mutex.Lock()
	defer items.mutex.Unlock()
	items.armed = true
}

func (items *crashingWorkItems) crashed() int {
	items.mutex.Lock()
	defer items.mutex.Unlock()
	return items.crashes
}

func (items *crashingWorkItems) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	items.mutex.Lock()
	armed := items.armed
	if armed {
		items.armed = false
		items.crashes++
	}
	items.mutex.Unlock()
	if armed {
		return repository.WorkItem{}, errStopped
	}
	return items.WorkItems.Save(ctx, item)
}

// committedTurns calls committed with every Turn request the platform newly
// accepts.
type committedTurns struct {
	turnexecution.TurnRequests
	committed func(turnexecution.TurnRequest)
}

func (turns committedTurns) Submit(ctx context.Context, request turnexecution.TurnRequest) (turnexecution.TurnAcceptance, error) {
	acceptance, err := turns.TurnRequests.Submit(ctx, request)
	if err == nil && !acceptance.Existing {
		turns.committed(request)
	}
	return acceptance, err
}

// retargetedGitHub observes every Pull Request with another base branch, as
// GitHub reports a Pull Request whose base a human retargeted.
type retargetedGitHub struct {
	githubprovider.GitHub
	base string
}

func (github retargetedGitHub) GetPullRequest(ctx context.Context, credential, owner, repository string, number int) (githubapi.PullRequest, error) {
	pullRequest, err := github.GitHub.GetPullRequest(ctx, credential, owner, repository, number)
	if err == nil {
		pullRequest.Base.Ref = github.base
	}
	return pullRequest, err
}

// T-C1 (red): the review Turn's submission committed on the execution
// platform, but the process stopped before it recorded its effect. The
// coordinator restarts with another operator step budget
// (OMNIGREX_AGENT_MAX_STEPS) and observes the Change Proposal retargeted to
// another base branch. Its retry of the submission is idempotent: it submits
// the same request, which the platform resolves to the accepted one, so the
// effect is DONE without a recorded failure, and the effects after it, and
// those of the review Turn's outcome, run.
func TestARetriedTurnSubmissionAfterARestartIsIdempotent(t *testing.T) {
	t.Parallel()
	before, err := stepbudget.Parse("40")
	if err != nil {
		t.Fatal(err)
	}
	after, err := stepbudget.Parse("80")
	if err != nil {
		t.Fatal(err)
	}
	budget := func(config *configurabletarget.Composition) { config.Core.StepBudget = after }
	retarget := func(config *configurabletarget.Composition) {
		config.Provider.GitHub = retargetedGitHub{GitHub: config.Provider.GitHub, base: "release"}
	}
	// V3 carry-over 7: a binary upgrade may change the built-in Role
	// Policy. The Reviewer's grant loses a tool that the scripted Turn
	// never calls; the retried submission still requests the grant that
	// was frozen with the Turn when review was activated.
	policy := func(config *configurabletarget.Composition) {
		config.Core.Policies = policiesWithout(t, role.Reviewer, "list_ci_runs")
	}
	for name, restart := range map[string]func(*configurabletarget.Composition){
		"another operator step budget": budget,
		"a retargeted Change Proposal": retarget,
		"both":                         func(config *configurabletarget.Composition) { budget(config); retarget(config) },
		"another Role Policy":          policy,
	} {
		t.Run(name, func(t *testing.T) {
			retriedTurnSubmission(t, func(config *configurabletarget.Composition) { config.Core.StepBudget = before }, restart)
		})
	}
}

// policiesWithout is the built-in Role Policy with tool taken from the
// grant of id.
func policiesWithout(t *testing.T, id role.ID, tool string) role.PolicyCatalog {
	t.Helper()
	builtin := role.BuiltinPolicyCatalog()
	var policies []role.Policy
	for _, roleID := range builtin.Roles() {
		policy, _ := builtin.Lookup(roleID)
		if roleID == id {
			if !slices.Contains(policy.MCPTools, tool) {
				t.Fatalf("the %s policy has no tool %s", id, tool)
			}
			policy.MCPTools = slices.DeleteFunc(slices.Clone(policy.MCPTools), func(name string) bool { return name == tool })
		}
		policies = append(policies, policy)
	}
	catalog, err := role.NewPolicyCatalog(builtin.Roles(), policies)
	if err != nil {
		t.Fatal(err)
	}
	return catalog
}

func retriedTurnSubmission(t *testing.T, configure, restart func(*configurabletarget.Composition)) {
	repositories := repositorymemory.New()
	crashing := &crashingWorkItems{WorkItems: repositories.WorkItems}
	repositories.WorkItems = crashing
	var once sync.Once
	composed := &composition{
		repositories: repositories,
		configure:    configure,
		turns: func(inner turnexecution.TurnRequests) turnexecution.TurnRequests {
			return committedTurns{TurnRequests: inner, committed: func(request turnexecution.TurnRequest) {
				if turn, err := coordinator.DecodeTurn(request.Intent); err == nil && turn.Stage == "review" {
					once.Do(crashing.arm)
				}
			}}
		},
	}
	run, maintainer, issue := composedRun(t, composed, workflowFile(reviewWorkflow))
	scriptProposal(run)
	var retried repository.WorkItem
	var hookErr error
	run.Script(baseline.Reviewer,
		scriptedagent.Hook(func(ctx context.Context) error {
			hookErr = composed.restart(func(config *configurabletarget.Composition) { configure(config); restart(config) })
			if hookErr != nil {
				return hookErr
			}
			// Past the stopped effect's claim and the result's retry delay.
			run.AdvanceClock(2 * time.Minute)
			if hookErr = run.StepOthers(ctx); hookErr != nil {
				return hookErr
			}
			retried, hookErr = composed.items.read(ctx)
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

	if len(retried.Effects) == 0 {
		t.Fatal("the Work Item after the retry has no effects")
	}
	for _, effect := range retried.Effects {
		if effect.State != repository.EffectDone || effect.LastError != "" {
			t.Errorf("effect after the retry = %+v, want DONE without a recorded failure", effect)
		}
	}
	var stages []string
	for _, admission := range run.Effects().Admissions {
		stages = append(stages, admission.Stage)
	}
	if !slices.Equal(stages, []string{"development", "review"}) {
		t.Errorf("admitted Stages = %q, want development and review once each", stages)
	}
	wantCalls(t, run, append(slices.Clone(proposalCalls), reviewCalls...)...)
	// The review Turn's outcome effects run when its result is consumed.
	wantIssue(t, run, []string{completedLabel, bindingLabelX}, 0)
	settle(run)
	for _, effect := range mustRead(t, composed.items.read).Effects {
		if effect.State != repository.EffectDone {
			t.Errorf("effect at quiescence = %+v, want DONE", effect)
		}
	}
}

// replacedGitHub observes, once replaced is set, a Pull Request of another
// identity at the Work Item's Change Proposal number, as GitHub would after
// the Change Proposal was replaced.
type replacedGitHub struct {
	githubprovider.GitHub
	replaced *atomic.Bool
}

func (github replacedGitHub) GetPullRequest(ctx context.Context, credential, owner, repository string, number int) (githubapi.PullRequest, error) {
	pullRequest, err := github.GitHub.GetPullRequest(ctx, credential, owner, repository, number)
	if err == nil && github.replaced.Load() {
		pullRequest.ID += 1_000_000
	}
	return pullRequest, err
}

// I5 (guard, green by design): the Work Item's Change Proposal is the Pull
// Request of its persisted identity (Q20). A Pull Request of another
// identity at its number is not it: no review Turn is requested on it, and
// review_approved is not declared on it.
func TestAReplacedChangeProposalIsRefused(t *testing.T) {
	t.Parallel()
	t.Run("when the review Turn is requested", func(t *testing.T) {
		replaced := &atomic.Bool{}
		replaced.Store(true)
		composed := &composition{configure: func(config *configurabletarget.Composition) {
			config.Provider.GitHub = replacedGitHub{GitHub: config.Provider.GitHub, replaced: replaced}
		}}
		run, maintainer, issue := composedRun(t, composed, workflowFile(reviewWorkflow))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		item := mustRead(t, composed.items.read)
		if len(item.Attempts) != 1 || len(item.Attempts[0].Activations) != 2 || item.Attempts[0].Activations[0].Outcome != baseline.OutcomePublished {
			t.Fatalf("Attempts = %+v, want the development activation published and the review activation", item.Attempts)
		}
		wantNoReviewNorCompletion(t, run)
	})
	t.Run("when review_approved is declared", func(t *testing.T) {
		replaced := &atomic.Bool{}
		composed := &composition{configure: func(config *configurabletarget.Composition) {
			config.Provider.GitHub = replacedGitHub{GitHub: config.Provider.GitHub, replaced: replaced}
		}}
		run, maintainer, issue := composedRun(t, composed, workflowFile(reviewWorkflow))
		scriptProposal(run)
		run.Script(baseline.Reviewer,
			scriptedagent.Hook(func(context.Context) error { replaced.Store(true); return nil }),
			scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		if calls := run.AgentCalls(); len(calls) == 0 || calls[len(calls)-1] != (scriptedagent.Call{Profile: baseline.Reviewer, Tool: "complete_stage", Status: scriptedagent.ToolError}) {
			t.Errorf("agent calls = %+v, want the Reviewer's approval refused with a tool error", calls)
		}
		if slices.Contains(issueLabelsOf(run), completedLabel) {
			t.Error("the Work Item is COMPLETED on a Change Proposal that was replaced")
		}
	})
}

// I8 (guard, green by design): one Reviewer Turn submits one native review.
// The execution platform reports the review that the Turn already submitted
// (the memory platform's review history), so a second submit_review in the
// same Turn is refused as a tool error and GitHub has one review.
func TestASecondReviewInOneTurnIsRefused(t *testing.T) {
	t.Parallel()
	composed := &composition{intents: func(adapter *configurabletarget.Adapter) scriptedagent.Binding {
		bind := adapter.Intents()
		return func(turn scriptedagent.Turn, intent scriptedagent.Intent) ([]scriptedagent.ToolCall, error) {
			calls, err := bind(turn, intent)
			if err != nil || intent.Kind != scriptedagent.KindFinish || intent.Outcome != baseline.OutcomeApproved {
				return calls, err
			}
			again, err := bind(turn, intent)
			if err != nil {
				return nil, err
			}
			// submit_review, submit_review again with a new operation, and
			// complete_stage.
			return []scriptedagent.ToolCall{calls[0], again[0], calls[1]}, nil
		}
	}}
	run, maintainer, issue := composedRun(t, composed, workflowFile(reviewWorkflow))
	scriptProposal(run)
	run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	wantCalls(t, run, append(slices.Clone(proposalCalls),
		scriptedagent.Call{Profile: baseline.Reviewer, Tool: "submit_review", Status: scriptedagent.Succeeded},
		scriptedagent.Call{Profile: baseline.Reviewer, Tool: "submit_review", Status: scriptedagent.ToolError},
		scriptedagent.Call{Profile: baseline.Reviewer, Tool: "complete_stage", Status: scriptedagent.Succeeded},
	)...)
	var reviews int
	for _, pull := range run.Effects().GitHub.PullRequests {
		reviews += len(pull.Reviews)
	}
	if reviews != 1 {
		t.Errorf("native reviews = %d, want one", reviews)
	}
	wantIssue(t, run, []string{completedLabel, bindingLabelX}, 0)
}

// checkoutApplication records the revision that the coordinator's Checkout
// hook selects for the workspace of its Turn.
type checkoutApplication struct {
	turnexecution.TurnApplication
	record func(string)
}

func (application checkoutApplication) Launch(ctx context.Context) (turnexecution.LaunchIntent, error) {
	intent, err := application.TurnApplication.Launch(ctx)
	if err == nil {
		intent.Hooks = checkoutHooks{LaunchHooks: intent.Hooks, record: application.record}
	}
	return intent, err
}

type checkoutHooks struct {
	turnexecution.LaunchHooks
	record func(string)
}

func (hooks checkoutHooks) Checkout(repository turnexecution.Repository) (string, error) {
	revision, err := hooks.LaunchHooks.Checkout(repository)
	if err == nil {
		hooks.record(revision)
	}
	return revision, err
}

// I6 (guard, green by design): the review Turn's workspace is prepared at
// the Change Proposal's head, the one its triggering event carries, and the
// development Turn's at the default branch's revision (Q17).
func TestEachTurnChecksOutTheRevisionItWorksOn(t *testing.T) {
	t.Parallel()
	var mutex sync.Mutex
	var checkouts []string
	composed := &composition{application: func(application turnexecution.TurnApplication) turnexecution.TurnApplication {
		return checkoutApplication{TurnApplication: application, record: func(revision string) {
			mutex.Lock()
			defer mutex.Unlock()
			checkouts = append(checkouts, revision)
		}}
	}}
	run, maintainer, issue := composedRun(t, composed, workflowFile(reviewWorkflow))
	defaultRevision := run.GitHub().DefaultBranchHead()
	scriptProposal(run)
	run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	head := changeProposal(t, run.Effects()).HeadSHA
	if head == defaultRevision {
		t.Fatalf("the Change Proposal's head is the default revision %s: the scenario cannot tell them apart", head)
	}
	mutex.Lock()
	defer mutex.Unlock()
	if !slices.Equal(checkouts, []string{defaultRevision, head}) {
		t.Errorf("checked-out revisions = %q, want the default revision %s for development and the Change Proposal head %s for review", checkouts, defaultRevision, head)
	}
	wantIssue(t, run, []string{completedLabel, bindingLabelX}, 0)
}
