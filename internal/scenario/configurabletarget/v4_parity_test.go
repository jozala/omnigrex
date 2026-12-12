package configurabletarget_test

// Phase-two V4: the CI baselines ci-pass-then-review, ci-fail-repair-limit,
// and ci-timeout, and review-approve, compared with their legacy goldens
// under the reviewed scope rules of V4 (v4_parity_rules_test.go), as V3's
// baselines are in v3_parity_test.go.
//
// V4 reaches them through v4Workflow's CI gate: ci waits for the check run
// ci on the Change Proposal head, passed starts review, failed starts
// ci_fix, at most three times per Attempt, and the deadline of 60 minutes
// hands off. v4Setup's Definition declares COMPLETED omnigrex:pr-ready and
// Human Handoff omnigrex:needs-human (legacyStates, V12), and ci's status
// label is the legacy wait label omnigrex:waiting-for-ci, so the Issue's
// labels compare exactly,
// and so does the CI gate's ordering: the check runs are compared in place,
// which removes V2's and V3's scope rule for the CI gate (V4 carry-over 4).
//
// Golden side:
//
//   - Binding label (DIVERGENCES entry 1).
//   - Stage names (entry 4): the legacy implementation Stage is development
//     the first time and ci_fix after a CI failure.
//   - State labels on the Change Proposal (entry 6), including the wait
//     label, which the legacy coordinator mirrors there.
//   - Comments (entry 11), except the Human Handoff comment on the Issue,
//     which V4 posts through v4Workflow's on_handoff comment.
//   - The review label during the CI wait (entry 9): the legacy coordinator
//     waits for CI inside its review Stage, so it shows omnigrex:reviewing
//     from the Developer's handoff on, beside the wait label; V4's review
//     Stage starts only once ci passed. reviewingDuringTheCIWait moves the
//     legacy addition to the end of the wait, or drops it with its removal
//     when CI failed or timed out.
//   - V4 scope, the fix Turn's status label (ci-fail-repair-limit only): the
//     legacy coordinator shows omnigrex:developing while a Developer Turn
//     repairs CI, and ci_fix has no status label, as review_fix has none in
//     V3; the template presents a fix with development's shared status
//     omnigrex:developing (V12 fix round 1).
//
// Replay side:
//
//   - Binding label (entry 1).
//   - CI result as a Turn input (entry 16): the event input of the review
//     and ci_fix admissions, ci.passed or ci.failed from ci, is not
//     compared; ci-timeout admits neither.
//
// Within each run of consecutive Omnigrex label changes and Omnigrex
// comments, their order is canonical on both sides (entry 6).

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/baseline"
)

// v4ReviewApprove is the transcript V4 specifies for review-approve after
// baseline.Normalize.
const v4ReviewApprove = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:workflow:x"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-1" before="none" branch="omnigrex/issue-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/issue-1"
  6. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-ci"
  7. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  8. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="success" head_sha="commit-1" name="ci" status="completed"
  9. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-ci labels="omnigrex:waiting-for-ci"
  10. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  11. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="APPROVED"
  12. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  13. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:pr-ready"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
  2. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-1, event ci.passed from ci at commit-1]
issues:
  #1 open labels=["omnigrex:pr-ready" "omnigrex:workflow:x"]
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-1 base=main labels=[]
    review omnigrex-reviewer[bot] APPROVED commit-1
check runs:
  commit-1 "ci" completed success
`

// scopedReviewApprove is what both sides of review-approve compare as
// under the V4 scope rules.
const scopedReviewApprove = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="<binding label>"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-1" before="none" branch="omnigrex/issue-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/issue-1"
  6. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  7. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-ci"
  8. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="success" head_sha="commit-1" name="ci" status="completed"
  9. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-ci labels="omnigrex:waiting-for-ci"
  10. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  11. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="APPROVED"
  12. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  13. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:pr-ready"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
  2. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-1]
issues:
  #1 open labels=["omnigrex:pr-ready"]
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-1 base=main labels=[]
    review omnigrex-reviewer[bot] APPROVED commit-1
check runs:
  commit-1 "ci" completed success
`

// v4CIPassThenReview is the transcript V4 specifies for ci-pass-then-review after
// baseline.Normalize.
const v4CIPassThenReview = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:workflow:x"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-1" before="none" branch="omnigrex/issue-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/issue-1"
  6. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-ci"
  7. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  8. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="" head_sha="commit-1" name="ci" status="in_progress"
  9. github-actions[bot] PATCH /repos/acme/widgets/check-runs conclusion="success" head_sha="commit-1" name="ci" status="completed"
  10. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-ci labels="omnigrex:waiting-for-ci"
  11. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  12. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="APPROVED"
  13. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  14. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:pr-ready"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
  2. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-1, event ci.passed from ci at commit-1]
issues:
  #1 open labels=["omnigrex:pr-ready" "omnigrex:workflow:x"]
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-1 base=main labels=[]
    review omnigrex-reviewer[bot] APPROVED commit-1
check runs:
  commit-1 "ci" completed success
`

// scopedCIPassThenReview is what both sides of ci-pass-then-review compare as
// under the V4 scope rules.
const scopedCIPassThenReview = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="<binding label>"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-1" before="none" branch="omnigrex/issue-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/issue-1"
  6. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  7. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-ci"
  8. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="" head_sha="commit-1" name="ci" status="in_progress"
  9. github-actions[bot] PATCH /repos/acme/widgets/check-runs conclusion="success" head_sha="commit-1" name="ci" status="completed"
  10. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-ci labels="omnigrex:waiting-for-ci"
  11. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  12. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="APPROVED"
  13. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  14. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:pr-ready"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
  2. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-1]
issues:
  #1 open labels=["omnigrex:pr-ready"]
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-1 base=main labels=[]
    review omnigrex-reviewer[bot] APPROVED commit-1
check runs:
  commit-1 "ci" completed success
`

// v4CIFailRepairLimit is the transcript V4 specifies for ci-fail-repair-limit after
// baseline.Normalize.
const v4CIFailRepairLimit = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:workflow:x"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-1" before="none" branch="omnigrex/issue-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/issue-1"
  6. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-ci"
  7. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  8. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="failure" head_sha="commit-1" name="ci" status="completed"
  9. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-ci labels="omnigrex:waiting-for-ci"
  10. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-2" before="commit-1" branch="omnigrex/issue-1"
  11. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-ci"
  12. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="failure" head_sha="commit-2" name="ci" status="completed"
  13. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-ci labels="omnigrex:waiting-for-ci"
  14. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-3" before="commit-2" branch="omnigrex/issue-1"
  15. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-ci"
  16. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="failure" head_sha="commit-3" name="ci" status="completed"
  17. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-ci labels="omnigrex:waiting-for-ci"
  18. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-4" before="commit-3" branch="omnigrex/issue-1"
  19. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-ci"
  20. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="failure" head_sha="commit-4" name="ci" status="completed"
  21. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-ci labels="omnigrex:waiting-for-ci"
  22. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:needs-human"
  23. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class="omnigrex"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
  2. profile=developer role=DEVELOPER stage=ci_fix inputs=[issue #1, pull_request #2 at commit-1, event ci.failed from ci at commit-1]
  3. profile=developer role=DEVELOPER stage=ci_fix inputs=[issue #1, pull_request #2 at commit-2, event ci.failed from ci at commit-2]
  4. profile=developer role=DEVELOPER stage=ci_fix inputs=[issue #1, pull_request #2 at commit-3, event ci.failed from ci at commit-3]
issues:
  #1 open labels=["omnigrex:needs-human" "omnigrex:workflow:x"]
    comment omnigrex-developer[bot] omnigrex
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-4 base=main labels=[]
check runs:
  commit-1 "ci" completed failure
  commit-2 "ci" completed failure
  commit-3 "ci" completed failure
  commit-4 "ci" completed failure
`

// scopedCIFailRepairLimit is what both sides of ci-fail-repair-limit compare as
// under the V4 scope rules.
const scopedCIFailRepairLimit = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="<binding label>"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-1" before="none" branch="omnigrex/issue-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/issue-1"
  6. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  7. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-ci"
  8. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="failure" head_sha="commit-1" name="ci" status="completed"
  9. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-ci labels="omnigrex:waiting-for-ci"
  10. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-2" before="commit-1" branch="omnigrex/issue-1"
  11. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-ci"
  12. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="failure" head_sha="commit-2" name="ci" status="completed"
  13. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-ci labels="omnigrex:waiting-for-ci"
  14. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-3" before="commit-2" branch="omnigrex/issue-1"
  15. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-ci"
  16. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="failure" head_sha="commit-3" name="ci" status="completed"
  17. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-ci labels="omnigrex:waiting-for-ci"
  18. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-4" before="commit-3" branch="omnigrex/issue-1"
  19. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-ci"
  20. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="failure" head_sha="commit-4" name="ci" status="completed"
  21. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-ci labels="omnigrex:waiting-for-ci"
  22. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class="omnigrex"
  23. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:needs-human"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
  2. profile=developer role=DEVELOPER stage=ci_fix inputs=[issue #1, pull_request #2 at commit-1]
  3. profile=developer role=DEVELOPER stage=ci_fix inputs=[issue #1, pull_request #2 at commit-2]
  4. profile=developer role=DEVELOPER stage=ci_fix inputs=[issue #1, pull_request #2 at commit-3]
issues:
  #1 open labels=["omnigrex:needs-human"]
    comment omnigrex-developer[bot] omnigrex
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-4 base=main labels=[]
check runs:
  commit-1 "ci" completed failure
  commit-2 "ci" completed failure
  commit-3 "ci" completed failure
  commit-4 "ci" completed failure
`

// v4CITimeout is the transcript V4 specifies for ci-timeout after
// baseline.Normalize.
const v4CITimeout = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:workflow:x"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-1" before="none" branch="omnigrex/issue-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/issue-1"
  6. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-ci"
  7. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  8. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="" head_sha="commit-1" name="ci" status="in_progress"
  9. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-ci labels="omnigrex:waiting-for-ci"
  10. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:needs-human"
  11. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class="omnigrex"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
issues:
  #1 open labels=["omnigrex:needs-human" "omnigrex:workflow:x"]
    comment omnigrex-developer[bot] omnigrex
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-1 base=main labels=[]
check runs:
  commit-1 "ci" in_progress 
`

// scopedCITimeout is what both sides of ci-timeout compare as
// under the V4 scope rules.
const scopedCITimeout = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="<binding label>"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-1" before="none" branch="omnigrex/issue-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/issue-1"
  6. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  7. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-ci"
  8. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="" head_sha="commit-1" name="ci" status="in_progress"
  9. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-ci labels="omnigrex:waiting-for-ci"
  10. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class="omnigrex"
  11. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:needs-human"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
issues:
  #1 open labels=["omnigrex:needs-human"]
    comment omnigrex-developer[bot] omnigrex
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-1 base=main labels=[]
check runs:
  commit-1 "ci" in_progress 
`

var v4Baselines = map[string]struct{ specified, scoped string }{
	"review-approve":       {v4ReviewApprove, scopedReviewApprove},
	"ci-pass-then-review":  {v4CIPassThenReview, scopedCIPassThenReview},
	"ci-fail-repair-limit": {v4CIFailRepairLimit, scopedCIFailRepairLimit},
	"ci-timeout":           {v4CITimeout, scopedCITimeout},
}

func compareV4WithLegacyGolden(t *testing.T, name string, replay []byte) {
	t.Helper()
	want := v3Scoped(t, "golden "+name, readGolden(t, name), v4GoldenRules(name))
	got := v3Scoped(t, "V4 replay", replay, v4ReplayRules(name))
	if !bytes.Equal(got, want) {
		t.Errorf("V4 replay of %s differs from its legacy golden under the reviewed scope rules\n--- scoped golden\n%s+++ scoped replay\n%s\nraw replay:\n%s", name, want, got, replay)
	}
}

func TestV4ScopeRulesOnTheGoldens(t *testing.T) {
	t.Parallel()
	for name, expected := range v4Baselines {
		if got := v3Scoped(t, "golden "+name, readGolden(t, name), v4GoldenRules(name)); string(got) != expected.scoped {
			t.Errorf("scoped golden %s:\n%s\nwant:\n%s", name, got, expected.scoped)
		}
	}
}

func TestV4ScopeRulesAcceptTheSpecifiedV4Transcripts(t *testing.T) {
	t.Parallel()
	for name, expected := range v4Baselines {
		if got := v3Scoped(t, "V4 transcript "+name, []byte(expected.specified), v4ReplayRules(name)); string(got) != expected.scoped {
			t.Errorf("scoped V4 transcript %s:\n%s\nwant:\n%s", name, got, expected.scoped)
		}
	}
}

// The CI gate's ordering is compared exactly: no V4 rule drops or moves a
// check run, on either side (V4 carry-over 4).
func TestV4ScopeRulesKeepTheCheckRuns(t *testing.T) {
	t.Parallel()
	for name, expected := range v4Baselines {
		golden := parseTranscript(t, baseline.Normalize(readGolden(t, name)))
		scoped := parseTranscript(t, []byte(expected.scoped))
		if !slices.Equal(checkRunEntries(golden), checkRunEntries(scoped)) || !slices.Equal(golden.checks, scoped.checks) {
			t.Errorf("%s: the scoped check runs %q differ from the golden's %q", name, checkRunEntries(scoped), checkRunEntries(golden))
		}
	}
}

func checkRunEntries(parts transcriptParts) []string {
	var entries []string
	for _, entry := range parts.mutations {
		if actor, _, path, _ := mutation(entry); actor == "github-actions[bot]" && path == "/repos/acme/widgets/check-runs" {
			entries = append(entries, entry)
		}
	}
	return entries
}

// Every difference outside the reviewed classes still fails the comparison.
func TestV4ScopeRulesDetectEveryOtherDifference(t *testing.T) {
	t.Parallel()
	shared := map[string]func(string) string{
		"no wait label": func(transcript string) string {
			return dropLines(transcript, `labels="omnigrex:waiting-for-ci"`, "labels/omnigrex:waiting-for-ci")
		},
		"the review label during the CI wait": func(transcript string) string {
			return strings.Replace(transcript, "  8. github-actions", "  8. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels=\"omnigrex:reviewing\"\n  8. github-actions", 1)
		},
		"a Turn before CI": func(transcript string) string {
			return strings.Replace(transcript, "issues:\n", "  9. profile=reviewer role=REVIEWER stage=pre_ci inputs=[issue #1, pull_request #2 at commit-1]\nissues:\n", 1)
		},
		"a label on the Change Proposal": func(transcript string) string {
			return strings.Replace(transcript, "base=main labels=[]", "base=main labels=[\"omnigrex:waiting-for-ci\"]", 1)
		},
		"another check run": func(transcript string) string {
			return strings.Replace(transcript, `name="ci"`, `name="build"`, 1)
		},
	}
	perBaseline := map[string]map[string]func(string) string{
		"review-approve": {
			"review before CI": func(transcript string) string {
				return moveLine(transcript, `pulls/2/reviews state="APPROVED"`, "github-actions[bot] POST")
			},
			"no review": func(transcript string) string {
				return dropLines(transcript, `pulls/2/reviews state="APPROVED"`, "    review omnigrex-reviewer[bot]")
			},
		},
		"ci-pass-then-review": {
			"review while CI runs": func(transcript string) string {
				return moveLine(transcript, `pulls/2/reviews state="APPROVED"`, "github-actions[bot] PATCH")
			},
			"Human Handoff instead of COMPLETED": func(transcript string) string {
				return strings.ReplaceAll(transcript, "omnigrex:pr-ready", "omnigrex:needs-human")
			},
		},
		"ci-fail-repair-limit": {
			"a fourth repair": func(transcript string) string {
				return strings.Replace(transcript, "issues:\n", "  5. profile=developer role=DEVELOPER stage=ci_fix inputs=[issue #1, pull_request #2 at commit-4, event ci.failed from ci at commit-4]\nissues:\n", 1)
			},
			"a review after a failure": func(transcript string) string {
				return strings.Replace(transcript, "issues:\n", "  5. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-1, event ci.passed from ci at commit-1]\nissues:\n", 1)
			},
			"the repair on the Reviewer Profile": func(transcript string) string {
				return strings.Replace(transcript, "profile=developer role=DEVELOPER stage=ci_fix", "profile=reviewer role=REVIEWER stage=ci_fix", 1)
			},
			"a repair without the Change Proposal": func(transcript string) string {
				return strings.Replace(transcript, "stage=ci_fix inputs=[issue #1, pull_request #2 at commit-1, ", "stage=ci_fix inputs=[issue #1, ", 1)
			},
			"a repair's status label": func(transcript string) string {
				return strings.Replace(transcript, "  10. omnigrex-developer[bot] PUSH", "  10. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels=\"omnigrex:developing\"\n  10. omnigrex-developer[bot] PUSH", 1)
			},
			"no Human Handoff comment": func(transcript string) string {
				return dropLines(transcript, "issues/1/comments", "    comment omnigrex-developer[bot] omnigrex")
			},
		},
		"ci-timeout": {
			"COMPLETED instead of Human Handoff": func(transcript string) string {
				return strings.ReplaceAll(transcript, "omnigrex:needs-human", "omnigrex:pr-ready")
			},
			"a repair after the timeout": func(transcript string) string {
				return strings.Replace(transcript, "issues:\n", "  2. profile=developer role=DEVELOPER stage=ci_fix inputs=[issue #1, pull_request #2 at commit-1]\nissues:\n", 1)
			},
			"the wait label stays": func(transcript string) string {
				transcript = dropLines(transcript, "DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-ci")
				return strings.Replace(transcript, `labels=["omnigrex:needs-human" "omnigrex:workflow:x"]`, `labels=["omnigrex:needs-human" "omnigrex:waiting-for-ci" "omnigrex:workflow:x"]`, 1)
			},
		},
	}
	for name, expected := range v4Baselines {
		perturbations := perBaseline[name]
		for perturbation, mutate := range shared {
			perturbations[perturbation] = mutate
		}
		for perturbation, mutate := range perturbations {
			changed := mutate(expected.specified)
			if changed == expected.specified {
				t.Fatalf("%s, %s: the perturbation changes nothing", name, perturbation)
			}
			parts := parseTranscript(t, baseline.Normalize([]byte(changed)))
			for _, rule := range v4ReplayRules(name) {
				rule.apply(&parts)
			}
			if got := canonicalRuns(parts); string(got) == expected.scoped {
				t.Errorf("%s, %s: the scope rules hide the difference", name, perturbation)
			}
		}
	}
}

// moveLine moves the mutation line containing fragment to just before the
// mutation line containing before.
func moveLine(transcript, fragment, before string) string {
	lines := strings.SplitAfter(transcript, "\n")
	from := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, fragment) })
	if from < 0 {
		return transcript
	}
	moved := lines[from]
	lines = slices.Delete(lines, from, from+1)
	to := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, before) })
	if to < 0 {
		return transcript
	}
	return strings.Join(slices.Insert(lines, to, moved), "")
}
