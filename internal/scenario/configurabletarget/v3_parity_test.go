package configurabletarget_test

// Phase-two V3: the transcripts of changes-requested-loop and
// review-limit-exhausted-handoff.
//
// V3 reaches both through the change loop of v3Workflow: review requests
// changes, review_fix publishes a fix on the Developer's Session, and review
// runs again, until review approves or review_fix's budget of 2 is used up
// and the third change request hands the Work Item to a human (DIVERGENCES
// entry 14). v3Setup's Definition declares COMPLETED omnigrex:pr-ready and
// Human Handoff omnigrex:needs-human, the legacy labels, as its state
// indicators (legacyStates, V12).

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// v3ChangesRequestedLoop is the transcript V3 specifies for
// changes-requested-loop after baseline.Normalize.
const v3ChangesRequestedLoop = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:workflow:x"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/w-1 after="commit-1" before="none" branch="omnigrex/w-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/w-1"
  6. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  7. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  8. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="CHANGES_REQUESTED"
  9. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  10. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/w-1 after="commit-2" before="commit-1" branch="omnigrex/w-1"
  11. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  12. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="APPROVED"
  13. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  14. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:pr-ready"
  15. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="success" head_sha="commit-2" name="ci" status="completed"
  16. github-actions[bot] PATCH /repos/acme/widgets/check-runs conclusion="success" head_sha="commit-2" name="ci" status="completed"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
  2. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-1]
  3. profile=developer role=DEVELOPER stage=review_fix inputs=[issue #1, pull_request #2 at commit-1, event review.changes_requested from review at commit-1]
  4. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-2]
issues:
  #1 open labels=["omnigrex:pr-ready" "omnigrex:workflow:x"]
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/w-1@commit-2 base=main labels=[]
    review omnigrex-reviewer[bot] CHANGES_REQUESTED commit-1
    review omnigrex-reviewer[bot] APPROVED commit-2
check runs:
  commit-2 "ci" completed success
`

// v3ReviewLimitExhaustedHandoff is the transcript V3 specifies for
// review-limit-exhausted-handoff after baseline.Normalize.
const v3ReviewLimitExhaustedHandoff = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:workflow:x"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/w-1 after="commit-1" before="none" branch="omnigrex/w-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/w-1"
  6. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  7. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  8. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="CHANGES_REQUESTED"
  9. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  10. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/w-1 after="commit-2" before="commit-1" branch="omnigrex/w-1"
  11. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  12. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="CHANGES_REQUESTED"
  13. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  14. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/w-1 after="commit-3" before="commit-2" branch="omnigrex/w-1"
  15. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  16. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="CHANGES_REQUESTED"
  17. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  18. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:needs-human"
  19. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class="omnigrex"
  20. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="success" head_sha="commit-3" name="ci" status="completed"
  21. github-actions[bot] PATCH /repos/acme/widgets/check-runs conclusion="success" head_sha="commit-3" name="ci" status="completed"
  22. github-actions[bot] PATCH /repos/acme/widgets/check-runs conclusion="success" head_sha="commit-3" name="ci" status="completed"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
  2. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-1]
  3. profile=developer role=DEVELOPER stage=review_fix inputs=[issue #1, pull_request #2 at commit-1, event review.changes_requested from review at commit-1]
  4. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-2]
  5. profile=developer role=DEVELOPER stage=review_fix inputs=[issue #1, pull_request #2 at commit-2, event review.changes_requested from review at commit-2]
  6. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-3]
issues:
  #1 open labels=["omnigrex:needs-human" "omnigrex:workflow:x"]
    comment omnigrex-developer[bot] omnigrex
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/w-1@commit-3 base=main labels=[]
    review omnigrex-reviewer[bot] CHANGES_REQUESTED commit-1
    review omnigrex-reviewer[bot] CHANGES_REQUESTED commit-2
    review omnigrex-reviewer[bot] CHANGES_REQUESTED commit-3
check runs:
  commit-3 "ci" completed success
`

// v3Scoped is transcript normalized, with the order of Omnigrex label changes and Omnigrex
// comments canonical within each run of them (DIVERGENCES entry 6).
func v3Scoped(t *testing.T, transcript []byte) []byte {
	t.Helper()
	return canonicalRuns(normalizedParts(t, transcript))
}

// canonicalRuns renders parts with the order of Omnigrex label changes and
// Omnigrex comments canonical within each run of them.
func canonicalRuns(parts transcriptParts) []byte {
	for start := 0; start < len(parts.mutations); {
		end := start
		for end < len(parts.mutations) && (isOmnigrexLabelChange(parts.mutations[end]) || isOmnigrexComment(parts.mutations[end])) {
			end++
		}
		slices.Sort(parts.mutations[start:end])
		start = max(end, start+1)
	}
	return parts.render()
}

var issueComment = regexp.MustCompile(`^/repos/acme/widgets/issues/\d+/comments$`)

func isOmnigrexComment(entry string) bool {
	actor, method, path, details := mutation(entry)
	return omnigrexApp.MatchString(actor) && method == "POST" && issueComment.MatchString(path) && details == ` class="omnigrex"`
}

// commentsButTheHandoffComment drops every Omnigrex comment but the first
// one on the Issue after an Omnigrex App added the Human Handoff label
// handoff to the Issue, and every Omnigrex comment of the projection but
// one of the Issue's when that comment is kept.
func commentsButTheHandoffComment(handoff string) func(*transcriptParts) int {
	return func(parts *transcriptParts) int {
		changed, handedOff, kept := 0, false, false
		var entries []string
		for _, entry := range parts.mutations {
			actor, method, path, _ := mutation(entry)
			if omnigrexApp.MatchString(actor) && method == "POST" && onItems(path, []int{1}) && isLabelChange(entry, handoff) {
				handedOff = true
			}
			if isOmnigrexComment(entry) {
				if handedOff && !kept && onItems(path, []int{1}) {
					kept = true
				} else {
					changed++
					continue
				}
			}
			entries = append(entries, entry)
		}
		parts.mutations = entries
		for _, lines := range []*[]string{&parts.issues, &parts.pulls} {
			var keptLines []string
			issue := false
			for _, line := range *lines {
				if strings.HasPrefix(line, "  #") {
					issue = lines == &parts.issues && strings.HasPrefix(line, "  #1 ")
				}
				if match := projectedNote.FindStringSubmatch(line); match != nil && omnigrexApp.MatchString(match[1]) && match[2] == "omnigrex" {
					if issue && kept {
						issue = false
						keptLines = append(keptLines, line)
						continue
					}
					changed++
					continue
				}
				keptLines = append(keptLines, line)
			}
			*lines = keptLines
		}
		return changed
	}
}

var fixEvent = regexp.MustCompile(`, event review\.changes_requested from review( at commit-\d+)?\]$`)

// fixEventInput drops the review event input of the review_fix admissions.
func fixEventInput(parts *transcriptParts) int {
	changed := 0
	for index, entry := range parts.admissions {
		if strings.Contains(entry, " stage=review_fix ") {
			if rewritten := fixEvent.ReplaceAllString(entry, "]"); rewritten != entry {
				parts.admissions[index] = rewritten
				changed++
			}
		}
	}
	return changed
}
