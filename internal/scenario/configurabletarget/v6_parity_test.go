package configurabletarget_test

// Phase-two V6: clarification-round-trip and non-user-comment-not-an-answer,
// compared with their legacy goldens under the reviewed scope rules of V6,
// as V2's review-approve is in v2_parity_test.go.
//
// V6 reaches the round trip with one development Stage whose Developer asks
// through request_clarification and declares needs_input; the maintainer's
// answer ends the wait, and the same activation continues in the same Agent
// Session with the answer, publishes, and declares published, which ends the
// Attempt. The development Stage's status_label reproduces the legacy
// omnigrex:developing, the question and the receipt are the clarification
// adapter's Omnigrex comments, and the waiting projection reproduces the
// legacy omnigrex:waiting-for-input (decision 0069; DIVERGENCES entry 7
// would allow it to differ, and V6 keeps it).
//
// Golden side, beside V1's binding label and Stage name rules:
//
//   - V6 scope, later Stages (round trip only): the legacy golden goes on
//     after the Developer's hand-off into the legacy review Stage, which
//     waits for CI. V6's Definition ends the Attempt with the published
//     outcome, so the Omnigrex label changes of omnigrex:reviewing (entry
//     6 on the Change Proposal) and omnigrex:waiting-for-ci (entry 7), and
//     those labels in the projection, are not compared.
//   - V6 scope, comments after the Change Proposal (round trip only, entry
//     11): the legacy summary comment on the Change Proposal and the CI
//     progress comments on the Issue and the Change Proposal, every Omnigrex
//     comment after the Change Proposal opened, are not compared. The
//     question and the receipt before it stay compared, in their order
//     relative to the human comments.
//
// Replay side, beside V1's binding label rule:
//
//   - V6 scope, COMPLETED projection (round trip only): the Developer App's
//     addition of omnigrex:completed, and the label in the projection, are
//     not compared, because the legacy Workflow does not complete at this
//     point. The replay's own checks require it.
//
// Both sides are canonical in the order of Omnigrex label changes relative
// to each other and to Omnigrex comments (entry 6): within each run of
// consecutive Omnigrex label changes and Omnigrex comments, the comments
// keep their order and come first, and the label changes follow, sorted.
// Everything else is compared: the human mutations and comments, the
// question and receipt comments, the waiting projection's addition and
// removal, the publication, the admissions with the answer input of the
// continued Turn, and the Issue and Pull Request states.

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// v6ClarificationRoundTrip is the transcript V6 specifies for
// clarification-round-trip after baseline.Normalize.
const v6ClarificationRoundTrip = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:workflow:x"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class="omnigrex"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-input"
  6. alice POST /repos/acme/widgets/issues/1/comments class="unmarked"
  7. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class="omnigrex"
  8. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-input labels="omnigrex:waiting-for-input"
  9. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-1" before="none" branch="omnigrex/issue-1"
  10. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/issue-1"
  11. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  12. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:completed"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
  2. profile=developer role=DEVELOPER stage=development inputs=[issue #1, answer-1]
issues:
  #1 open labels=["omnigrex:completed" "omnigrex:workflow:x"]
    comment omnigrex-developer[bot] omnigrex
    comment alice unmarked
    comment omnigrex-developer[bot] omnigrex
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-1 base=main labels=[]
check runs:
  (none)
`

// scopedClarificationRoundTrip is what both sides of the round trip compare
// as.
const scopedClarificationRoundTrip = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="<binding label>"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class="omnigrex"
  4. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-input"
  6. alice POST /repos/acme/widgets/issues/1/comments class="unmarked"
  7. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class="omnigrex"
  8. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-input labels="omnigrex:waiting-for-input"
  9. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-1" before="none" branch="omnigrex/issue-1"
  10. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/issue-1"
  11. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
  2. profile=developer role=DEVELOPER stage=development inputs=[issue #1, answer-1]
issues:
  #1 open labels=[]
    comment omnigrex-developer[bot] omnigrex
    comment alice unmarked
    comment omnigrex-developer[bot] omnigrex
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-1 base=main labels=[]
check runs:
  (none)
`

// v6NonUserCommentNotAnAnswer is the transcript V6 specifies for
// non-user-comment-not-an-answer after baseline.Normalize: the bot's answer
// command is no answer, so nothing responds to it and the activation keeps
// waiting with its Stage status label and its waiting projection.
const v6NonUserCommentNotAnAnswer = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:workflow:x"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class="omnigrex"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-input"
  6. ci-helper[bot] POST /repos/acme/widgets/issues/1/comments class="unmarked"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
issues:
  #1 open labels=["omnigrex:developing" "omnigrex:waiting-for-input" "omnigrex:workflow:x"]
    comment omnigrex-developer[bot] omnigrex
    comment ci-helper[bot] unmarked
pull requests:
  (none)
check runs:
  (none)
`

// scopedNonUserCommentNotAnAnswer is what both sides of
// non-user-comment-not-an-answer compare as.
const scopedNonUserCommentNotAnAnswer = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="<binding label>"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class="omnigrex"
  4. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-input"
  6. ci-helper[bot] POST /repos/acme/widgets/issues/1/comments class="unmarked"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
issues:
  #1 open labels=["omnigrex:developing" "omnigrex:waiting-for-input"]
    comment omnigrex-developer[bot] omnigrex
    comment ci-helper[bot] unmarked
pull requests:
  (none)
check runs:
  (none)
`

func v6GoldenRules(name string) []scopeRule {
	rules := []scopeRule{
		{"DIVERGENCES 1. Binding label", bindingLabel(legacyStartLabel, true)},
		{"DIVERGENCES 4. Stage names", stageName("implementation", "development")},
	}
	if name == "clarification-round-trip" {
		rules = append(rules,
			scopeRule{"V6 scope: later legacy Stages (DIVERGENCES 6, 7)", omnigrexLabels([]int{1, 2}, "omnigrex:reviewing", "omnigrex:waiting-for-ci")},
			scopeRule{"V6 scope: comments after the Change Proposal (DIVERGENCES 11)", omnigrexCommentsAfterProposal},
		)
	}
	return rules
}

func v6ReplayRules(name string) []scopeRule {
	rules := []scopeRule{{"DIVERGENCES 1. Binding label", bindingLabel(bindingLabelX, false)}}
	if name == "clarification-round-trip" {
		rules = append(rules, scopeRule{"V6 scope: COMPLETED projection", omnigrexLabels([]int{1}, completedLabel)})
	}
	return rules
}

// v6Scoped is scoped with the order of Omnigrex label changes relative to
// each other and to Omnigrex comments canonical (DIVERGENCES entry 6).
func v6Scoped(t *testing.T, side string, transcript []byte, rules []scopeRule) []byte {
	t.Helper()
	parts := parseTranscript(t, scoped(t, side, transcript, rules))
	for start := 0; start < len(parts.mutations); {
		end := start
		for end < len(parts.mutations) && (isOmnigrexLabelChange(parts.mutations[end]) || isOmnigrexComment(parts.mutations[end])) {
			end++
		}
		run := parts.mutations[start:end]
		var comments, labels []string
		for _, entry := range run {
			if isOmnigrexComment(entry) {
				comments = append(comments, entry)
			} else {
				labels = append(labels, entry)
			}
		}
		slices.Sort(labels)
		copy(run, append(comments, labels...))
		start = max(end, start+1)
	}
	return parts.render()
}

var commentsPath = regexp.MustCompile(`^/repos/acme/widgets/issues/(\d+)/comments$`)

func isOmnigrexComment(entry string) bool {
	actor, method, path, details := mutation(entry)
	return omnigrexApp.MatchString(actor) && method == "POST" && commentsPath.MatchString(path) && details == ` class="omnigrex"`
}

// omnigrexCommentsAfterProposal drops every Omnigrex comment posted after
// the Change Proposal opened, and as many of the last Omnigrex comments of
// each Issue and Pull Request from the projection.
func omnigrexCommentsAfterProposal(parts *transcriptParts) int {
	changed := 0
	dropped := map[string]int{}
	opened := false
	var kept []string
	for _, entry := range parts.mutations {
		_, method, path, _ := mutation(entry)
		if method == "POST" && path == "/repos/acme/widgets/pulls" {
			opened = true
		}
		if opened && isOmnigrexComment(entry) {
			dropped[commentsPath.FindStringSubmatch(path)[1]]++
			changed++
			continue
		}
		kept = append(kept, entry)
	}
	parts.mutations = kept
	for _, lines := range []*[]string{&parts.issues, &parts.pulls} {
		var keptLines []string
		number := ""
		for index := len(*lines) - 1; index >= 0; index-- {
			line := (*lines)[index]
			if match := projectedNote.FindStringSubmatch(line); match != nil {
				// The item's header precedes its comments: find it.
				for header := index; header >= 0; header-- {
					if strings.HasPrefix((*lines)[header], "  #") {
						number = strings.TrimPrefix(strings.Fields((*lines)[header])[0], "#")
						break
					}
				}
				if omnigrexApp.MatchString(match[1]) && match[2] == "omnigrex" && dropped[number] > 0 {
					dropped[number]--
					changed++
					continue
				}
			}
			keptLines = append([]string{line}, keptLines...)
		}
		*lines = keptLines
	}
	for number, left := range dropped {
		if left != 0 {
			panic(fmt.Sprintf("the projection of #%s has %d fewer Omnigrex comments than the mutations posted", number, left))
		}
	}
	return changed
}

func compareClarificationWithLegacyGolden(t *testing.T, name string, replay []byte) {
	t.Helper()
	want := v6Scoped(t, "golden "+name, readGolden(t, name), v6GoldenRules(name))
	got := v6Scoped(t, "V6 replay", replay, v6ReplayRules(name))
	if !bytes.Equal(got, want) {
		t.Errorf("V6 replay of %s differs from its legacy golden under the reviewed scope rules\n--- scoped golden\n%s+++ scoped replay\n%s\nraw replay:\n%s", name, want, got, replay)
	}
}

var v6Baselines = map[string]struct{ specified, scoped string }{
	"clarification-round-trip":       {v6ClarificationRoundTrip, scopedClarificationRoundTrip},
	"non-user-comment-not-an-answer": {v6NonUserCommentNotAnAnswer, scopedNonUserCommentNotAnAnswer},
}

func TestV6ScopeRulesOnTheClarificationGoldens(t *testing.T) {
	for name, baseline := range v6Baselines {
		if got := v6Scoped(t, "golden "+name, readGolden(t, name), v6GoldenRules(name)); string(got) != baseline.scoped {
			t.Errorf("scoped golden %s:\n%s\nwant:\n%s", name, got, baseline.scoped)
		}
	}
}

func TestV6ScopeRulesAcceptTheSpecifiedV6Transcripts(t *testing.T) {
	for name, baseline := range v6Baselines {
		if got := v6Scoped(t, "V6 transcript "+name, []byte(baseline.specified), v6ReplayRules(name)); string(got) != baseline.scoped {
			t.Errorf("scoped V6 transcript %s:\n%s\nwant:\n%s", name, got, baseline.scoped)
		}
	}
}

// Every difference outside the reviewed classes still fails the comparison.
func TestV6ScopeRulesDetectEveryOtherDifference(t *testing.T) {
	swap := func(transcript, first, second string) string {
		lines := strings.Split(transcript, "\n")
		a := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, first) })
		b := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, second) })
		if a < 0 || b < 0 {
			return transcript
		}
		prefixA, prefixB := lines[a][:strings.Index(lines[a], ". ")+2], lines[b][:strings.Index(lines[b], ". ")+2]
		lines[a], lines[b] = prefixA+strings.SplitN(lines[b], ". ", 2)[1], prefixB+strings.SplitN(lines[a], ". ", 2)[1]
		return strings.Join(lines, "\n")
	}
	for name, tc := range map[string]struct {
		baseline string
		mutate   func(string) string
	}{
		"no answer input": {"clarification-round-trip", func(transcript string) string {
			return strings.Replace(transcript, "inputs=[issue #1, answer-1]", "inputs=[issue #1]", 1)
		}},
		"no continued Turn": {"clarification-round-trip", func(transcript string) string {
			return dropLines(transcript, "inputs=[issue #1, answer-1]")
		}},
		"the continued Turn in another Stage": {"clarification-round-trip", func(transcript string) string {
			return strings.Replace(transcript, "stage=development inputs=[issue #1, answer-1]", "stage=clarification inputs=[issue #1, answer-1]", 1)
		}},
		"no question": {"clarification-round-trip", func(transcript string) string {
			transcript = strings.Replace(transcript, "  4. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class=\"omnigrex\"\n", "", 1)
			return strings.Replace(transcript, "  #1 open labels=[\"omnigrex:completed\" \"omnigrex:workflow:x\"]\n    comment omnigrex-developer[bot] omnigrex\n", "  #1 open labels=[\"omnigrex:completed\" \"omnigrex:workflow:x\"]\n", 1)
		}},
		"no receipt": {"clarification-round-trip", func(transcript string) string {
			transcript = strings.Replace(transcript, "  7. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class=\"omnigrex\"\n", "", 1)
			return strings.Replace(transcript, "    comment alice unmarked\n    comment omnigrex-developer[bot] omnigrex\n", "    comment alice unmarked\n", 1)
		}},
		"the receipt before the answer": {"clarification-round-trip", func(transcript string) string {
			return swap(transcript, "6. alice POST", "7. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments")
		}},
		"no waiting projection": {"clarification-round-trip", func(transcript string) string {
			return dropLines(transcript, `labels/omnigrex:waiting-for-input`, `issues/1/labels labels="omnigrex:waiting-for-input"`)
		}},
		"the waiting projection stays": {"clarification-round-trip", func(transcript string) string {
			transcript = dropLines(transcript, "DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-input")
			return strings.Replace(transcript, `labels=["omnigrex:completed" "omnigrex:workflow:x"]`, `labels=["omnigrex:completed" "omnigrex:waiting-for-input" "omnigrex:workflow:x"]`, 1)
		}},
		"the waiting projection ends after the publication": {"clarification-round-trip", func(transcript string) string {
			return swap(transcript, "DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-input", "PUSH /repos")
		}},
		"publication before the answer": {"clarification-round-trip", func(transcript string) string {
			return swap(transcript, "6. alice POST", "9. omnigrex-developer[bot] PUSH")
		}},
		"an Omnigrex comment after the Change Proposal": {"clarification-round-trip", func(transcript string) string {
			return strings.Replace(transcript, "  12. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels", "  12. omnigrex-developer[bot] POST /repos/acme/widgets/issues/2/comments class=\"omnigrex\"\n  13. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels", 1)
		}},
		"a label on the Change Proposal": {"clarification-round-trip", func(transcript string) string {
			return strings.Replace(transcript, "  12. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels", "  12. omnigrex-developer[bot] POST /repos/acme/widgets/issues/2/labels labels=\"omnigrex:reviewing\"\n  13. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels", 1)
		}},
		"the binding label consumed": {"clarification-round-trip", func(transcript string) string {
			transcript = strings.Replace(transcript, "  12. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels", "  12. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:workflow:x labels=\"omnigrex:workflow:x\"\n  13. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels", 1)
			return strings.Replace(transcript, `labels=["omnigrex:completed" "omnigrex:workflow:x"]`, `labels=["omnigrex:completed"]`, 1)
		}},
		"a receipt for the bot's comment": {"non-user-comment-not-an-answer", func(transcript string) string {
			transcript = strings.Replace(transcript, "  6. ci-helper[bot] POST /repos/acme/widgets/issues/1/comments class=\"unmarked\"\n", "  6. ci-helper[bot] POST /repos/acme/widgets/issues/1/comments class=\"unmarked\"\n  7. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class=\"omnigrex\"\n", 1)
			return strings.Replace(transcript, "    comment ci-helper[bot] unmarked\n", "    comment ci-helper[bot] unmarked\n    comment omnigrex-developer[bot] omnigrex\n", 1)
		}},
		"a Turn for the bot's comment": {"non-user-comment-not-an-answer", func(transcript string) string {
			return strings.Replace(transcript, "  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]\n", "  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]\n  2. profile=developer role=DEVELOPER stage=development inputs=[issue #1, answer-1]\n", 1)
		}},
		"the wait ended by the bot's comment": {"non-user-comment-not-an-answer", func(transcript string) string {
			transcript = strings.Replace(transcript, "  6. ci-helper[bot] POST /repos/acme/widgets/issues/1/comments class=\"unmarked\"\n", "  6. ci-helper[bot] POST /repos/acme/widgets/issues/1/comments class=\"unmarked\"\n  7. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-input labels=\"omnigrex:waiting-for-input\"\n", 1)
			return strings.Replace(transcript, `labels=["omnigrex:developing" "omnigrex:waiting-for-input" "omnigrex:workflow:x"]`, `labels=["omnigrex:developing" "omnigrex:workflow:x"]`, 1)
		}},
		"the activation ended while waiting": {"non-user-comment-not-an-answer", func(transcript string) string {
			transcript = strings.Replace(transcript, "  6. ci-helper[bot] POST /repos/acme/widgets/issues/1/comments class=\"unmarked\"\n", "  6. ci-helper[bot] POST /repos/acme/widgets/issues/1/comments class=\"unmarked\"\n  7. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels=\"omnigrex:developing\"\n", 1)
			return strings.Replace(transcript, `labels=["omnigrex:developing" "omnigrex:waiting-for-input" "omnigrex:workflow:x"]`, `labels=["omnigrex:waiting-for-input" "omnigrex:workflow:x"]`, 1)
		}},
	} {
		specified := v6Baselines[tc.baseline]
		changed := tc.mutate(specified.specified)
		if changed == specified.specified {
			t.Fatalf("%s: the perturbation changes nothing", name)
		}
		if got := v6Scoped(t, "perturbed V6 transcript", []byte(changed), v6ReplayRules(tc.baseline)); string(got) == specified.scoped {
			t.Errorf("%s: the scope rules hide the difference", name)
		}
	}
}
