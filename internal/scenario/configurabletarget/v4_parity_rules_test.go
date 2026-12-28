package configurabletarget_test

import (
	"regexp"
	"strings"
)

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
