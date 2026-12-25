package coordinator_test

// Phase-two slice V6 review fix round 1: the wait's reconciliation (J5,
// guard) and the resumption of waiting activations by the effect worker
// (N1 and N2, red).

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// clarifyingSkeleton is the walking skeleton whose development Stage may
// wait for a human answer.
var clarifyingSkeleton = walkingSkeleton + "      needs_input:\n        kind: needs_human_input\n"

// bindAnother binds Issue number to Workflow x as the maintainer and
// returns the Turn request submitted last, beside any earlier ones.
func (h *harness) bindAnother(number int) turnexecution.TurnRequest {
	h.t.Helper()
	delivery := h.labelAsUser(h.maintainer, number, "omnigrex:workflow:x")
	if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
		h.t.Fatalf("Complete() error = %v", err)
	}
	requests := h.turns.submitted()
	if len(requests) == 0 {
		h.t.Fatal("no Turn request submitted")
	}
	return requests[len(requests)-1]
}

// waitingWorkItem binds a new Issue and records that its development
// activation waits, as settlement records a needs_input declaration of
// the Turn request: the declaration moves from the activation to its wait.
func (h *harness) waitingWorkItem() (repository.WorkItem, turnexecution.TurnRequest) {
	h.t.Helper()
	request := h.bindAnother(h.openIssue())
	turn, err := coordinator.DecodeTurn(request.Intent)
	if err != nil {
		h.t.Fatal(err)
	}
	ctx := context.Background()
	items := h.config.Core.Repositories.WorkItems
	item, err := items.Get(ctx, turn.WorkItem)
	if err != nil {
		h.t.Fatal(err)
	}
	activation := &item.Attempts[0].Activations[0]
	activation.Outcome, activation.OutcomeSummary, activation.OutcomeOperation = "needs_input", "Which greeting?", "operation-ask-"+turn.WorkItem
	item.DeclaredAt = time.Now()
	if item, err = items.Save(ctx, item); err != nil {
		h.t.Fatal(err)
	}
	activation = &item.Attempts[0].Activations[0]
	wait := repository.Wait{
		Activation: activation.ID, TurnRequestID: request.ID, AgentTurn: "turn-" + request.ID,
		Outcome: activation.Outcome, Summary: activation.OutcomeSummary, Operation: activation.OutcomeOperation,
	}
	activation.Outcome, activation.OutcomeSummary, activation.OutcomeOperation = "", "", ""
	item.Waits = append(item.Waits, wait)
	if item, err = items.Save(ctx, item); err != nil {
		h.t.Fatal(err)
	}
	return item, request
}

// J5 (guard): complete_stage(needs_input) recorded the declaration on its
// activation, and settlement moved it to the wait it began. Recovery
// reconciling the operation afterwards finds it in the wait: it is FOUND
// with the result its execution returned, not DEFINITELY_FAILED, which
// would let the agent declare again on an activation that already waits.
// Kills: removing the wait branch of the coordinator's recorded().
func TestReconcileFindsANeedsInputDeclarationAfterItsWaitBegan(t *testing.T) {
	h := newHarness(t)
	if _, err := h.github.CommitDefaultBranch(h.maintainer, map[string]string{".omnigrex/workflows/x.yaml": clarifyingSkeleton}); err != nil {
		t.Fatal(err)
	}
	request := h.bind(h.openIssue())
	claimed := h.claimed(request)
	ledger := newRecordingLedger(claimed.Ledger.Authority())
	claimed.Ledger = ledger
	hooks, err := h.launch(claimed)
	if err != nil {
		t.Fatal(err)
	}
	registered, err := hooks.RegisterCapabilities(time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("RegisterCapabilities() error = %v", err)
	}
	t.Cleanup(func() { h.gateway.Revoke(registered.Registration) })
	turn := &liveTurn{h: h, ledger: ledger, registration: registered.Registration, grant: registered.Grant, claimed: claimed}
	turn.post(t, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+mcp.ProtocolVersion+`","capabilities":{},"clientInfo":{"name":"coordinator-test","version":"1.0.0"}}}`, http.StatusOK)
	turn.post(t, mcp.ProtocolVersion, `{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`, http.StatusAccepted)
	decoded, err := coordinator.DecodeTurn(request.Intent)
	if err != nil {
		t.Fatal(err)
	}
	turn.workItem = decoded.WorkItem

	// The Turn asked: its round is published, as request_clarification
	// leaves it.
	ctx := context.Background()
	round, err := h.config.Core.Repositories.Collaboration.Request(ctx, ledger, turn.workItem, "operation-ask", "", []collaboration.Question{{ID: "question-1", Body: "Which greeting?"}}, nil)
	if err != nil {
		t.Fatalf("Request() error = %v", err)
	}
	if err := h.config.Core.Repositories.Collaboration.ConfirmPublication(ctx, turn.workItem, round.ID, collaboration.Source{Channel: "github_issue_comment", ID: "4001"}); err != nil {
		t.Fatalf("ConfirmPublication() error = %v", err)
	}
	if text, failed := turn.call(t, completestage.ToolName, "declare-wait", map[string]any{"outcome": "needs_input", "summary": "Which greeting?"}); failed {
		t.Fatalf("complete_stage(needs_input) failed: %s", text)
	}
	executed := ledger.reservation(t, "declare-wait")
	if executed.State != mcp.MutationSucceeded {
		t.Fatalf("declare-wait = %+v, want it SUCCEEDED", executed)
	}

	// Settlement: the declaration moves from the activation to its wait.
	item, err := h.workItems.WorkItems.Get(ctx, turn.workItem)
	if err != nil {
		t.Fatal(err)
	}
	activation := &item.Attempts[0].Activations[0]
	if activation.Outcome != "needs_input" || activation.OutcomeOperation != executed.ID {
		t.Fatalf("activation = %+v, want needs_input recorded by reservation %s", *activation, executed.ID)
	}
	item.Waits = append(item.Waits, repository.Wait{
		Activation: activation.ID, TurnRequestID: request.ID, AgentTurn: claimed.Key.AgentTurnID,
		Outcome: activation.Outcome, Summary: activation.OutcomeSummary, Operation: activation.OutcomeOperation,
	})
	activation.Outcome, activation.OutcomeSummary, activation.OutcomeOperation = "", "", ""
	if _, err := h.workItems.WorkItems.Save(ctx, item); err != nil {
		t.Fatalf("settle the wait: %v", err)
	}

	reconciliation, err := turn.reconcile(t, "declare-wait")
	if err != nil || reconciliation.Disposition != mcp.ReconciliationFound || reconciliation.LastError != "" {
		t.Fatalf("ReconcileMutation() = %+v, %v, want FOUND from the wait", reconciliation, err)
	}
	if !equalJSON(t, reconciliation.Result, executed.Result) {
		t.Errorf("reconciled result = %s, want the executed result %s", reconciliation.Result, executed.Result)
	}
}

// answeredWorkItems reports one Work Item as answered on every call, as the
// repository does while its pending human input is not delivered, and
// optionally serves a view of it that the repository's validation would
// never store. It counts the saves of that Work Item.
type answeredWorkItems struct {
	repository.WorkItems
	answered string
	view     func(repository.WorkItem) repository.WorkItem

	mutex sync.Mutex
	saves int
}

func (items *answeredWorkItems) Answered(context.Context, int) ([]string, error) {
	return []string{items.answered}, nil
}

func (items *answeredWorkItems) Get(ctx context.Context, id string) (repository.WorkItem, error) {
	item, err := items.WorkItems.Get(ctx, id)
	if err == nil && id == items.answered && items.view != nil {
		item = items.view(item)
	}
	return item, err
}

func (items *answeredWorkItems) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	if item.ID == items.answered {
		items.mutex.Lock()
		items.saves++
		items.mutex.Unlock()
	}
	return items.WorkItems.Save(ctx, item)
}

func (items *answeredWorkItems) savesOfAnswered() int {
	items.mutex.Lock()
	defer items.mutex.Unlock()
	return items.saves
}

// pendingCollaboration holds accepted, undelivered human input for the
// Participant of one Work Item, or fails to read that Work Item's
// collaboration.
type pendingCollaboration struct {
	repository.Collaboration
	workItem, participant string
	unreadable            bool
}

var errUnreadableCollaboration = errors.New("the collaboration store is unavailable")

func (collaborations pendingCollaboration) Get(ctx context.Context, workItem string) (collaboration.State, error) {
	if workItem != collaborations.workItem {
		return collaborations.Collaboration.Get(ctx, workItem)
	}
	if collaborations.unreadable {
		return collaboration.State{}, errUnreadableCollaboration
	}
	state, err := collaborations.Collaboration.Get(ctx, workItem)
	if err != nil {
		return state, err
	}
	state.Inputs = append(state.Inputs, collaboration.Input{
		Reference: "A1", ID: "input-1", Kind: "steer", Body: "Use English.", ParticipantID: collaborations.participant,
		Actor: collaboration.Actor{ID: "alice"}, Source: collaboration.Source{Channel: "github_issue_comment", ID: "4002"}, AcceptedAt: time.Now(),
	})
	return state, nil
}

// N2 (red): the effect worker resumes only a waiting activation of an
// ACTIVE Attempt. A Work Item whose Attempt is no longer ACTIVE (here
// COMPLETED, beside an activation left waiting) is not continued with the
// pending input: the worker saves nothing for it and reports no error.
func TestTheEffectWorkerResumesOnlyAnActiveAttempt(t *testing.T) {
	h := newHarness(t)
	item, _ := h.waitingWorkItem()
	items := &answeredWorkItems{WorkItems: h.config.Core.Repositories.WorkItems, answered: item.ID, view: func(item repository.WorkItem) repository.WorkItem {
		item = item.Clone()
		for index := range item.Attempts {
			item.Attempts[index].State = repository.AttemptCompleted
		}
		return item
	}}
	config := h.config
	config.Core.Repositories.WorkItems = items
	config.Core.Repositories.Collaboration = pendingCollaboration{Collaboration: h.config.Core.Repositories.Collaboration, workItem: item.ID, participant: item.Attempts[0].Activations[0].Participant}
	worker, err := compose(config)
	if err != nil {
		t.Fatal(err)
	}
	submitted := len(h.turns.submitted())

	if _, err := worker.ProcessEffects(context.Background()); err != nil {
		t.Errorf("ProcessEffects() error = %v, want the COMPLETED Attempt's wait left alone", err)
	}
	if saves := items.savesOfAnswered(); saves != 0 {
		t.Errorf("Work Item saves = %d, want none: a COMPLETED Attempt's activation is never continued", saves)
	}
	stored, err := h.config.Core.Repositories.WorkItems.Get(context.Background(), item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(stored.Waits, repository.Wait.Open) {
		t.Errorf("Waits = %+v, want the wait still open", stored.Waits)
	}
	if got := len(h.turns.submitted()); got != submitted {
		t.Errorf("submitted Turn requests = %d, want still %d", got, submitted)
	}
}

// N1 (red): a Work Item whose resumption keeps failing does not starve the
// due effects of other Work Items. Work Item A waits with pending human
// input, but reading its collaboration fails on every try; Work Item B has
// a due label effect. Within a few runs of the effect worker, B's effect is
// done and its label is on B's Issue, whatever the worker reports for A.
func TestAFailingResumptionDoesNotStarveOtherWorkItemsEffects(t *testing.T) {
	const label = "work:fairly-processed"
	h := newHarness(t)
	waiting, _ := h.waitingWorkItem()

	request := h.bindAnother(h.openIssue())
	other, err := coordinator.DecodeTurn(request.Intent)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	item, err := h.config.Core.Repositories.WorkItems.Get(ctx, other.WorkItem)
	if err != nil {
		t.Fatal(err)
	}
	item.Effects = append(item.Effects, repository.Effect{
		ID: other.Activation + ":fairness:0", Attempt: 1, Activation: other.Activation,
		Kind: "github_label_add", Value: label, State: repository.EffectPending,
	})
	if _, err := h.config.Core.Repositories.WorkItems.Save(ctx, item); err != nil {
		t.Fatalf("queue the label effect: %v", err)
	}

	config := h.config
	config.Core.Repositories.WorkItems = &answeredWorkItems{WorkItems: h.config.Core.Repositories.WorkItems, answered: waiting.ID}
	config.Core.Repositories.Collaboration = pendingCollaboration{Collaboration: h.config.Core.Repositories.Collaboration, workItem: waiting.ID, unreadable: true}
	worker, err := compose(config)
	if err != nil {
		t.Fatal(err)
	}
	var failures []string
	for range 10 {
		if _, err := worker.ProcessEffects(ctx); err != nil {
			failures = append(failures, err.Error())
		}
	}

	stored, err := h.config.Core.Repositories.WorkItems.Get(ctx, other.WorkItem)
	if err != nil {
		t.Fatal(err)
	}
	index := slices.IndexFunc(stored.Effects, func(effect repository.Effect) bool { return effect.Kind == "github_label_add" && effect.Value == label })
	if index < 0 || stored.Effects[index].State != repository.EffectDone {
		t.Errorf("Work Item B's label effect = %+v after ten runs, want it DONE; the worker reported:\n  %s", stored.Effects, strings.Join(failures, "\n  "))
	}
}
