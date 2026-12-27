package configurabletarget_test

// How an activation ends (phase-two V1 review: T2, T4, C2, C3, C5). These
// scenarios read the coordinator's Work Item, so they run the memory target
// over repositories the test holds: MemoryObserved (baseline_test.go) is
// the target over the given coordinator repositories, which one Run uses
// alone.
//
// V1's state of an activation that ends without an outcome that ends the
// Attempt (C5, a known gap that V3 retries and V7 hands to a human): the
// activation is ENDED, with the declared outcome if one was recorded and
// none otherwise, and the Attempt stays ACTIVE with no active activation. It
// is not projected COMPLETED, and a repeated binding label starts no Turn.

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// recordedWorkItems wraps the memory WorkItems: it records the Work Items
// the coordinator creates and the fences of its fenced writes, and fails
// the test when an unfenced Save records a declaration (C2). That a fenced
// write stores nothing once its fence is lost is the conformance suite's
// SaveFenced contract.
type recordedWorkItems struct {
	repository.WorkItems
	t *testing.T

	mutex   sync.Mutex
	created []string
	// derived are the Work Items that Workflows created from another one.
	derived []string
	fences  []execution.TurnAuthority
	// checks counts the outcomes of github_checks activations that Saves
	// recorded.
	checks int
	// corrupted, when set, is the Change Proposal association every read
	// returns, as a stored association damaged outside the repository; a
	// Save that keeps it keeps the stored one.
	corrupted json.RawMessage
}

// corrupt makes the stored Change Proposal association read as raw.
func (items *recordedWorkItems) corrupt(raw json.RawMessage) {
	items.mutex.Lock()
	items.corrupted = bytes.Clone(raw)
	items.mutex.Unlock()
}

// corruption returns the corrupted association, or nil.
func (items *recordedWorkItems) corruption() json.RawMessage {
	items.mutex.Lock()
	defer items.mutex.Unlock()
	return items.corrupted
}

// readAs returns item as reads return it: with the corrupted association,
// if any.
func (items *recordedWorkItems) readAs(item repository.WorkItem, err error) (repository.WorkItem, error) {
	if corrupted := items.corruption(); err == nil && corrupted != nil {
		item.ChangeProposal = bytes.Clone(corrupted)
	}
	return item, err
}

// writeAs returns item as the memory repository stores it: a corrupted
// association it kept is the stored one.
func (items *recordedWorkItems) writeAs(ctx context.Context, item repository.WorkItem) repository.WorkItem {
	if corrupted := items.corruption(); corrupted != nil && bytes.Equal(item.ChangeProposal, corrupted) {
		if stored, err := items.WorkItems.Get(ctx, item.ID); err == nil {
			item = item.Clone()
			item.ChangeProposal = stored.ChangeProposal
		}
	}
	return item
}

func (items *recordedWorkItems) Get(ctx context.Context, id string) (repository.WorkItem, error) {
	return items.readAs(items.WorkItems.Get(ctx, id))
}

func (items *recordedWorkItems) Create(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	created, err := items.WorkItems.Create(ctx, item)
	if err == nil {
		items.mutex.Lock()
		items.created = append(items.created, created.ID)
		items.mutex.Unlock()
	}
	return created, err
}

func (items *recordedWorkItems) CreateFrom(ctx context.Context, creation repository.Creation) (repository.WorkItem, bool, error) {
	item, created, err := items.WorkItems.CreateFrom(ctx, creation)
	if created {
		items.mutex.Lock()
		items.derived = append(items.derived, item.ID)
		items.mutex.Unlock()
	}
	return item, created, err
}

func (items *recordedWorkItems) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	if items.declares(ctx, item) {
		items.t.Errorf("an unfenced Save recorded a declaration on Work Item %s; only the declaring execution's fenced write may (C2)", item.ID)
	}
	items.recordsChecksOutcomes(ctx, item)
	return items.readAs(items.WorkItems.Save(ctx, items.writeAs(ctx, item)))
}

// recordsChecksOutcomes checks the outcomes of github_checks activations
// that item records and the stored Work Item lacks (V4 round 1, N4). Such
// an outcome is no declaration: the coordinator decides it from its own read
// of the checks, with no Turn whose execution could fence the write (Q10).
// It is recorded instead under the claim of the activation's poll, which
// the stored activation holds, with the checks operation of the activation.
func (items *recordedWorkItems) recordsChecksOutcomes(ctx context.Context, item repository.WorkItem) {
	stored, err := items.WorkItems.Get(ctx, item.ID)
	if err != nil {
		return
	}
	held := map[string]*repository.ChecksEvaluation{}
	recorded := map[string]bool{}
	for _, attempt := range stored.Attempts {
		for _, activation := range attempt.Activations {
			held[activation.ID], recorded[activation.ID] = activation.Checks, activation.Outcome != ""
		}
	}
	for _, attempt := range item.Attempts {
		for _, activation := range attempt.Activations {
			if activation.Checks == nil || activation.Outcome == "" || recorded[activation.ID] {
				continue
			}
			items.mutex.Lock()
			items.checks++
			items.mutex.Unlock()
			if activation.OutcomeOperation != "checks-"+activation.ID {
				items.t.Errorf("the outcome %s of github_checks activation %s was recorded under operation %q, want checks-%s",
					activation.Outcome, activation.ID, activation.OutcomeOperation, activation.ID)
			}
			if claim := held[activation.ID]; claim == nil || claim.ClaimedUntil.IsZero() {
				items.t.Errorf("the outcome %s of github_checks activation %s was recorded without the claim of its poll", activation.Outcome, activation.ID)
			}
		}
	}
}

// checksOutcomes returns how many outcomes of github_checks activations
// Saves recorded.
func (items *recordedWorkItems) checksOutcomes() int {
	items.mutex.Lock()
	defer items.mutex.Unlock()
	return items.checks
}

func (items *recordedWorkItems) SaveFenced(ctx context.Context, item repository.WorkItem, fence execution.AuthorityFence) (repository.WorkItem, error) {
	if items.declares(ctx, item) {
		items.mutex.Lock()
		items.fences = append(items.fences, fence.Authority())
		items.mutex.Unlock()
	}
	return items.readAs(items.WorkItems.SaveFenced(ctx, items.writeAs(ctx, item), fence))
}

// declares reports whether item records a declaration that the stored Work
// Item lacks. The outcome of a github_checks activation is no declaration;
// recordsChecksOutcomes checks how it is recorded.
func (items *recordedWorkItems) declares(ctx context.Context, item repository.WorkItem) bool {
	stored, err := items.WorkItems.Get(ctx, item.ID)
	if err != nil {
		return false
	}
	recorded := map[string]bool{}
	for _, attempt := range stored.Attempts {
		for _, activation := range attempt.Activations {
			recorded[activation.ID] = activation.Outcome != ""
		}
	}
	for _, attempt := range item.Attempts {
		for _, activation := range attempt.Activations {
			if activation.Outcome != "" && activation.Checks == nil && !recorded[activation.ID] {
				return true
			}
		}
	}
	return false
}

// declarationFences returns the authorities that fenced the writes of
// declarations.
func (items *recordedWorkItems) declarationFences() []execution.TurnAuthority {
	items.mutex.Lock()
	defer items.mutex.Unlock()
	return slices.Clone(items.fences)
}

// workItem returns the one Work Item the coordinator created.
func (items *recordedWorkItems) workItem(t *testing.T) repository.WorkItem {
	t.Helper()
	items.mutex.Lock()
	created := slices.Clone(items.created)
	items.mutex.Unlock()
	if len(created) != 1 {
		t.Fatalf("created Work Items = %q, want one", created)
	}
	item, err := items.WorkItems.Get(context.Background(), created[0])
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func newRecordedRun(t *testing.T, definitions map[string]string) (*scenario.Run, fakegithub.User, int, *recordedWorkItems) {
	t.Helper()
	repositories := repositorymemory.New()
	items := &recordedWorkItems{WorkItems: repositories.WorkItems, t: t}
	repositories.WorkItems = items
	run := scenario.New(t, scenario.Config{Target: observed(t, repositories), Files: repositoryFiles(definitions)})
	maintainer := run.User(baseline.Maintainer, fakegithub.Write)
	return run, maintainer, run.OpenIssue(maintainer, "Add a greeting", "Add a file with a friendly greeting for new contributors."), items
}

// wantUncompletedAttempt checks the state after an activation that ended
// with an outcome that does not end the Attempt (C5): its one activation
// ENDED with outcome, the Attempt still ACTIVE, nothing projected
// COMPLETED, and a repeated binding label starting no Turn.
func wantUncompletedAttempt(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int, items *recordedWorkItems, outcome string) {
	t.Helper()
	item := items.workItem(t)
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptActive {
		t.Fatalf("Attempts = %+v, want Attempt 1 still ACTIVE", item.Attempts)
	}
	activations := item.Attempts[0].Activations
	if len(activations) != 1 || activations[0].State != repository.ActivationEnded || activations[0].Outcome != outcome {
		t.Errorf("activations = %+v, want one ENDED with outcome %q", activations, outcome)
	}
	if slices.Contains(projectedIssue(t, run.Effects()).Labels, completedLabel) {
		t.Errorf("Issue labels = %q, want no %s", projectedIssue(t, run.Effects()).Labels, completedLabel)
	}
	admissions := len(run.Effects().Admissions)
	run.RemoveLabel(maintainer, issue, bindingLabelX)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	if got := len(run.Effects().Admissions); got != admissions {
		t.Errorf("admissions after a repeated binding label = %d, want %d", got, admissions)
	}
}

// wantNoOutcomeHandoff checks V3's state after an activation that ended
// without an agent-declared outcome (V1 C5, V3 carry-over 1): the Attempt in
// Human Handoff with cause NO_OUTCOME, nothing projected COMPLETED, and a
// repeated binding label starting no Turn.
func wantNoOutcomeHandoff(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int, items *recordedWorkItems) {
	t.Helper()
	attempt := wantHandoff(t, items.workItem(t), repository.HandoffNoOutcome)
	if len(attempt.Activations) != 1 || attempt.Activations[0].Outcome != "" {
		t.Errorf("activations = %+v, want one ENDED without an outcome", attempt.Activations)
	}
	if labels := projectedIssue(t, run.Effects()).Labels; slices.Contains(labels, completedLabel) || !slices.Contains(labels, humanHandoffLabel) {
		t.Errorf("Issue labels = %q, want %s and no %s", labels, humanHandoffLabel, completedLabel)
	}
	admissions := len(run.Effects().Admissions)
	run.RemoveLabel(maintainer, issue, bindingLabelX)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	if got := len(run.Effects().Admissions); got != admissions {
		t.Errorf("admissions after a repeated binding label = %d, want %d", got, admissions)
	}
}

func wantCallTools(t *testing.T, run *scenario.Run, want ...scriptedagent.Call) {
	t.Helper()
	if got := run.AgentCalls(); !slices.Equal(got, want) {
		t.Errorf("agent calls = %+v, want %+v", got, want)
	}
}

// T2: change_proposal_published without a Change Proposal is refused by the
// real evidence adapter, which observes GitHub, never the agent's claim
// (Q5): complete_stage reports a tool error, and the Attempt does not
// complete.
func TestPublishedOutcomeWithoutAChangeProposalIsRefused(t *testing.T) {
	t.Parallel()
	run, maintainer, issue, items := newRecordedRun(t, map[string]string{"x": walkingSkeleton})
	run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	wantCallTools(t, run, scriptedagent.Call{Profile: baseline.Developer, Tool: "complete_stage", Status: scriptedagent.ToolError})
	if pulls := run.Effects().GitHub.PullRequests; len(pulls) != 0 {
		t.Errorf("Pull Requests = %+v, want none", pulls)
	}
	wantNoOutcomeHandoff(t, run, maintainer, issue, items)
}

// T2: when the Change Proposal head moved after the Turn published it, the
// published outcome no longer has its evidence: a human's push is not the
// Turn's verified work (Q5).
func TestPublishedOutcomeAfterTheHeadMovedIsRefused(t *testing.T) {
	t.Parallel()
	run, maintainer, issue, items := newRecordedRun(t, map[string]string{"x": walkingSkeleton})
	scriptProposal(run, scriptedagent.Hook(func(context.Context) error {
		_, err := run.GitHub().PushBranch(maintainer, branch, map[string]string{"greeting.txt": "Hello from a human.\n"})
		return err
	}))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	wantCallTools(t, run,
		scriptedagent.Call{Profile: baseline.Developer, Tool: "publish_changes", Status: scriptedagent.Succeeded},
		scriptedagent.Call{Profile: baseline.Developer, Tool: "open_pr", Status: scriptedagent.Succeeded},
		scriptedagent.Call{Profile: baseline.Developer, Tool: "complete_stage", Status: scriptedagent.ToolError},
	)
	pull := changeProposal(t, run.Effects())
	if heads := developerPushes(run.Effects()); len(heads) != 1 || pull.HeadSHA == heads[0] || pull.State != "open" {
		t.Errorf("Change Proposal = %+v, Developer pushes %q; want it open at the human's head", pull, heads)
	}
	wantNoOutcomeHandoff(t, run, maintainer, issue, items)
}

// T4: an outcome without ends_attempt ends its activation with the outcome
// but not the Attempt (C5).
func TestOutcomeThatDoesNotEndTheAttempt(t *testing.T) {
	t.Parallel()
	run, maintainer, issue, items := newRecordedRun(t, map[string]string{"x": strings.Replace(walkingSkeleton, "ends_attempt: true", "ends_attempt: false", 1)})
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	wantCallTools(t, run, proposalCalls...)
	wantUncompletedAttempt(t, run, maintainer, issue, items, baseline.OutcomePublished)
}

// C3: COMPLETED points at a verified revision: the activation records its
// outcome with the Change Proposal head the evidence verified, the bounded
// summary, and the complete_stage operation, through one write fenced by
// the declaring execution's authority (C2).
func TestCompletedAttemptRecordsItsVerifiedDeclaration(t *testing.T) {
	t.Parallel()
	run, maintainer, issue, items := newRecordedRun(t, map[string]string{"x": walkingSkeleton})
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	wantCompletedWalkingSkeleton(t, run)
	pull := changeProposal(t, run.Effects())
	item := items.workItem(t)
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted || len(item.Attempts[0].Activations) != 1 {
		t.Fatalf("Attempts = %+v, want Attempt 1 COMPLETED with one activation", item.Attempts)
	}
	activation := item.Attempts[0].Activations[0]
	if activation.State != repository.ActivationEnded || activation.Outcome != baseline.OutcomePublished ||
		activation.OutcomeHead != pull.HeadSHA || activation.OutcomeSummary != "Added the greeting." || activation.OutcomeOperation == "" {
		t.Errorf("activation = %+v, want ENDED with published at head %s, its summary, and its operation", activation, pull.HeadSHA)
	}
	fences := items.declarationFences()
	if len(fences) != 1 || fences[0].Key.AgentTurnID == "" || fences[0].Key.AgentSessionID != item.Participants[0].SessionID || fences[0].Key.ExecutionEpoch <= 0 {
		t.Errorf("declaration fences = %+v, want the one execution of the Turn of Session %s", fences, item.Participants[0].SessionID)
	}
}
