package configurabletarget_test

// Phase-two V5: stale-review-on-push and handoff-and-resume, compared with
// their legacy goldens under the reviewed scope rules of V5, as V3's
// baselines are in v3_parity_test.go.
//
// stale-review-on-push: v5Workflow's review Stage also has the trigger
// github_push: change_proposal with reactivates: true. The approval at
// commit-1 completes Attempt 1; the maintainer's push of commit-2 to the
// Change Proposal's branch starts Attempt 2 at review, with the Change
// Proposal at the pushed head (Q12, Q17); its approval completes it. The
// legacy coordinator reaches the same admissions by restarting its review
// Stage on the push. v3Settings names COMPLETED omnigrex:pr-ready, so the
// Issue labels compare exactly, including the COMPLETED label's removal when
// Attempt 2 starts.
//
// handoff-and-resume: v5ResumeWorkflow's development Stage hands off when
// its Turn declares no outcome of the Stage (blocked is none, so the Turn
// ends without an agent-declared outcome: NO_OUTCOME); omnigrex:run from the
// maintainer resumes the interrupted development activation in Attempt 2,
// whose published outcome ends the Attempt.
//
// Golden side, beside V3's rules:
//
//   - Binding and resume labels (DIVERGENCES entries 1 and 5): the first
//     omnigrex:run is the legacy start label, rewritten to the binding
//     symbol with its consumption dropped; a later omnigrex:run is the resume
//     label, which V5 consumes too, so it stays compared.
//   - Change Proposal as a resumed Turn input (entry 16): the legacy resumed
//     Developer Turn references the open Change Proposal; V5's resumed
//     activation takes its Stage's inputs, the Issue only.
//   - stale-review-on-push is compared on v5GatedOnPush, under V4's scope
//     rules (v4_parity_rules_test.go): V4's CI gate reproduces the legacy CI
//     ordering, so the check runs are compared in place and V5's scope
//     rules for the CI gate's label and ordering are gone, as V2's are (V4
//     carry-over 4). v5Workflow, which has no CI gate, keeps its own
//     specified transcript.
//   - V5 scope, later Stages, handoff-and-resume: the legacy resumed Turn
//     hands the Change Proposal to its review Stage, which waits for CI;
//     v5ResumeWorkflow ends the Attempt instead, so omnigrex:reviewing and
//     omnigrex:waiting-for-ci on the Issue are not compared.
//
// Replay side, beside V3's binding rule:
//
//   - V5 scope, COMPLETED projection, handoff-and-resume: the addition of
//     the COMPLETED label omnigrex:pr-ready is not compared, because the
//     legacy Workflow does not complete there.
//   - stale-review-on-push: V4's replay rules (the binding label, and the CI
//     result as a Turn input).

import (
	"bytes"
	"strings"
	"testing"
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
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-1" before="none" branch="omnigrex/issue-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/issue-1"
  6. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  7. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  8. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="APPROVED"
  9. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  10. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:pr-ready"
  11. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="success" head_sha="commit-1" name="ci" status="completed"
  12. alice PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-2" before="commit-1" branch="omnigrex/issue-1"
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
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-2 base=main labels=[]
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
  14. alice PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-2" before="commit-1" branch="omnigrex/issue-1"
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
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-2 base=main labels=[]
    review omnigrex-reviewer[bot] APPROVED commit-1
    review omnigrex-reviewer[bot] APPROVED commit-2
check runs:
  commit-1 "ci" completed success
  commit-2 "ci" completed success
`

// scopedStaleReviewOnPush is what both sides of stale-review-on-push on
// v5GatedOnPush compare as.
const scopedStaleReviewOnPush = `mutations:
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
  14. alice PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-2" before="commit-1" branch="omnigrex/issue-1"
  15. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:pr-ready labels="omnigrex:pr-ready"
  16. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-ci"
  17. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="success" head_sha="commit-2" name="ci" status="completed"
  18. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-ci labels="omnigrex:waiting-for-ci"
  19. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  20. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="APPROVED"
  21. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  22. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:pr-ready"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
  2. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-1]
  3. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-2]
issues:
  #1 open labels=["omnigrex:pr-ready"]
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-2 base=main labels=[]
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
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-1" before="none" branch="omnigrex/issue-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/issue-1"
  6. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  7. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:needs-human"
  8. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class="omnigrex"
  9. alice POST /repos/acme/widgets/issues/1/comments class="unmarked"
  10. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:run"
  11. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  12. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:needs-human labels="omnigrex:needs-human"
  13. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:run labels="omnigrex:run"
  14. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-2" before="commit-1" branch="omnigrex/issue-1"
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
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-2 base=main labels=[]
check runs:
  (none)
`

// scopedHandoffAndResume is what both sides of handoff-and-resume compare
// as.
const scopedHandoffAndResume = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="<binding label>"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-1" before="none" branch="omnigrex/issue-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/issue-1"
  6. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  7. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class="omnigrex"
  8. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:needs-human"
  9. alice POST /repos/acme/widgets/issues/1/comments class="unmarked"
  10. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:run"
  11. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:needs-human labels="omnigrex:needs-human"
  12. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:run labels="omnigrex:run"
  13. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  14. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-2" before="commit-1" branch="omnigrex/issue-1"
  15. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
  2. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
issues:
  #1 open labels=[]
    comment omnigrex-developer[bot] omnigrex
    comment alice unmarked
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-2 base=main labels=[]
check runs:
  (none)
`

func v5GoldenRules(name string) []scopeRule {
	if name == "stale-review-on-push" {
		return v4GoldenRules(name)
	}
	return []scopeRule{
		{"DIVERGENCES 1 and 5. Binding label, then the resume label", startThenResumeLabel(legacyStartLabel)},
		{"DIVERGENCES 4. Stage names", stageName("implementation", "development")},
		{"DIVERGENCES 6. State labels on the Change Proposal", omnigrexLabels([]int{2},
			"omnigrex:developing", "omnigrex:reviewing", "omnigrex:waiting-for-ci", "omnigrex:needs-human")},
		{"V5 scope: later legacy Stages (DIVERGENCES 6, 7)", omnigrexLabels([]int{1}, "omnigrex:reviewing", "omnigrex:waiting-for-ci")},
		{"DIVERGENCES 11. Comments but the Human Handoff comment on the Issue", commentsButTheHandoffComment(needsHumanLabel)},
		{"DIVERGENCES 16. Change Proposal as a resumed Turn input", resumedChangeProposalInput},
	}
}

func v5ReplayRules(name string) []scopeRule {
	if name == "stale-review-on-push" {
		return v4ReplayRules(name)
	}
	rules := []scopeRule{{"DIVERGENCES 1. Binding label", bindingLabel(bindingLabelX, false)}}
	return append(rules, scopeRule{"V5 scope: COMPLETED projection", omnigrexLabels([]int{1}, "omnigrex:pr-ready")})
}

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

// resumedChangeProposalInput drops the Change Proposal input of every
// Developer admission after the first, the legacy resumed Turn's.
func resumedChangeProposalInput(parts *transcriptParts) int {
	changed := 0
	for index, entry := range parts.admissions {
		if index == 0 || !strings.Contains(entry, "role=DEVELOPER") {
			continue
		}
		if rewritten := strings.Replace(entry, "inputs=[issue #1, pull_request #2 at commit-1]", "inputs=[issue #1]", 1); rewritten != entry {
			parts.admissions[index] = rewritten
			changed++
		}
	}
	return changed
}

func compareV5WithLegacyGolden(t *testing.T, name string, replay []byte) {
	t.Helper()
	want := v3Scoped(t, "golden "+name, readGolden(t, name), v5GoldenRules(name))
	got := v3Scoped(t, "V5 replay", replay, v5ReplayRules(name))
	if !bytes.Equal(got, want) {
		t.Errorf("V5 replay of %s differs from its legacy golden under the reviewed scope rules\n--- scoped golden\n%s+++ scoped replay\n%s\nraw replay:\n%s", name, want, got, replay)
	}
}

var v5Baselines = map[string]struct{ specified, scoped string }{
	"stale-review-on-push": {v5GatedStaleReviewOnPush, scopedStaleReviewOnPush},
	"handoff-and-resume":   {v5HandoffAndResume, scopedHandoffAndResume},
}

func TestV5ScopeRulesOnTheGoldens(t *testing.T) {
	t.Parallel()
	for name, expected := range v5Baselines {
		if got := v3Scoped(t, "golden "+name, readGolden(t, name), v5GoldenRules(name)); string(got) != expected.scoped {
			t.Errorf("scoped golden %s:\n%s\nwant:\n%s", name, got, expected.scoped)
		}
	}
}

func TestV5ScopeRulesAcceptTheSpecifiedV5Transcripts(t *testing.T) {
	t.Parallel()
	for name, expected := range v5Baselines {
		if got := v3Scoped(t, "V5 transcript "+name, []byte(expected.specified), v5ReplayRules(name)); string(got) != expected.scoped {
			t.Errorf("scoped V5 transcript %s:\n%s\nwant:\n%s", name, got, expected.scoped)
		}
	}
}

// Every difference outside the reviewed classes still fails the comparison.
func TestV5ScopeRulesDetectEveryOtherDifference(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		baseline string
		mutate   func(string) string
	}{
		"no review after the push": {"stale-review-on-push", func(transcript string) string {
			return dropLines(transcript, "inputs=[issue #1, pull_request #2 at commit-2,", "APPROVED commit-2")
		}},
		"the push review at the stale head": {"stale-review-on-push", func(transcript string) string {
			return strings.Replace(transcript, "stage=review inputs=[issue #1, pull_request #2 at commit-2,", "stage=review inputs=[issue #1, pull_request #2 at commit-1,", 1)
		}},
		"the push reviewed by the Developer": {"stale-review-on-push", func(transcript string) string {
			return strings.Replace(transcript, "profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-2,", "profile=developer role=DEVELOPER stage=review inputs=[issue #1, pull_request #2 at commit-2,", 1)
		}},
		"the COMPLETED label left on during the second review": {"stale-review-on-push", func(transcript string) string {
			return dropLines(transcript, "DELETE /repos/acme/widgets/issues/1/labels/omnigrex:pr-ready")
		}},
		"no Stage label for the second review": {"stale-review-on-push", func(transcript string) string {
			return dropLines(transcript, `19. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"`, `21. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing`)
		}},
		"no CI wait after the push": {"stale-review-on-push", func(transcript string) string {
			return dropLines(transcript, `15. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-ci"`, `18. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-ci`)
		}},
		"the second review before its check run": {"stale-review-on-push", func(transcript string) string {
			const check = `  17. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="success" head_sha="commit-2" name="ci" status="completed"` + "\n"
			const review = `  20. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="APPROVED"` + "\n"
			return strings.Replace(strings.Replace(transcript, check, "", 1), review, review+check, 1)
		}},
		"a check run missing": {"stale-review-on-push", func(transcript string) string {
			return dropLines(transcript, `  commit-2 "ci" completed success`)
		}},
		"no resumed Turn": {"handoff-and-resume", func(transcript string) string {
			return dropLines(transcript, "  2. profile=developer")
		}},
		"the resumed Turn in another Stage": {"handoff-and-resume", func(transcript string) string {
			return strings.Replace(transcript, "  2. profile=developer role=DEVELOPER stage=development", "  2. profile=developer role=DEVELOPER stage=review_fix", 1)
		}},
		"the resume label left on": {"handoff-and-resume", func(transcript string) string {
			return dropLines(transcript, "DELETE /repos/acme/widgets/issues/1/labels/omnigrex:run")
		}},
		"the Human Handoff label left on": {"handoff-and-resume", func(transcript string) string {
			return dropLines(transcript, "DELETE /repos/acme/widgets/issues/1/labels/omnigrex:needs-human")
		}},
		"no Human Handoff comment": {"handoff-and-resume", func(transcript string) string {
			transcript = dropLines(transcript, `8. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class="omnigrex"`)
			return strings.Replace(transcript, "    comment omnigrex-developer[bot] omnigrex\n    comment alice unmarked\n", "    comment alice unmarked\n", 1)
		}},
		"no resumed publication": {"handoff-and-resume", func(transcript string) string {
			transcript = dropLines(transcript, `after="commit-2" before="commit-1"`)
			return strings.Replace(transcript, "head=omnigrex/issue-1@commit-2", "head=omnigrex/issue-1@commit-1", 1)
		}},
		"a resumed Turn by the comment alone": {"handoff-and-resume", func(transcript string) string {
			return dropLines(transcript, `10. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:run"`)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			want := v3Scoped(t, "golden "+tc.baseline, readGolden(t, tc.baseline), v5GoldenRules(tc.baseline))
			mutated := tc.mutate(v5Baselines[tc.baseline].specified)
			if mutated == v5Baselines[tc.baseline].specified {
				t.Fatal("the mutation changes nothing")
			}
			if got := v3Scoped(t, "mutated V5 transcript", []byte(mutated), v5ReplayRules(tc.baseline)); bytes.Equal(got, want) {
				t.Errorf("the scope rules hide the difference %q", name)
			}
		})
	}
}
