package configurabletarget_test

// Phase-two V3: changes-requested-loop and review-limit-exhausted-handoff,
// compared with their legacy goldens under the reviewed scope rules of V3,
// as V2's review-approve is in v2_parity_test.go.
//
// V3 reaches both through the change loop of v3Workflow: review requests
// changes, review_fix publishes a fix on the Developer's Session, and review
// runs again, until review approves or review_fix's budget of 2 is used up
// and the third change request hands the Work Item to a human (DIVERGENCES
// entry 14). v3Setup's Definition declares COMPLETED omnigrex:pr-ready and
// Human Handoff omnigrex:needs-human, the legacy labels, as its state
// indicators (legacyStates, V12), so both compare exactly on the Issue.
//
// Golden side, beside V2's rules:
//
//   - Stage names (DIVERGENCES entry 4): the legacy implementation Stage is
//     development the first time and review_fix after a change request.
//   - State labels on the Change Proposal (entry 6), now with
//     omnigrex:developing and omnigrex:needs-human, which the legacy
//     coordinator also mirrors there.
//   - V3 scope, the CI gate (V4): the legacy flow waits for CI before each
//     review, and V3 does not, so the scenario's CI reports all land on the
//     last head. The waiting-for-ci label, the check run mutations, and the
//     check runs section are not compared on either side.
//   - Comments (entry 11), except the Human Handoff comment on the Issue:
//     the legacy coordinator's first Omnigrex comment on the Issue after it
//     labelled the Issue omnigrex:needs-human stays compared, as entry 11
//     requires, and V3 posts it through v3Workflow's on_handoff comment.
//   - V3 scope, the fix Turn's status label: the legacy coordinator shows
//     omnigrex:developing on the Issue while a Developer Turn addresses
//     requested changes. V2 rejected a status label of two Stages, so
//     review_fix has none, and the label changes of omnigrex:developing
//     after the first review are not compared. Since V12 fix round 1
//     Stages may share a status, and the template presents a fix with
//     development's omnigrex:developing (template_parity_test.go).
//
// Replay side, beside V2's rules:
//
//   - Review as a fix Turn input (entry 15): the review_fix admission's
//     event input, the changes-requested review event, is not compared.
//   - V3 scope, the CI gate (V4), as on the golden side.
//
// Within each run of consecutive Omnigrex label changes and Omnigrex
// comments, their order is canonical on both sides (entry 6).

import (
	"bytes"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/baseline"
)

// v3ChangesRequestedLoop is the transcript V3 specifies for
// changes-requested-loop after baseline.Normalize.
const v3ChangesRequestedLoop = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:workflow:x"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-1" before="none" branch="omnigrex/issue-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/issue-1"
  6. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  7. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  8. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="CHANGES_REQUESTED"
  9. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  10. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-2" before="commit-1" branch="omnigrex/issue-1"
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
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-2 base=main labels=[]
    review omnigrex-reviewer[bot] CHANGES_REQUESTED commit-1
    review omnigrex-reviewer[bot] APPROVED commit-2
check runs:
  commit-2 "ci" completed success
`

// scopedChangesRequestedLoop is what both sides of changes-requested-loop
// compare as.
const scopedChangesRequestedLoop = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="<binding label>"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-1" before="none" branch="omnigrex/issue-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/issue-1"
  6. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  7. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  8. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="CHANGES_REQUESTED"
  9. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  10. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-2" before="commit-1" branch="omnigrex/issue-1"
  11. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  12. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="APPROVED"
  13. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  14. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:pr-ready"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
  2. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-1]
  3. profile=developer role=DEVELOPER stage=review_fix inputs=[issue #1, pull_request #2 at commit-1]
  4. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-2]
issues:
  #1 open labels=["omnigrex:pr-ready"]
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-2 base=main labels=[]
    review omnigrex-reviewer[bot] CHANGES_REQUESTED commit-1
    review omnigrex-reviewer[bot] APPROVED commit-2
check runs:
  (none)
`

// v3ReviewLimitExhaustedHandoff is the transcript V3 specifies for
// review-limit-exhausted-handoff after baseline.Normalize.
const v3ReviewLimitExhaustedHandoff = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:workflow:x"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-1" before="none" branch="omnigrex/issue-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/issue-1"
  6. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  7. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  8. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="CHANGES_REQUESTED"
  9. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  10. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-2" before="commit-1" branch="omnigrex/issue-1"
  11. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  12. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="CHANGES_REQUESTED"
  13. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  14. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-3" before="commit-2" branch="omnigrex/issue-1"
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
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-3 base=main labels=[]
    review omnigrex-reviewer[bot] CHANGES_REQUESTED commit-1
    review omnigrex-reviewer[bot] CHANGES_REQUESTED commit-2
    review omnigrex-reviewer[bot] CHANGES_REQUESTED commit-3
check runs:
  commit-3 "ci" completed success
`

// scopedReviewLimitExhaustedHandoff is what both sides of
// review-limit-exhausted-handoff compare as.
const scopedReviewLimitExhaustedHandoff = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="<binding label>"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-1" before="none" branch="omnigrex/issue-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/issue-1"
  6. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  7. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  8. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="CHANGES_REQUESTED"
  9. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  10. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-2" before="commit-1" branch="omnigrex/issue-1"
  11. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  12. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="CHANGES_REQUESTED"
  13. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  14. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-3" before="commit-2" branch="omnigrex/issue-1"
  15. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  16. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="CHANGES_REQUESTED"
  17. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  18. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class="omnigrex"
  19. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:needs-human"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
  2. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-1]
  3. profile=developer role=DEVELOPER stage=review_fix inputs=[issue #1, pull_request #2 at commit-1]
  4. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-2]
  5. profile=developer role=DEVELOPER stage=review_fix inputs=[issue #1, pull_request #2 at commit-2]
  6. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-3]
issues:
  #1 open labels=["omnigrex:needs-human"]
    comment omnigrex-developer[bot] omnigrex
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-3 base=main labels=[]
    review omnigrex-reviewer[bot] CHANGES_REQUESTED commit-1
    review omnigrex-reviewer[bot] CHANGES_REQUESTED commit-2
    review omnigrex-reviewer[bot] CHANGES_REQUESTED commit-3
check runs:
  (none)
`

func v3GoldenRules() []scopeRule {
	return []scopeRule{
		{"DIVERGENCES 1. Binding label", bindingLabel(legacyStartLabel, true)},
		{"DIVERGENCES 4. Stage names", fixStageNames},
		{"DIVERGENCES 6. State labels on the Change Proposal", omnigrexLabels([]int{2},
			"omnigrex:developing", "omnigrex:reviewing", "omnigrex:waiting-for-ci", "omnigrex:pr-ready", "omnigrex:needs-human")},
		{"V3 scope: the CI gate's label (DIVERGENCES 7, V4)", omnigrexLabels([]int{1}, "omnigrex:waiting-for-ci")},
		{"V3 scope: the CI gate's check runs (V4)", checkRuns},
		{"DIVERGENCES 11. Comments but the Human Handoff comment on the Issue", commentsButTheHandoffComment(needsHumanLabel)},
		{"V3 scope: the fix Turn's status label (F2)", developingAfterTheFirstReview},
	}
}

func v3ReplayRules() []scopeRule {
	return []scopeRule{
		{"DIVERGENCES 1. Binding label", bindingLabel(bindingLabelX, false)},
		{"DIVERGENCES 15. Review as a fix Turn input", fixEventInput},
		{"V3 scope: the CI gate's check runs (V4)", checkRuns},
	}
}

// v3Scoped is scoped with the order of Omnigrex label changes and Omnigrex
// comments canonical within each run of them (DIVERGENCES entry 6).
func v3Scoped(t *testing.T, side string, transcript []byte, rules []scopeRule) []byte {
	t.Helper()
	parts := parseTranscript(t, scoped(t, side, transcript, rules))
	return canonicalRuns(parts)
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

func compareV3WithLegacyGolden(t *testing.T, name string, replay []byte) {
	t.Helper()
	want := v3Scoped(t, "golden "+name, readGolden(t, name), v3GoldenRules())
	got := v3Scoped(t, "V3 replay", replay, v3ReplayRules())
	if !bytes.Equal(got, want) {
		t.Errorf("V3 replay of %s differs from its legacy golden under the reviewed scope rules\n--- scoped golden\n%s+++ scoped replay\n%s\nraw replay:\n%s", name, want, got, replay)
	}
}

// fixStageNames rewrites the legacy implementation Stage: the first
// admission of it is the development Stage, every later one, a Developer
// Turn after a change request, the review_fix Stage.
func fixStageNames(parts *transcriptParts) int {
	changed := 0
	for index, entry := range parts.admissions {
		to := " stage=review_fix "
		if changed == 0 {
			to = " stage=development "
		}
		if rewritten := strings.Replace(entry, " stage=implementation ", to, 1); rewritten != entry {
			parts.admissions[index] = rewritten
			changed++
		}
	}
	return changed
}

// checkRuns drops CI's check run mutations and the check runs section.
func checkRuns(parts *transcriptParts) int {
	changed := len(parts.checks)
	parts.checks = nil
	var kept []string
	for _, entry := range parts.mutations {
		if actor, method, path, _ := mutation(entry); actor == "github-actions[bot]" && (method == "POST" || method == "PATCH") && path == "/repos/acme/widgets/check-runs" {
			changed++
			continue
		}
		kept = append(kept, entry)
	}
	parts.mutations = kept
	return changed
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

// developingAfterTheFirstReview drops the Omnigrex App's changes of
// omnigrex:developing on the Issue after the first native review.
func developingAfterTheFirstReview(parts *transcriptParts) int {
	changed, reviewed := 0, false
	var kept []string
	for _, entry := range parts.mutations {
		_, method, path, _ := mutation(entry)
		if method == "POST" && path == "/repos/acme/widgets/pulls/2/reviews" {
			reviewed = true
		}
		if actor, _, path, _ := mutation(entry); reviewed && omnigrexApp.MatchString(actor) && onItems(path, []int{1}) && isLabelChange(entry, "omnigrex:developing") {
			changed++
			continue
		}
		kept = append(kept, entry)
	}
	parts.mutations = kept
	return changed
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

var v3Baselines = map[string]struct{ specified, scoped string }{
	"changes-requested-loop":         {v3ChangesRequestedLoop, scopedChangesRequestedLoop},
	"review-limit-exhausted-handoff": {v3ReviewLimitExhaustedHandoff, scopedReviewLimitExhaustedHandoff},
}

func TestV3ScopeRulesOnTheGoldens(t *testing.T) {
	t.Parallel()
	for name, expected := range v3Baselines {
		if got := v3Scoped(t, "golden "+name, readGolden(t, name), v3GoldenRules()); string(got) != expected.scoped {
			t.Errorf("scoped golden %s:\n%s\nwant:\n%s", name, got, expected.scoped)
		}
	}
}

func TestV3ScopeRulesAcceptTheSpecifiedV3Transcripts(t *testing.T) {
	t.Parallel()
	for name, expected := range v3Baselines {
		if got := v3Scoped(t, "V3 transcript "+name, []byte(expected.specified), v3ReplayRules()); string(got) != expected.scoped {
			t.Errorf("scoped V3 transcript %s:\n%s\nwant:\n%s", name, got, expected.scoped)
		}
	}
}

// Every difference outside the reviewed classes still fails the comparison.
func TestV3ScopeRulesDetectEveryOtherDifference(t *testing.T) {
	t.Parallel()
	shared := map[string]func(string) string{
		"no fix Turn": func(transcript string) string {
			return dropLines(transcript, "stage=review_fix")
		},
		"the fix on the Reviewer Profile": func(transcript string) string {
			return strings.Replace(transcript, "profile=developer role=DEVELOPER stage=review_fix", "profile=reviewer role=REVIEWER stage=review_fix", 1)
		},
		"another fix Stage": func(transcript string) string {
			return strings.ReplaceAll(transcript, "stage=review_fix", "stage=fix")
		},
		"a fix without the Change Proposal": func(transcript string) string {
			return strings.Replace(transcript, "stage=review_fix inputs=[issue #1, pull_request #2 at commit-1, ", "stage=review_fix inputs=[issue #1, ", 1)
		},
		"a fix Turn's status label": func(transcript string) string {
			return strings.Replace(transcript, "  10. omnigrex-developer[bot] PUSH", "  10. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels=\"omnigrex:developing\"\n  10. omnigrex-developer[bot] PUSH", 1)
		},
		"no fix publication": func(transcript string) string {
			return dropLines(transcript, `after="commit-2" before="commit-1"`)
		},
		"a review by a human": func(transcript string) string {
			return strings.Replace(transcript, "omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews", "alice POST /repos/acme/widgets/pulls/2/reviews", 1)
		},
		"a comment on the Change Proposal": func(transcript string) string {
			return strings.Replace(transcript, "  9. omnigrex-developer[bot] DELETE", "  9. omnigrex-developer[bot] POST /repos/acme/widgets/issues/2/comments class=\"omnigrex\"\n  9. omnigrex-developer[bot] DELETE", 1)
		},
		"a label on the Change Proposal": func(transcript string) string {
			return strings.Replace(transcript, "base=main labels=[]", "base=main labels=[\"omnigrex:reviewing\"]", 1)
		},
	}
	perBaseline := map[string]map[string]func(string) string{
		"changes-requested-loop": {
			"no second review": func(transcript string) string {
				return dropLines(transcript, `state="APPROVED"`, "APPROVED commit-2", "stage=review inputs=[issue #1, pull_request #2 at commit-2]")
			},
			"Human Handoff instead of COMPLETED": func(transcript string) string {
				return strings.ReplaceAll(transcript, "omnigrex:pr-ready", "omnigrex:needs-human")
			},
			"an Omnigrex comment": func(transcript string) string {
				return strings.Replace(transcript, "  15. github-actions", "  15. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class=\"omnigrex\"\n  15. github-actions", 1)
			},
		},
		"review-limit-exhausted-handoff": {
			"a third fix": func(transcript string) string {
				return strings.Replace(transcript, "issues:\n", "  7. profile=developer role=DEVELOPER stage=review_fix inputs=[issue #1, pull_request #2 at commit-3, event review.changes_requested from review at commit-3]\nissues:\n", 1)
			},
			"no Human Handoff label": func(transcript string) string {
				transcript = dropLines(transcript, `labels="omnigrex:needs-human"`)
				return strings.Replace(transcript, `labels=["omnigrex:needs-human" "omnigrex:workflow:x"]`, `labels=["omnigrex:workflow:x"]`, 1)
			},
			"COMPLETED instead of Human Handoff": func(transcript string) string {
				return strings.ReplaceAll(transcript, "omnigrex:needs-human", "omnigrex:pr-ready")
			},
			"no Human Handoff comment": func(transcript string) string {
				return dropLines(transcript, "issues/1/comments", "    comment omnigrex-developer[bot] omnigrex")
			},
			"a status label stays": func(transcript string) string {
				transcript = strings.Replace(transcript, "  17. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels=\"omnigrex:reviewing\"\n", "", 1)
				return strings.Replace(transcript, `labels=["omnigrex:needs-human" "omnigrex:workflow:x"]`, `labels=["omnigrex:needs-human" "omnigrex:reviewing" "omnigrex:workflow:x"]`, 1)
			},
		},
	}
	for name, expected := range v3Baselines {
		perturbations := perBaseline[name]
		for perturbation, mutate := range shared {
			perturbations[perturbation] = mutate
		}
		for perturbation, mutate := range perturbations {
			changed := mutate(expected.specified)
			if changed == expected.specified {
				t.Fatalf("%s, %s: the perturbation changes nothing", name, perturbation)
			}
			// A perturbation may leave a replay rule nothing to rewrite, which
			// the comparison reports on its own; here the rules apply as far
			// as they can, and the result must still differ.
			parts := parseTranscript(t, baseline.Normalize([]byte(changed)))
			for _, rule := range v3ReplayRules() {
				rule.apply(&parts)
			}
			if got := canonicalRuns(parts); string(got) == expected.scoped {
				t.Errorf("%s, %s: the scope rules hide the difference", name, perturbation)
			}
		}
	}
}
