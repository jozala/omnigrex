package configurabletarget_test

// How the transcript of a baseline scenario is compared with another one,
// a transcript that a test specifies or a legacy golden (plan sections
// 6.2-6.4 and 8, testdata/baseline/DIVERGENCES.md of package scenario).
//
// Both transcripts first pass baseline.Normalize, the mechanical waivers of
// the reviewed divergence map (entries 7 and 12). Then each side passes its
// own scope rules, if it has any, and the results must be byte-equal. A rule
// never keeps lines it does not name: every line outside its class stays
// compared, in order.
//
// The template's comparison with the legacy goldens, with its rules, is in
// template_parity_test.go. The baselines of V1-V7 (TestV1Baseline to
// TestV7Baseline) compare with the transcripts they specify and need no rule.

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
  3. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/w-1 after="commit-1" before="none" branch="omnigrex/w-1"
  4. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/w-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:completed"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
issues:
  #1 open labels=["omnigrex:completed" "omnigrex:workflow:x"]
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/w-1@commit-1 base=main labels=[]
check runs:
  (none)
`

// scopeRule is one reviewed reason why some lines of one side are not
// compared. apply rewrites parts and returns how many lines it changed.
type scopeRule struct {
	id    string
	apply func(*transcriptParts) int
}

// normalizedParts is transcript after baseline.Normalize, in its parts.
func normalizedParts(t *testing.T, transcript []byte) transcriptParts {
	t.Helper()
	return parseTranscript(t, baseline.Normalize(bytes.Clone(transcript)))
}

func readGolden(t *testing.T, name string) []byte {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("..", "testdata", "baseline", name+".golden"))
	if err != nil {
		t.Fatalf("read golden %s: %v", name, err)
	}
	return content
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
// to bindingSymbol and drops start from its projected labels. The binding
// label stays on the Issue, so an App's removal of it stays compared and
// fails the comparison.
func bindingLabel(start string) func(*transcriptParts) int {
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
