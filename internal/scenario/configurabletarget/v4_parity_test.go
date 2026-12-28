package configurabletarget_test

// Phase-two V4: the transcripts of the CI baselines ci-pass-then-review,
// ci-fail-repair-limit, and ci-timeout, and of review-approve.
//
// V4 reaches them through v4Workflow's CI gate: ci waits for the check run
// ci on the Change Proposal head, passed starts review, failed starts
// ci_fix, at most three times per Attempt, and the deadline of 60 minutes
// hands off. v4Setup's Definition declares COMPLETED omnigrex:pr-ready and
// Human Handoff omnigrex:needs-human (legacyStates, V12), and ci's status
// label is the legacy wait label omnigrex:waiting-for-ci.

import ()

// v4ReviewApprove is the transcript V4 specifies for review-approve after
// baseline.Normalize.
const v4ReviewApprove = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:workflow:x"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/w-1 after="commit-1" before="none" branch="omnigrex/w-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/w-1"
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
  #2 open author=omnigrex-developer[bot] head=omnigrex/w-1@commit-1 base=main labels=[]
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
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/w-1 after="commit-1" before="none" branch="omnigrex/w-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/w-1"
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
  #2 open author=omnigrex-developer[bot] head=omnigrex/w-1@commit-1 base=main labels=[]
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
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/w-1 after="commit-1" before="none" branch="omnigrex/w-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/w-1"
  6. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-ci"
  7. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  8. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="failure" head_sha="commit-1" name="ci" status="completed"
  9. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-ci labels="omnigrex:waiting-for-ci"
  10. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/w-1 after="commit-2" before="commit-1" branch="omnigrex/w-1"
  11. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-ci"
  12. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="failure" head_sha="commit-2" name="ci" status="completed"
  13. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-ci labels="omnigrex:waiting-for-ci"
  14. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/w-1 after="commit-3" before="commit-2" branch="omnigrex/w-1"
  15. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-ci"
  16. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="failure" head_sha="commit-3" name="ci" status="completed"
  17. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-ci labels="omnigrex:waiting-for-ci"
  18. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/w-1 after="commit-4" before="commit-3" branch="omnigrex/w-1"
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
  #2 open author=omnigrex-developer[bot] head=omnigrex/w-1@commit-4 base=main labels=[]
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
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/w-1 after="commit-1" before="none" branch="omnigrex/w-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/w-1"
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
  #2 open author=omnigrex-developer[bot] head=omnigrex/w-1@commit-1 base=main labels=[]
check runs:
  commit-1 "ci" in_progress 
`

// v4Baselines are the transcripts V4 specifies, by baseline scenario.
var v4Baselines = map[string]string{
	"review-approve":       v4ReviewApprove,
	"ci-pass-then-review":  v4CIPassThenReview,
	"ci-fail-repair-limit": v4CIFailRepairLimit,
	"ci-timeout":           v4CITimeout,
}
