package configurabletarget_test

import (
	"regexp"
	"strings"
)

// v4GoldenRules are the reviewed V4 scope rules of the legacy golden of
// baseline name.
func v4GoldenRules(name string) []scopeRule {
	rules := []scopeRule{
		{"DIVERGENCES 1. Binding label", bindingLabel(legacyStartLabel, true)},
		{"DIVERGENCES 4. Stage names", ciFixStageNames},
		{"DIVERGENCES 6. State labels on the Change Proposal", omnigrexLabels([]int{2},
			developingLabel, reviewingLabel, waitingForCILabel, "omnigrex:pr-ready", needsHumanLabel)},
		{"DIVERGENCES 11. Comments but the Human Handoff comment on the Issue", commentsButTheHandoffComment(needsHumanLabel)},
	}
	if name == "ci-fail-repair-limit" {
		rules = append(rules, scopeRule{"V4 scope: the fix Turn's status label (F2)", developingAfterTheFirstCheckRun})
	}
	return append(rules, scopeRule{"DIVERGENCES 9. No separate CI Stage: the review label during the CI wait", reviewingDuringTheCIWait})
}

// v4ReplayRules are the reviewed V4 scope rules of a V4 replay of baseline
// name.
func v4ReplayRules(name string) []scopeRule {
	rules := []scopeRule{{"DIVERGENCES 1. Binding label", bindingLabel(bindingLabelX, false)}}
	if name != "ci-timeout" {
		rules = append(rules, scopeRule{"DIVERGENCES 16. CI result as a Turn input", ciEventInputs})
	}
	return rules
}

// ciFixStageNames rewrites the legacy implementation Stage: the first
// admission of it is the development Stage, every later one, a Developer
// Turn that repairs CI, the ci_fix Stage.
func ciFixStageNames(parts *transcriptParts) int {
	changed := 0
	for index, entry := range parts.admissions {
		to := " stage=ci_fix "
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

// issueLabelChange reports whether entry is an Omnigrex App's change of
// label on the Work Item Issue with method.
func issueLabelChange(entry, method, label string) bool {
	actor, got, path, _ := mutation(entry)
	return omnigrexApp.MatchString(actor) && got == method && onItems(path, []int{workItem}) && isLabelChange(entry, label)
}

func isReviewSubmission(entry string) bool {
	_, method, path, _ := mutation(entry)
	return method == "POST" && path == "/repos/acme/widgets/pulls/2/reviews"
}

// reviewingDuringTheCIWait moves the legacy review label out of the CI
// wait. The legacy coordinator adds omnigrex:reviewing to the Issue when
// the Developer hands off, before it waits for CI inside its review Stage,
// and shows omnigrex:waiting-for-ci beside it; V4 shows the review Stage's
// status label only once ci passed. So each legacy addition of
// omnigrex:reviewing that precedes a CI wait moves to just after the wait
// label's removal, where V4's review starts, unless the legacy coordinator
// also removes omnigrex:reviewing with the wait label, because CI failed or
// timed out: then neither review label change remains.
func reviewingDuringTheCIWait(parts *transcriptParts) int {
	changed := 0
	entries := parts.mutations
	for index := 0; index < len(entries); index++ {
		if !issueLabelChange(entries[index], "POST", reviewingLabel) {
			continue
		}
		wait := -1
		for next := index + 1; next < len(entries); next++ {
			if issueLabelChange(entries[next], "POST", waitingForCILabel) {
				wait = next
				break
			}
			if issueLabelChange(entries[next], "DELETE", reviewingLabel) || isReviewSubmission(entries[next]) {
				break
			}
		}
		if wait < 0 {
			continue
		}
		end := -1
		for next := wait + 1; next < len(entries); next++ {
			if issueLabelChange(entries[next], "DELETE", waitingForCILabel) {
				end = next
				break
			}
		}
		if end < 0 {
			continue
		}
		removal := -1
		for next := end - 1; next > index && isOmnigrexLabelChange(entries[next]); next-- {
			if issueLabelChange(entries[next], "DELETE", reviewingLabel) {
				removal = next
			}
		}
		for next := end + 1; next < len(entries) && isOmnigrexLabelChange(entries[next]); next++ {
			if issueLabelChange(entries[next], "DELETE", reviewingLabel) {
				removal = next
			}
		}
		addition := entries[index]
		var kept []string
		for position, entry := range entries {
			if position == index || position == removal {
				continue
			}
			kept = append(kept, entry)
			if position == end && removal < 0 {
				kept = append(kept, addition)
			}
		}
		entries = kept
		changed++
		if removal < 0 {
			index = end // the moved addition, which needs no second look
		} else {
			index--
		}
	}
	parts.mutations = entries
	return changed
}

// developingAfterTheFirstCheckRun drops the Omnigrex App's changes of
// omnigrex:developing on the Issue after CI's first check run: the legacy
// coordinator shows it while a Developer Turn repairs CI, and V4's fixture
// gives ci_fix no status label, as review_fix has none in V3 (V2 rejected a
// status label of two Stages; since V12 fix round 1 Stages may share one).
func developingAfterTheFirstCheckRun(parts *transcriptParts) int {
	changed, checked := 0, false
	var kept []string
	for _, entry := range parts.mutations {
		actor, method, path, _ := mutation(entry)
		if actor == "github-actions[bot]" && (method == "POST" || method == "PATCH") && path == "/repos/acme/widgets/check-runs" {
			checked = true
		}
		if checked && (issueLabelChange(entry, "POST", developingLabel) || issueLabelChange(entry, "DELETE", developingLabel)) {
			changed++
			continue
		}
		kept = append(kept, entry)
	}
	parts.mutations = kept
	return changed
}

var ciEvent = regexp.MustCompile(`, event ci\.(passed|failed) from ci at commit-\d+\]$`)

// ciEventInputs drops the CI result event input of the review and ci_fix
// admissions.
func ciEventInputs(parts *transcriptParts) int {
	changed := 0
	for index, entry := range parts.admissions {
		if strings.Contains(entry, " stage=review ") || strings.Contains(entry, " stage=ci_fix ") {
			if rewritten := ciEvent.ReplaceAllString(entry, "]"); rewritten != entry {
				parts.admissions[index] = rewritten
				changed++
			}
		}
	}
	return changed
}
