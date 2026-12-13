package configurabletarget_test

// How V1's baseline replays are compared with the legacy goldens (plan
// sections 6.2-6.4 and 8, testdata/baseline/DIVERGENCES.md of package
// scenario).
//
// Both transcripts first pass baseline.Normalize, the mechanical waivers of
// the reviewed divergence map (entries 7 and 12). Then each side passes its
// own scope rules below, and the results must be byte-equal. A rule never
// keeps lines it does not name: every line outside its class stays compared,
// in order. Rules are one-sided on purpose: a rule for legacy-only lines runs
// only on the golden, so the V1 replay may not contain such lines, and the
// rule for V1-only lines runs only on the replay. Every rule must rewrite its
// side, so no rule is dead.
//
// Golden side:
//
//   - Binding label (DIVERGENCES entry 1): the human's addition of the start
//     label omnigrex:run is compared as the binding label, and the Developer
//     App's later removal of it, with the label in the final projection, is
//     not compared.
//   - Stage names (entry 4): the legacy implementation Stage is the V1
//     Definition's development Stage.
//   - V1 scope, later Stages and Stage presentation: the legacy golden goes
//     on after the Developer's hand-off into the legacy review Stage, which
//     waits for CI. V1's Definition has one development Stage whose outcome
//     ends the Attempt, no Stage status label (V2, Q19), and no CI Stage (V4).
//     So the Omnigrex label changes of omnigrex:developing (the legacy Stage
//     label of the development Stage), omnigrex:reviewing (entry 6 on the
//     Change Proposal), and omnigrex:waiting-for-ci (entry 7), and those
//     labels in the projection, are not compared. V2 compares the Stage
//     label and review again, V4 the CI wait, and F2's template compares all
//     of them under entries 6 and 7.
//   - V1 scope, comments (entry 11): the legacy summary comment on the
//     Change Proposal and the CI progress comments on the Issue and the
//     Change Proposal are not compared. The V1 Definition configures no
//     comment and must post none: the rule runs only on the golden.
//
// Replay side:
//
//   - Binding label (entry 1): the human's addition of omnigrex:workflow:x is
//     compared as the binding label; the label stays on the Issue as the
//     projection of the binding and is not compared in the projection. An
//     Omnigrex App's removal of it is no part of the class and stays
//     compared.
//   - V1 scope, COMPLETED projection (Q19, Q28): the Developer App's addition
//     of omnigrex:completed to the Issue, and the label in the projection,
//     are not compared, because the legacy Workflow does not complete at
//     this point. The replay's own checks require it.
//
// Everything else is compared: the human mutations, the Developer App's
// publication push and Pull Request, the admissions with their Profile, Role,
// Stage, and inputs, the Issue and Pull Request states, authors, heads,
// bases, remaining labels, comments, and reviews, and the check runs.

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/baseline"
)

const (
	legacyStartLabel = "omnigrex:run"
	bindingLabelX    = "omnigrex:workflow:x"
	bindingLabelY    = "omnigrex:workflow:y"
	completedLabel   = "omnigrex:completed"
	// bindingSymbol names the start label of either coordinator in a scoped
	// transcript.
	bindingSymbol = "<binding label>"
)

// v1ActivationToPR is the transcript V1 specifies for activation-to-pr and
// duplicate-binding-delivery after baseline.Normalize: the maintainer opens
// and binds the Issue, the Developer publishes and opens the Change
// Proposal, and its published outcome completes the Attempt, which the
// Developer App projects as omnigrex:completed on the Issue. The binding
// label stays. No comment is posted and nothing is labelled on the Change
// Proposal.
const v1ActivationToPR = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:workflow:x"
  3. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-1" before="none" branch="omnigrex/issue-1"
  4. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/issue-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:completed"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
issues:
  #1 open labels=["omnigrex:completed" "omnigrex:workflow:x"]
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-1 base=main labels=[]
check runs:
  (none)
`

// scopedActivationToPR is what both sides of activation-to-pr compare as.
const scopedActivationToPR = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="<binding label>"
  3. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-1" before="none" branch="omnigrex/issue-1"
  4. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/issue-1"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
issues:
  #1 open labels=[]
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-1 base=main labels=[]
check runs:
  (none)
`

// scopeRule is one reviewed reason why some lines of one side are not
// compared. apply rewrites parts and returns how many lines it changed.
type scopeRule struct {
	id    string
	apply func(*transcriptParts) int
}

func goldenRules() []scopeRule {
	return []scopeRule{
		{"DIVERGENCES 1. Binding label", bindingLabel(legacyStartLabel, true)},
		{"DIVERGENCES 4. Stage names", stageName("implementation", "development")},
		{"V1 scope: later legacy Stages and Stage labels (DIVERGENCES 6, 7)", omnigrexLabels([]int{1, 2}, "omnigrex:developing", "omnigrex:reviewing", "omnigrex:waiting-for-ci")},
		{"V1 scope: legacy comments (DIVERGENCES 11)", omnigrexComments},
	}
}

func replayRules() []scopeRule {
	return []scopeRule{
		{"DIVERGENCES 1. Binding label", bindingLabel(bindingLabelX, false)},
		{"V1 scope: COMPLETED projection", omnigrexLabels([]int{1}, completedLabel)},
	}
}

// scoped normalizes transcript and applies rules, failing the test for a
// rule that changes nothing.
func scoped(t *testing.T, side string, transcript []byte, rules []scopeRule) []byte {
	t.Helper()
	parts := parseTranscript(t, baseline.Normalize(bytes.Clone(transcript)))
	for _, rule := range rules {
		if rule.apply(&parts) == 0 {
			t.Errorf("scope rule %q changes nothing on the %s; a dead rule could only hide a later difference", rule.id, side)
		}
	}
	return parts.render()
}

// compareWithLegacyGolden compares a V1 replay of baseline scenario name
// with its legacy golden under the scope rules.
func compareWithLegacyGolden(t *testing.T, name string, replay []byte) {
	t.Helper()
	want := scoped(t, "golden "+name, readGolden(t, name), goldenRules())
	got := scoped(t, "V1 replay", replay, replayRules())
	if !bytes.Equal(got, want) {
		t.Errorf("V1 replay of %s differs from its legacy golden under the reviewed scope rules\n--- scoped golden\n%s+++ scoped replay\n%s\nraw replay:\n%s", name, want, got, replay)
	}
}

func readGolden(t *testing.T, name string) []byte {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("..", "testdata", "baseline", name+".golden"))
	if err != nil {
		t.Fatalf("read golden %s: %v", name, err)
	}
	return content
}

// The scope rules on the goldens themselves: they rewrite exactly the lines
// named above and keep everything else.
func TestScopeRulesOnTheLegacyGoldens(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"activation-to-pr", "duplicate-binding-delivery"} {
		if got := scoped(t, "golden "+name, readGolden(t, name), goldenRules()); string(got) != scopedActivationToPR {
			t.Errorf("scoped golden %s:\n%s\nwant:\n%s", name, got, scopedActivationToPR)
		}
	}
}

// The transcript V1 specifies passes the comparison, so the comparison is
// satisfiable without weakening it.
func TestScopeRulesAcceptTheSpecifiedV1Transcript(t *testing.T) {
	t.Parallel()
	if got := scoped(t, "V1 transcript", []byte(v1ActivationToPR), replayRules()); string(got) != scopedActivationToPR {
		t.Fatalf("scoped V1 transcript:\n%s\nwant:\n%s", got, scopedActivationToPR)
	}
}

// Every difference outside the reviewed classes still fails the comparison.
func TestScopeRulesDetectEveryOtherDifference(t *testing.T) {
	t.Parallel()
	want := scoped(t, "golden activation-to-pr", readGolden(t, "activation-to-pr"), goldenRules())
	for name, mutate := range map[string]func(string) string{
		"no Change Proposal": func(transcript string) string {
			transcript = dropLines(transcript, "PUSH /repos/acme/widgets/git/refs", "POST /repos/acme/widgets/pulls", "  #2 open")
			return strings.Replace(transcript, "pull requests:\n", "pull requests:\n  (none)\n", 1)
		},
		"Change Proposal closed": func(transcript string) string {
			return strings.Replace(transcript, "  #2 open", "  #2 closed", 1)
		},
		"another branch": func(transcript string) string {
			return strings.ReplaceAll(transcript, "omnigrex/issue-1", "omnigrex/x-1")
		},
		"two pushes": func(transcript string) string {
			return strings.Replace(transcript, "  4. omnigrex-developer[bot] POST /repos/acme/widgets/pulls",
				"  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after=\"commit-2\" before=\"commit-1\" branch=\"omnigrex/issue-1\"\n  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls", 1)
		},
		"another Stage": func(transcript string) string {
			return strings.Replace(transcript, "stage=development", "stage=implementation", 1)
		},
		"another Role": func(transcript string) string {
			return strings.Replace(transcript, "role=DEVELOPER", "role=REVIEWER", 1)
		},
		"another input": func(transcript string) string {
			return strings.Replace(transcript, "inputs=[issue #1]", "inputs=[issue #1, pull_request #2 at commit-1]", 1)
		},
		"a second admission": func(transcript string) string {
			return strings.Replace(transcript, "issues:\n", "  2. profile=reviewer role=REVIEWER stage=review inputs=[issue #1]\nissues:\n", 1)
		},
		"an Omnigrex comment": func(transcript string) string {
			transcript = strings.Replace(transcript, "  5. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels",
				"  5. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class=\"omnigrex\"\n  6. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels", 1)
			return strings.Replace(transcript, "\"omnigrex:workflow:x\"]\n", "\"omnigrex:workflow:x\"]\n    comment omnigrex-developer[bot] omnigrex\n", 1)
		},
		"a Stage label": func(transcript string) string {
			transcript = strings.Replace(transcript, "  5. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels",
				"  5. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels=\"omnigrex:developing\"\n  6. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels", 1)
			return strings.Replace(transcript, "[\"omnigrex:completed\" ", "[\"omnigrex:completed\" \"omnigrex:developing\" ", 1)
		},
		"a label on the Change Proposal": func(transcript string) string {
			return strings.Replace(transcript, "base=main labels=[]", "base=main labels=[\"omnigrex:completed\"]", 1)
		},
		"the binding label removed by the Developer App": func(transcript string) string {
			transcript = strings.Replace(transcript, "  5. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels",
				"  5. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:workflow:x labels=\"omnigrex:workflow:x\"\n  6. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels", 1)
			return strings.Replace(transcript, " \"omnigrex:workflow:x\"]\n", "]\n", 1)
		},
		"a binding label added by an App": func(transcript string) string {
			return strings.Replace(transcript, "  2. alice POST", "  2. omnigrex-developer[bot] POST", 1)
		},
		"no binding label": func(transcript string) string {
			transcript = dropLines(transcript, "alice POST /repos/acme/widgets/issues/1/labels")
			return strings.Replace(transcript, " \"omnigrex:workflow:x\"", "", 1)
		},
		"Issue closed": func(transcript string) string {
			return strings.Replace(transcript, "  #1 open", "  #1 closed", 1)
		},
		"a review": func(transcript string) string {
			return strings.Replace(transcript, "base=main labels=[]\n", "base=main labels=[]\n    review omnigrex-reviewer[bot] APPROVED commit-1\n", 1)
		},
		"a check run": func(transcript string) string {
			return strings.Replace(transcript, "check runs:\n  (none)\n", "check runs:\n  commit-1 \"ci\" completed success\n", 1)
		},
	} {
		mutated := mutate(v1ActivationToPR)
		if mutated == v1ActivationToPR {
			t.Fatalf("%s: the mutation does not change the V1 transcript", name)
		}
		parts := parseTranscript(t, baseline.Normalize([]byte(mutated)))
		for _, rule := range replayRules() {
			rule.apply(&parts)
		}
		if got := parts.render(); bytes.Equal(got, want) {
			t.Errorf("%s: the comparison accepts the difference:\n%s", name, mutated)
		}
	}
}

func dropLines(transcript string, fragments ...string) string {
	var kept []string
	for _, line := range strings.SplitAfter(transcript, "\n") {
		if !slices.ContainsFunc(fragments, func(fragment string) bool { return strings.Contains(line, fragment) }) {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "")
}

// transcriptParts is a transcript split into its five sections. Mutations
// and admissions keep their text without their numbers; the other sections
// keep their lines as rendered.
type transcriptParts struct {
	mutations, admissions []string
	issues, pulls, checks []string
}

var (
	sectionOrder   = []string{"mutations:", "admissions:", "issues:", "pull requests:", "check runs:"}
	numberedEntry  = regexp.MustCompile(`^  \d+\. (.*)$`)
	mutationFields = regexp.MustCompile(`^(\S+) (\S+) (\S+)(.*)$`)
	omnigrexApp    = regexp.MustCompile(`^omnigrex-[a-z0-9-]+\[bot\]$`)
	issueLabels    = regexp.MustCompile(`^/repos/acme/widgets/issues/\d+/labels$`)
	labelList      = regexp.MustCompile(` labels=\[([^\]]*)\]$`)
	projectedNote  = regexp.MustCompile(`^    comment (\S+) (\S+)$`)
)

func parseTranscript(t *testing.T, transcript []byte) transcriptParts {
	t.Helper()
	var parts transcriptParts
	section := -1
	for _, line := range strings.Split(strings.TrimSuffix(string(transcript), "\n"), "\n") {
		if index := slices.Index(sectionOrder, line); index >= 0 {
			if index != section+1 {
				t.Fatalf("transcript section %q out of order:\n%s", line, transcript)
			}
			section = index
			continue
		}
		if section < 0 || !strings.HasPrefix(line, "  ") {
			t.Fatalf("unexpected transcript line %q:\n%s", line, transcript)
		}
		if line == "  (none)" {
			continue
		}
		switch section {
		case 0, 1:
			match := numberedEntry.FindStringSubmatch(line)
			if match == nil {
				t.Fatalf("unnumbered transcript entry %q", line)
			}
			if section == 0 {
				parts.mutations = append(parts.mutations, match[1])
			} else {
				parts.admissions = append(parts.admissions, match[1])
			}
		case 2:
			parts.issues = append(parts.issues, line)
		case 3:
			parts.pulls = append(parts.pulls, line)
		case 4:
			parts.checks = append(parts.checks, line)
		}
	}
	if section != len(sectionOrder)-1 {
		t.Fatalf("transcript has %d of %d sections:\n%s", section+1, len(sectionOrder), transcript)
	}
	return parts
}

func (parts transcriptParts) render() []byte {
	var out strings.Builder
	numbered := func(title string, entries []string) {
		out.WriteString(title + "\n")
		if len(entries) == 0 {
			out.WriteString("  (none)\n")
		}
		for index, entry := range entries {
			fmt.Fprintf(&out, "  %d. %s\n", index+1, entry)
		}
	}
	plain := func(title string, lines []string) {
		out.WriteString(title + "\n")
		if len(lines) == 0 {
			out.WriteString("  (none)\n")
		}
		for _, line := range lines {
			out.WriteString(line + "\n")
		}
	}
	numbered("mutations:", parts.mutations)
	numbered("admissions:", parts.admissions)
	plain("issues:", parts.issues)
	plain("pull requests:", parts.pulls)
	plain("check runs:", parts.checks)
	return []byte(out.String())
}

// mutation splits a mutation entry into actor, method, path, and details.
func mutation(entry string) (actor, method, path, details string) {
	match := mutationFields.FindStringSubmatch(entry)
	if match == nil {
		return "", "", "", ""
	}
	return match[1], match[2], match[3], match[4]
}

func labelDetail(label string) string { return " labels=" + strconv.Quote(label) }

// isLabelChange reports whether entry adds or removes label on an Issue or
// Pull Request.
func isLabelChange(entry, label string) bool {
	_, method, path, details := mutation(entry)
	switch method {
	case "POST":
		return issueLabels.MatchString(path) && details == labelDetail(label)
	case "DELETE":
		return issueLabels.MatchString(strings.TrimSuffix(path, "/"+label)) && strings.HasSuffix(path, "/"+label) && details == labelDetail(label)
	}
	return false
}

// bindingLabel rewrites a human's addition of start to the Work Item Issue
// to bindingSymbol and drops start from its projected labels. The legacy
// coordinator consumes its start label, so on the golden side, where
// consumed is set, the rule also drops an Omnigrex App's removal of start.
// V1 keeps the binding label, so on the replay side an App's removal of it
// stays compared and fails the comparison.
func bindingLabel(start string, consumed bool) func(*transcriptParts) int {
	return func(parts *transcriptParts) int {
		changed := 0
		var kept []string
		for _, entry := range parts.mutations {
			actor, method, path, _ := mutation(entry)
			switch {
			case !onItems(path, []int{1}):
			case method == "POST" && !strings.HasSuffix(actor, "[bot]") && isLabelChange(entry, start):
				entry = strings.TrimSuffix(entry, labelDetail(start)) + labelDetail(bindingSymbol)
				changed++
			case consumed && method == "DELETE" && omnigrexApp.MatchString(actor) && isLabelChange(entry, start):
				changed++
				continue
			}
			kept = append(kept, entry)
		}
		parts.mutations = kept
		return changed + dropProjectedLabels(parts, []int{1}, start)
	}
}

// omnigrexLabels drops every Omnigrex App addition or removal of the labels
// on the Issues or Pull Requests numbered numbers, and the labels from their
// projection.
func omnigrexLabels(numbers []int, labels ...string) func(*transcriptParts) int {
	return func(parts *transcriptParts) int {
		changed := 0
		var kept []string
		for _, entry := range parts.mutations {
			actor, _, path, _ := mutation(entry)
			if omnigrexApp.MatchString(actor) && onItems(path, numbers) && slices.ContainsFunc(labels, func(label string) bool { return isLabelChange(entry, label) }) {
				changed++
				continue
			}
			kept = append(kept, entry)
		}
		parts.mutations = kept
		return changed + dropProjectedLabels(parts, numbers, labels...)
	}
}

// onItems reports whether path is below the Issue or Pull Request of one of
// numbers.
func onItems(path string, numbers []int) bool {
	return slices.ContainsFunc(numbers, func(number int) bool {
		return strings.HasPrefix(path, fmt.Sprintf("/repos/acme/widgets/issues/%d/", number))
	})
}

// omnigrexComments drops every comment an Omnigrex App posts with an
// Omnigrex marker, and those comments from the projection.
func omnigrexComments(parts *transcriptParts) int {
	changed := 0
	var kept []string
	for _, entry := range parts.mutations {
		actor, method, path, details := mutation(entry)
		if omnigrexApp.MatchString(actor) && method == "POST" && regexp.MustCompile(`^/repos/acme/widgets/issues/\d+/comments$`).MatchString(path) && details == ` class="omnigrex"` {
			changed++
			continue
		}
		kept = append(kept, entry)
	}
	parts.mutations = kept
	for _, lines := range []*[]string{&parts.issues, &parts.pulls} {
		var keptLines []string
		for _, line := range *lines {
			if match := projectedNote.FindStringSubmatch(line); match != nil && omnigrexApp.MatchString(match[1]) && match[2] == "omnigrex" {
				changed++
				continue
			}
			keptLines = append(keptLines, line)
		}
		*lines = keptLines
	}
	return changed
}

// stageName rewrites the admitted Stage from to to.
func stageName(from, to string) func(*transcriptParts) int {
	return func(parts *transcriptParts) int {
		changed := 0
		for index, entry := range parts.admissions {
			if rewritten := strings.Replace(entry, " stage="+from+" ", " stage="+to+" ", 1); rewritten != entry {
				parts.admissions[index] = rewritten
				changed++
			}
		}
		return changed
	}
}

// dropProjectedLabels drops labels from the label lists of the projected
// Issues and Pull Requests numbered numbers.
func dropProjectedLabels(parts *transcriptParts, numbers []int, labels ...string) int {
	changed := 0
	for _, lines := range [][]string{parts.issues, parts.pulls} {
		for index, line := range lines {
			match := labelList.FindStringSubmatchIndex(line)
			if match == nil || !slices.ContainsFunc(numbers, func(number int) bool { return strings.HasPrefix(line, fmt.Sprintf("  #%d ", number)) }) {
				continue
			}
			var kept []string
			for rest := line[match[2]:match[3]]; rest != ""; rest = strings.TrimPrefix(rest, " ") {
				quoted, err := strconv.QuotedPrefix(rest)
				if err != nil {
					break
				}
				rest = rest[len(quoted):]
				label, _ := strconv.Unquote(quoted)
				if slices.Contains(labels, label) {
					changed++
					continue
				}
				kept = append(kept, quoted)
			}
			lines[index] = line[:match[0]] + " labels=[" + strings.Join(kept, " ") + "]"
		}
	}
	return changed
}
