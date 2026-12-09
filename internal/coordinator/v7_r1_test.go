package coordinator_test

// Phase-two V7 fix round 1 (correctness I3, integrity G5, and the integrity
// nits on the retry limit's bounds and the fail-closed grant).

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// I3 (red until fix round 1): a prompt that failed for a subscription
// prerequisite (an exhausted quota, rejected credentials, or a provider
// configuration the subscription does not allow) fails again on every
// retry, because nothing about the Turn changes the subscription. It is
// TURN_FAILED and handed off at once, whatever retries the limit allows.
func TestASubscriptionPromptFailureIsNotRetried(t *testing.T) {
	for _, class := range []turnexecution.PromptErrorClassification{
		turnexecution.PromptErrorSubscriptionQuota,
		turnexecution.PromptErrorSubscriptionAuth,
		turnexecution.PromptErrorSubscriptionConfiguration,
	} {
		if !turnexecution.SubscriptionPromptFailure(class) {
			t.Fatalf("%s is no subscription prompt failure", class)
		}
		t.Run(string(class), func(t *testing.T) {
			h := newRetryHarness(t, 3)
			item := h.end(h.bind(h.openIssue()), 1, turnexecution.TechnicalResult{PromptError: class, PromptDiagnostic: "the provider refused the subscription"})
			wantHandedOff(t, item, repository.HandoffTurnFailed)
			if requests := h.turns.submitted(); len(requests) != 1 {
				t.Errorf("submitted Turn requests = %d, want the one, never retried", len(requests))
			}
		})
	}
}

// G5 (pin): a retry continues the operation lineage of the request it
// retries, so the MCP ledger replays the mutations the failed Turn already
// made instead of making them again: each retry names its immediate
// predecessor in RetryOf, and the first request names none.
func TestARetryNamesTheRequestItRetries(t *testing.T) {
	technical := infrastructureEndings["a prompt error"]
	h := newRetryHarness(t, 2)
	first := h.bind(h.openIssue())
	if first.RetryOf != "" {
		t.Errorf("the first Turn request's RetryOf = %q, want none", first.RetryOf)
	}
	h.end(first, 1, technical)
	h.end(h.turns.submitted()[1], 2, technical)
	requests := h.turns.submitted()
	if len(requests) != 3 {
		t.Fatalf("submitted Turn requests = %d, want the first and two retries", len(requests))
	}
	for index := 1; index < len(requests); index++ {
		if requests[index].RetryOf != requests[index-1].ID {
			t.Errorf("retry %d (%s) RetryOf = %q, want the request it retries, %s", index, requests[index].ID, requests[index].RetryOf, requests[index-1].ID)
		}
	}
}

// Nit (pin): New refuses a retry limit outside 0 to 10, the range the
// deployment configuration accepts, and accepts both ends.
func TestNewBoundsTheInfrastructureRetryLimit(t *testing.T) {
	h := newHarness(t)
	for _, limit := range []int{-1, 11} {
		config := h.config
		config.InfrastructureRetryLimit = limit
		if _, err := coordinator.New(config); err == nil {
			t.Errorf("New() accepted the infrastructure retry limit %d", limit)
		}
	}
	for _, limit := range []int{0, 10} {
		config := h.config
		config.InfrastructureRetryLimit = limit
		if _, err := coordinator.New(config); err != nil {
			t.Errorf("New() with the infrastructure retry limit %d error = %v", limit, err)
		}
	}
}

// Nit (pin): a Turn whose frozen grant is not the current Role Policy fails
// its launch prerequisites (T3), and nothing registers its grant even if the
// launch goes on regardless: the application refuses to register
// capabilities whose prerequisites never passed.
func TestATamperedGrantRegistersNothing(t *testing.T) {
	h := newHarness(t)
	request := h.bind(h.openIssue())
	reviewer, _ := h.policies.Lookup(role.Reviewer)
	developer, _ := h.policies.Lookup(role.Developer)
	wider := slices.DeleteFunc(slices.Clone(reviewer.MCPTools), func(tool string) bool { return slices.Contains(developer.MCPTools, tool) })
	if len(wider) == 0 {
		t.Fatal("the Reviewer Role Policy has no tool the Developer's lacks")
	}
	tampered := request
	tampered.Capabilities = append(slices.Clone(request.Capabilities), wider[0])
	application, err := h.coordinator.BindTurn(h.claimed(tampered))
	if err != nil {
		t.Fatalf("BindTurn() error = %v", err)
	}
	if _, err := application.Prerequisites(t.Context(), func(string) {}); !errors.Is(err, turnexecution.ErrPrerequisiteConflict) {
		t.Fatalf("Prerequisites() error = %v, want ErrPrerequisiteConflict", err)
	}
	intent, err := application.Launch(t.Context())
	if err != nil {
		return
	}
	registration, err := intent.Hooks.RegisterCapabilities(time.Now().Add(time.Hour))
	if err == nil {
		t.Error("RegisterCapabilities() of a grant whose prerequisites failed succeeded")
	}
	if h.gateway.Revoke(registration.Registration) {
		t.Error("RegisterCapabilities() registered a grant that is not the Role Policy")
	}
}
