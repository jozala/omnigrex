package doctor

import (
	"errors"
	"strings"
	"testing"
)

// codeOwnerOnly makes policy require an approving review from a code owner
// and no count of approving reviews, as a classic protection or a ruleset
// may.
func codeOwnerOnly(policy branchPolicy) branchPolicy {
	if reviews, found := policy.classic["required_pull_request_reviews"].(map[string]any); found {
		reviews["required_approving_review_count"], reviews["require_code_owner_reviews"] = 0, true
	}
	for _, rule := range policy.rules {
		parameters := rule["parameters"].(map[string]any)
		parameters["require_code_owner_review"] = true
	}
	for _, ruleset := range policy.rulesets {
		for _, rule := range ruleset["rules"].([]map[string]any) {
			rule["parameters"].(map[string]any)["require_code_owner_review"] = true
		}
	}
	return policy
}

// A default branch that requires only a code owner's approving review also
// requires an approving review: doctor reports the Developer App's missing
// bypass of it, through classic protection or a ruleset, and reports
// nothing once the App may bypass it (M7-Q74, Q79).
func TestDoctorReportsMissingMergeBypassOfACodeOwnerReview(t *testing.T) {
	for name, tc := range map[string]struct{ missing, accepted branchPolicy }{
		"classic protection": {codeOwnerOnly(classicRequiringApprovals(false)), codeOwnerOnly(classicRequiringApprovals(true))},
		"ruleset":            {codeOwnerOnly(rulesetRequiringApprovals(0, "never")), codeOwnerOnly(rulesetRequiringApprovals(0, "pull_requests_only"))},
	} {
		t.Run(name, func(t *testing.T) {
			err := mergeBypassResult(t, mergeDefinition, tc.missing)
			wantMissingBypass(t, name, err)
			var notice Notice
			if errors.As(err, &notice) && !strings.Contains(string(notice), "an approving review from a code owner") {
				t.Errorf("Notice %q, want it to name the code owner's approving review", notice)
			}
			wantNoBypassReport(t, name+" with the bypass", mergeBypassResult(t, mergeDefinition, tc.accepted))
		})
	}
}
