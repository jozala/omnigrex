package configurabletarget_test

// Phase-two V5: the transcripts of stale-review-on-push and
// handoff-and-resume.
//
// stale-review-on-push: v5Workflow's review Stage also has the trigger
// github_push: change_proposal with reactivates: true. The approval at
// commit-1 completes Attempt 1; the maintainer's push of commit-2 to the
// Change Proposal's branch starts Attempt 2 at review, with the Change
// Proposal at the pushed head (Q12, Q17); its approval completes it. The
// COMPLETED label is removed when Attempt 2 starts. v5GatedOnPush plays the
// same with V4's CI gate.
//
// handoff-and-resume: v5ResumeWorkflow's development Stage hands off when
// its Turn declares no outcome of the Stage (blocked is none, so the Turn
// ends without an agent-declared outcome: NO_OUTCOME); omnigrex:run from the
// maintainer resumes the interrupted development activation in Attempt 2,
// whose published outcome ends the Attempt.

import (
	"strings"
)

// v5GatedOnPush is v4Workflow whose CI gate also runs on a push to the
// Change Proposal, and starts a new Attempt for one after the Attempt ended:
// stale-review-on-push with V4's CI gate, which reproduces the legacy CI
// ordering, so the check runs compare in place.
var v5GatedOnPush = strings.Replace(v4Workflow,
	"      - omnigrex_event: fix.published\n    outcomes:\n      passed:\n",
	"      - omnigrex_event: fix.published\n      - github_push: change_proposal\n        reactivates: true\n    outcomes:\n      passed:\n", 1)

// v5StaleReviewOnPush is the transcript V5 specifies for
// stale-review-on-push after baseline.Normalize.
const v5StaleReviewOnPush = `mutations:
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
  12. alice PUSH /repos/acme/widgets/git/refs/heads/omnigrex/w-1 after="commit-2" before="commit-1" branch="omnigrex/w-1"
  13. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  14. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:pr-ready labels="omnigrex:pr-ready"
  15. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="APPROVED"
  16. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  17. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:pr-ready"
  18. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="success" head_sha="commit-2" name="ci" status="completed"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
  2. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-1]
  3. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-2]
issues:
  #1 open labels=["omnigrex:pr-ready" "omnigrex:workflow:x"]
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/w-1@commit-2 base=main labels=[]
    review omnigrex-reviewer[bot] APPROVED commit-1
    review omnigrex-reviewer[bot] APPROVED commit-2
check runs:
  commit-1 "ci" completed success
  commit-2 "ci" completed success
`

// v5GatedStaleReviewOnPush is the transcript V5 specifies for
// stale-review-on-push on v5GatedOnPush after baseline.Normalize.
const v5GatedStaleReviewOnPush = `mutations:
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
  14. alice PUSH /repos/acme/widgets/git/refs/heads/omnigrex/w-1 after="commit-2" before="commit-1" branch="omnigrex/w-1"
  15. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-ci"
  16. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:pr-ready labels="omnigrex:pr-ready"
  17. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="success" head_sha="commit-2" name="ci" status="completed"
  18. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-ci labels="omnigrex:waiting-for-ci"
  19. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  20. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="APPROVED"
  21. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  22. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:pr-ready"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
  2. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-1, event ci.passed from ci at commit-1]
  3. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-2, event ci.passed from ci at commit-2]
issues:
  #1 open labels=["omnigrex:pr-ready" "omnigrex:workflow:x"]
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/w-1@commit-2 base=main labels=[]
    review omnigrex-reviewer[bot] APPROVED commit-1
    review omnigrex-reviewer[bot] APPROVED commit-2
check runs:
  commit-1 "ci" completed success
  commit-2 "ci" completed success
`

// v5HandoffAndResume is the transcript V5 specifies for handoff-and-resume
// after baseline.Normalize.
const v5HandoffAndResume = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:workflow:x"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/w-1 after="commit-1" before="none" branch="omnigrex/w-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/w-1"
  6. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  7. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:needs-human"
  8. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class="omnigrex"
  9. alice POST /repos/acme/widgets/issues/1/comments class="unmarked"
  10. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:run"
  11. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  12. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:needs-human labels="omnigrex:needs-human"
  13. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:run labels="omnigrex:run"
  14. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/w-1 after="commit-2" before="commit-1" branch="omnigrex/w-1"
  15. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  16. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:pr-ready"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
  2. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
issues:
  #1 open labels=["omnigrex:pr-ready" "omnigrex:workflow:x"]
    comment omnigrex-developer[bot] omnigrex
    comment alice unmarked
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/w-1@commit-2 base=main labels=[]
check runs:
  (none)
`

// startThenResumeLabel rewrites the first human addition of label to the
// Work Item Issue to bindingSymbol and drops the Omnigrex App's first
// removal of it, the legacy start label's consumption; later additions and
// removals of label, the resume label's, stay compared.
func startThenResumeLabel(label string) func(*transcriptParts) int {
	return func(parts *transcriptParts) int {
		changed := 0
		added, removed := false, false
		var kept []string
		for _, entry := range parts.mutations {
			actor, method, path, _ := mutation(entry)
			switch {
			case !onItems(path, []int{1}) || !isLabelChange(entry, label):
			case !added && method == "POST" && !strings.HasSuffix(actor, "[bot]"):
				added = true
				entry = strings.TrimSuffix(entry, labelDetail(label)) + labelDetail(bindingSymbol)
				changed++
			case added && !removed && method == "DELETE" && omnigrexApp.MatchString(actor):
				removed = true
				changed++
				continue
			}
			kept = append(kept, entry)
		}
		parts.mutations = kept
		return changed
	}
}
