package configurabletarget_test

// Phase-two V2: review-approve, compared with its legacy golden under the
// reviewed scope rules of V2, as V1's activation-to-pr is in parity_test.go.
//
// V2 reaches review approval through two chained Stages: the development
// Stage's published outcome emits proposal.published by its omnigrex_event
// action, which activates the review Stage, whose approved outcome of kind
// review_approved ends the Attempt (Q4, Q5). Each Stage shows its
// status_label while its activation is active (Q19), which reproduces the
// legacy omnigrex:developing and omnigrex:reviewing labels on the Issue.
//
// The legacy flow waits for CI between development and review, and V2 does
// not (the required-checks gate is V4's Stage kind github_checks). So the
// legacy Reviewer Turn starts after the check run, and V2's before it. That
// ordering, and the legacy Workflow's waiting-for-ci label, are out of V2's
// scope: the check run's mutation is not compared on either side, while the
// check runs section is. Everything else is compared.

import (
	"bytes"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// completedSymbol names the COMPLETED projection of either coordinator in a
// scoped transcript: the legacy omnigrex:pr-ready, V2's omnigrex:completed
// (DIVERGENCES entry 6: Stage and outcome labels are configurable).
const completedSymbol = "<completed label>"

// v2ReviewApprove is the transcript V2 specifies for review-approve after
// baseline.Normalize. The order of Omnigrex label changes within one run of
// consecutive label changes is free (DIVERGENCES entry 6).
const v2ReviewApprove = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:workflow:x"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-1" before="none" branch="omnigrex/issue-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/issue-1"
  6. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  7. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  8. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="APPROVED"
  9. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  10. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:completed"
  11. github-actions[bot] POST /repos/acme/widgets/check-runs conclusion="success" head_sha="commit-1" name="ci" status="completed"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
  2. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-1]
issues:
  #1 open labels=["omnigrex:completed" "omnigrex:workflow:x"]
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-1 base=main labels=[]
    review omnigrex-reviewer[bot] APPROVED commit-1
check runs:
  commit-1 "ci" completed success
`

// scopedReviewApprove is what both sides of review-approve compare as.
const scopedReviewApprove = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="<binding label>"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-1" before="none" branch="omnigrex/issue-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/issue-1"
  6. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  7. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"
  8. omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="APPROVED"
  9. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"
  10. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="<completed label>"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
  2. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-1]
issues:
  #1 open labels=["<completed label>"]
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-1 base=main labels=[]
    review omnigrex-reviewer[bot] APPROVED commit-1
check runs:
  commit-1 "ci" completed success
`

func v2GoldenRules() []scopeRule {
	return []scopeRule{
		{"DIVERGENCES 1. Binding label", bindingLabel(legacyStartLabel, true)},
		{"DIVERGENCES 4. Stage names", stageName("implementation", "development")},
		{"DIVERGENCES 6. Stage labels on the Change Proposal", omnigrexLabels([]int{2}, "omnigrex:reviewing", "omnigrex:waiting-for-ci", "omnigrex:pr-ready")},
		{"V2 scope: the CI gate's label (DIVERGENCES 7, V4)", omnigrexLabels([]int{1}, "omnigrex:waiting-for-ci")},
		{"V2 scope: the CI gate's ordering (V4)", checkRunMutations},
		{"V2 scope: legacy comments (DIVERGENCES 11)", omnigrexComments},
		{"DIVERGENCES 6. COMPLETED label", renameLabel([]int{1}, "omnigrex:pr-ready", completedSymbol)},
	}
}

func v2ReplayRules() []scopeRule {
	return []scopeRule{
		{"DIVERGENCES 1. Binding label", bindingLabel(bindingLabelX, false)},
		{"V2 scope: the CI gate's ordering (V4)", checkRunMutations},
		{"DIVERGENCES 6. COMPLETED label", renameLabel([]int{1}, completedLabel, completedSymbol)},
	}
}

// v2Scoped is scoped with the order of Omnigrex label changes canonical
// within each run of consecutive label changes (DIVERGENCES entry 6).
func v2Scoped(t *testing.T, side string, transcript []byte, rules []scopeRule) []byte {
	t.Helper()
	parts := parseTranscript(t, scoped(t, side, transcript, rules))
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

func compareReviewApproveWithLegacyGolden(t *testing.T, replay []byte) {
	t.Helper()
	want := v2Scoped(t, "golden review-approve", readGolden(t, "review-approve"), v2GoldenRules())
	got := v2Scoped(t, "V2 replay", replay, v2ReplayRules())
	if !bytes.Equal(got, want) {
		t.Errorf("V2 replay of review-approve differs from its legacy golden under the reviewed scope rules\n--- scoped golden\n%s+++ scoped replay\n%s\nraw replay:\n%s", want, got, replay)
	}
}

// checkRunMutations drops CI's check run mutations; the check runs section
// stays compared.
func checkRunMutations(parts *transcriptParts) int {
	changed := 0
	var kept []string
	for _, entry := range parts.mutations {
		if actor, method, path, _ := mutation(entry); actor == "github-actions[bot]" && method == "POST" && path == "/repos/acme/widgets/check-runs" {
			changed++
			continue
		}
		kept = append(kept, entry)
	}
	parts.mutations = kept
	return changed
}

// renameLabel rewrites an Omnigrex App's changes of label from on the
// Issues numbered numbers, and its projection there, to to.
func renameLabel(numbers []int, from, to string) func(*transcriptParts) int {
	return func(parts *transcriptParts) int {
		changed := 0
		for index, entry := range parts.mutations {
			if actor, _, path, _ := mutation(entry); omnigrexApp.MatchString(actor) && onItems(path, numbers) && isLabelChange(entry, from) {
				entry = strings.Replace(entry, "/labels/"+from+" ", "/labels/"+to+" ", 1)
				parts.mutations[index] = strings.TrimSuffix(entry, labelDetail(from)) + labelDetail(to)
				changed++
			}
		}
		for _, lines := range [][]string{parts.issues, parts.pulls} {
			for index, line := range lines {
				if slices.ContainsFunc(numbers, func(number int) bool { return strings.HasPrefix(line, "  #"+strconv.Itoa(number)+" ") }) {
					if rewritten := strings.Replace(line, `"`+from+`"`, `"`+to+`"`, 1); rewritten != line {
						lines[index] = rewritten
						changed++
					}
				}
			}
		}
		return changed
	}
}

func TestV2ScopeRulesOnTheReviewApproveGolden(t *testing.T) {
	if got := v2Scoped(t, "golden review-approve", readGolden(t, "review-approve"), v2GoldenRules()); string(got) != scopedReviewApprove {
		t.Errorf("scoped golden review-approve:\n%s\nwant:\n%s", got, scopedReviewApprove)
	}
}

func TestV2ScopeRulesAcceptTheSpecifiedV2Transcript(t *testing.T) {
	if got := v2Scoped(t, "V2 transcript", []byte(v2ReviewApprove), v2ReplayRules()); string(got) != scopedReviewApprove {
		t.Fatalf("scoped V2 transcript:\n%s\nwant:\n%s", got, scopedReviewApprove)
	}
}

// Every difference outside the reviewed classes still fails the comparison.
func TestV2ScopeRulesDetectEveryOtherDifference(t *testing.T) {
	for name, mutate := range map[string]func(string) string{
		"no review": func(transcript string) string {
			return dropLines(transcript, `pulls/2/reviews state="APPROVED"`, "    review omnigrex-reviewer[bot]")
		},
		"a human's review": func(transcript string) string {
			return strings.ReplaceAll(transcript, "omnigrex-reviewer[bot]", "alice")
		},
		"no Reviewer admission": func(transcript string) string {
			return dropLines(transcript, "profile=reviewer role=REVIEWER")
		},
		"no Change Proposal input": func(transcript string) string {
			return strings.Replace(transcript, "inputs=[issue #1, pull_request #2 at commit-1]", "inputs=[issue #1]", 1)
		},
		"no development status label": func(transcript string) string {
			return dropLines(transcript, `labels="omnigrex:developing"`)
		},
		"the review status label stays": func(transcript string) string {
			transcript = dropLines(transcript, "DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing")
			return strings.Replace(transcript, `labels=["omnigrex:completed" "omnigrex:workflow:x"]`, `labels=["omnigrex:completed" "omnigrex:reviewing" "omnigrex:workflow:x"]`, 1)
		},
		"no COMPLETED projection change": func(transcript string) string {
			return dropLines(transcript, `labels="omnigrex:completed"`)
		},
		"COMPLETED before the review": func(transcript string) string {
			lines := strings.Split(transcript, "\n")
			review, completed := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, "pulls/2/reviews") }), slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, `labels="omnigrex:completed"`) })
			lines[review], lines[completed] = lines[completed], lines[review]
			return strings.Join(lines, "\n")
		},
		"an Omnigrex comment": func(transcript string) string {
			return strings.Replace(transcript, "  11. github-actions", "  11. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class=\"omnigrex\"\n  12. github-actions", 1)
		},
		"a label on the Change Proposal": func(transcript string) string {
			return strings.Replace(transcript, "  11. github-actions", "  11. omnigrex-developer[bot] POST /repos/acme/widgets/issues/2/labels labels=\"omnigrex:reviewing\"\n  12. github-actions", 1)
		},
		"the binding label consumed": func(transcript string) string {
			transcript = strings.Replace(transcript, "  11. github-actions", "  11. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:workflow:x labels=\"omnigrex:workflow:x\"\n  12. github-actions", 1)
			return strings.Replace(transcript, `labels=["omnigrex:completed" "omnigrex:workflow:x"]`, `labels=["omnigrex:completed"]`, 1)
		},
		"another check run": func(transcript string) string {
			return strings.Replace(transcript, `completed success`+"\n", "completed failure\n", 1)
		},
	} {
		changed := mutate(v2ReviewApprove)
		if changed == v2ReviewApprove {
			t.Fatalf("%s: the perturbation changes nothing", name)
		}
		if got := v2Scoped(t, "perturbed V2 transcript", []byte(changed), v2ReplayRules()); string(got) == scopedReviewApprove {
			t.Errorf("%s: the scope rules hide the difference", name)
		}
	}
}
