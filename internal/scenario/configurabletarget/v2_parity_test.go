package configurabletarget_test

// Phase-two V2: review-approve on V2's Workflow, which has no CI gate.
//
// V2 reaches review approval through two chained Stages: the development
// Stage's published outcome emits proposal.published by its omnigrex_event
// action, which activates the review Stage, whose approved outcome of kind
// review_approved ends the Attempt (Q4, Q5). Each Stage shows its
// status indicator while its activation is active (Q19), which reproduces the
// legacy omnigrex:developing and omnigrex:reviewing labels on the Issue.
//
// The legacy flow waits for CI between development and review, and V2's
// Workflow does not. V4's transcript of review-approve, with the CI gate, is
// in v4_parity_test.go.

import (
	"slices"
	"strings"
	"testing"
)

// v2ReviewApprove is the transcript V2 specifies for review-approve after
// baseline.Normalize. The order of Omnigrex label changes within one run of
// consecutive label changes is free (DIVERGENCES entry 6).
const v2ReviewApprove = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:workflow:x"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/w-1 after="commit-1" before="none" branch="omnigrex/w-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/w-1"
  6. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  7. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  8. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="APPROVED"
  9. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  10. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:pr-ready"
  11. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="success" head_sha="commit-1" name="ci" status="completed"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
  2. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-1]
issues:
  #1 open labels=["omnigrex:pr-ready" "omnigrex:workflow:x"]
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/w-1@commit-1 base=main labels=[]
    review omnigrex-reviewer[bot] APPROVED commit-1
check runs:
  commit-1 "ci" completed success
`

// v2Scoped is transcript normalized, with the order of Omnigrex label changes canonical
// within each run of consecutive label changes (DIVERGENCES entry 6).
func v2Scoped(t *testing.T, transcript []byte) []byte {
	t.Helper()
	parts := normalizedParts(t, transcript)
	for start := 0; start < len(parts.mutations); {
		end := start
		for end < len(parts.mutations) && isOmnigrexLabelChange(parts.mutations[end]) {
			end++
		}
		slices.Sort(parts.mutations[start:end])
		start = max(end, start+1)
	}
	return parts.render()
}

func isOmnigrexLabelChange(entry string) bool {
	actor, method, path, _ := mutation(entry)
	if !omnigrexApp.MatchString(actor) {
		return false
	}
	return (method == "POST" && issueLabels.MatchString(path)) ||
		(method == "DELETE" && issueLabels.MatchString(path[:max(strings.LastIndex(path, "/"), 0)]))
}
