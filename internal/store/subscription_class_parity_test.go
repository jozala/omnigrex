package store

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/turnexecution"
)

// promptErrorClassifications is every prompt error classification of the
// platform contract.
var promptErrorClassifications = []turnexecution.PromptErrorClassification{
	turnexecution.PromptErrorDeadline, turnexecution.PromptErrorCancellation,
	turnexecution.PromptErrorFailure, turnexecution.PromptErrorInvalidResponse,
	turnexecution.PromptErrorSubscriptionQuota, turnexecution.PromptErrorSubscriptionAuth,
	turnexecution.PromptErrorSubscriptionConfiguration,
}

// TestSubscriptionPrerequisiteClassesAgreeAcrossSQLAndGo pins that the
// subscription prerequisite classes excluded from prompt activity in SQL
// (agentTurnPromptActivitySQL, read by the terminal capture requirement and
// the never-started proof) are exactly the classes the Go evidence close and
// the platform treat as early-prerequisite evidence. A class the SQL omits
// would demand a terminal capture of a Turn whose prompt never ran; a class
// only the SQL lists would exempt a Turn whose prompt ran.
func TestSubscriptionPrerequisiteClassesAgreeAcrossSQLAndGo(t *testing.T) {
	match := regexp.MustCompile(`prompt_error_class, ''\) NOT IN \(([^)]*)\)`).FindStringSubmatch(agentTurnPromptActivitySQL)
	if match == nil {
		t.Fatalf("agentTurnPromptActivitySQL has no subscription class exclusion:\n%s", agentTurnPromptActivitySQL)
	}
	var inSQL []string
	for _, literal := range strings.Split(match[1], ",") {
		inSQL = append(inSQL, strings.Trim(strings.TrimSpace(literal), "'"))
	}
	var subscription []string
	for _, class := range promptErrorClassifications {
		platform := turnexecution.SubscriptionPromptFailure(class)
		if store := subscriptionPrerequisiteClass(string(class)); store != platform {
			t.Errorf("subscriptionPrerequisiteClass(%s) = %t, turnexecution.SubscriptionPromptFailure = %t", class, store, platform)
		}
		if !validPromptErrorClass(string(class)) || !validAgentTurnPromptEvidence("", string(class)) {
			t.Errorf("classification %s is not valid published or prompt evidence", class)
		}
		if platform {
			subscription = append(subscription, string(class))
		}
	}
	slices.Sort(inSQL)
	slices.Sort(subscription)
	if !slices.Equal(inSQL, subscription) {
		t.Fatalf("SQL subscription classes = %v, Go subscription classes = %v, want one set", inSQL, subscription)
	}
	for _, unknown := range []string{"", "SUBSCRIPTION", "subscription_quota", "SUBSCRIPTION_OTHER"} {
		if subscriptionPrerequisiteClass(unknown) || turnexecution.SubscriptionPromptFailure(turnexecution.PromptErrorClassification(unknown)) {
			t.Errorf("unknown class %q is treated as a subscription prerequisite", unknown)
		}
	}
}
