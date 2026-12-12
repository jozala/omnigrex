package coordinator_test

// Phase-two slice V6 after merging V3: a Human Handoff of an Attempt whose
// activation waits for a human answer closes the open wait (decision 0076,
// Q12). No Workflow reaches this today: a waiting activation is the
// Attempt's one active activation, its Turn's submission is done, and no
// event or effect is queued behind it, so neither an exhausted limit, nor a
// failed effect, nor another activation's Turn can hand the Attempt off
// while it waits. The test therefore queues an effect behind the wait in
// the repository, as a later slice's effects would be, and lets it fail for
// good.

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// An effect of the waiting activation that fails for good moves the Attempt
// to Human Handoff with cause EFFECT_FAILED, which ends the activation and
// closes its open wait in the same write; the projection then shows the
// Human Handoff label and removes the waiting label. The closed wait is
// never continued: an answer is not admitted, and the effect worker, even
// when it is told the Work Item is answered and the Participant has pending
// input, saves nothing and submits no Turn. Kills: a handoff that does not
// close the wait (its write is invalid, so the Attempt never leaves ACTIVE),
// and a resumption of a wait that a handoff closed.
func TestAHandoffClosesTheOpenWaitOfItsActivation(t *testing.T) {
	const (
		label = "work:published"
		// The Definition declares its waiting and Human Handoff indicators
		// (V12, Q31, Q32).
		waitingLabel = "omnigrex:waiting-for-input"
	)
	h := newHarness(t)
	h.commitWorkflow(strings.Replace(walkingSkeleton, "version: 1\n", "version: 1\nstates:\n  human_handoff: {github_label: "+humanHandoffLabel+"}\n  waiting_for_input: {github_label: "+waitingLabel+"}\n", 1))
	item, request := h.waitingWorkItem()
	turn, err := coordinator.DecodeTurn(request.Intent)
	if err != nil {
		t.Fatal(err)
	}
	subject, err := githubprovider.DecodeSubject(turn.Subject)
	if err != nil {
		t.Fatal(err)
	}
	number := int(subject.Issue.Number)
	h.labelAsApp(scenario.DeveloperApp, number, waitingLabel)
	ctx := context.Background()
	activation := item.Attempts[0].Activations[0]
	item.Effects = append(item.Effects, repository.Effect{
		ID: activation.ID + ":queued:0", Attempt: 1, Activation: activation.ID,
		Kind: "github_label_add", Value: label, State: repository.EffectPending, Tries: 7,
	})
	if _, err := h.config.Core.Repositories.WorkItems.Save(ctx, item); err != nil {
		t.Fatalf("queue the effect behind the wait: %v", err)
	}
	h.github.InjectFault(fakegithub.Fault{
		Method: http.MethodPost, Path: fmt.Sprintf("/repos/%s/%s/issues/%d/labels", owner, name, number), Body: label, Status: http.StatusBadGateway, Times: -1,
	})
	submitted := len(h.turns.submitted())

	for range 3 {
		if _, err := h.coordinator.ProcessEffects(ctx); err != nil {
			t.Fatalf("ProcessEffects() error = %v", err)
		}
	}
	stored, err := h.config.Core.Repositories.WorkItems.Get(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	attempt := stored.Attempts[0]
	if attempt.State != repository.AttemptHumanHandoff || attempt.Handoff == nil || attempt.Handoff.Cause != repository.HandoffEffectFailed ||
		attempt.Handoff.Effect != activation.ID+":queued:0" || attempt.Handoff.Activation != activation.ID {
		t.Fatalf("Attempt = %+v with Handoff %+v, want HUMAN_HANDOFF for the FAILED effect of %s", attempt, attempt.Handoff, activation.ID)
	}
	if attempt.Activations[0].State != repository.ActivationEnded || attempt.Activations[0].TurnRequestID != request.ID {
		t.Errorf("activation = %+v, want it ENDED with the Turn request that began the wait", attempt.Activations[0])
	}
	if len(stored.Waits) != 1 || !stored.Waits[0].Closed || stored.Waits[0].Continuation != "" {
		t.Errorf("Waits = %+v, want the one wait closed without a continuation", stored.Waits)
	}
	labels := issueLabels(t, h, number)
	if slices.Contains(labels, waitingLabel) || !slices.Contains(labels, humanHandoffLabel) {
		t.Errorf("Issue labels = %q, want %s and no %s", labels, humanHandoffLabel, waitingLabel)
	}

	receipt, err := h.config.Core.Repositories.Collaboration.AdmitHumanInput(ctx, collaboration.HumanInput{
		WorkItemID: item.ID, Command: collaboration.Command{Kind: "answer", Target: "R1", Body: "Use English."}, At: time.Now(),
		Actor: collaboration.Actor{ID: "alice", Name: "alice"}, Source: collaboration.Source{Channel: "github_issue_comment", ID: "4101"},
	})
	if err != nil || receipt.ResponseID != "" || receipt.ID != "" {
		t.Errorf("AdmitHumanInput() during Human Handoff = %+v, %v, want the zero Receipt", receipt, err)
	}

	items := &answeredWorkItems{WorkItems: h.config.Core.Repositories.WorkItems, answered: item.ID}
	config := h.config
	config.Core.Repositories.WorkItems = items
	config.Core.Repositories.Collaboration = pendingCollaboration{Collaboration: h.config.Core.Repositories.Collaboration, workItem: item.ID, participant: activation.Participant}
	worker, err := compose(config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := worker.ProcessEffects(ctx); err != nil {
		t.Errorf("ProcessEffects() error = %v, want the closed wait left alone", err)
	}
	if saves := items.savesOfAnswered(); saves != 0 {
		t.Errorf("Work Item saves = %d, want none: a closed wait is never continued", saves)
	}
	if got := len(h.turns.submitted()); got != submitted {
		t.Errorf("submitted Turn requests = %d, want still %d", got, submitted)
	}
}

func issueLabels(t *testing.T, h *harness, number int) []string {
	t.Helper()
	for _, issue := range h.github.Projection().Issues {
		if issue.Number == number {
			return issue.Labels
		}
	}
	t.Fatalf("no Issue #%d", number)
	return nil
}
