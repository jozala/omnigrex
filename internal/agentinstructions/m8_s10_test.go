package agentinstructions_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/role"
)

// anIssue matches an Issue, except one that is said to be the Linked Issue.
var anIssue = regexp.MustCompile(`\bIssues?\b`)

// M8 slice S10 (UI-Q8, Q24; M8 plan section 2.2: the Roles' guidance speaks of
// the Work Item): the built-in guidance, which every agent gets before the
// instructions of its Stage, is right for a Work Item without a Linked Issue. It
// sends nobody to "the Issue": requirements stand in the description of the Work
// Item, and people answer in Omnigrex as well as on GitHub. It may name the
// Linked Issue as such. It was red when it was written.
func TestBuiltInGuidanceSpeaksOfTheWorkItem(t *testing.T) {
	told := map[string][]role.ID{}
	var sentences []string
	for _, id := range role.BuiltinPolicyCatalog().Roles() {
		_, text := composedInstructions(t, id)
		for line := range strings.Lines(text) {
			for _, sentence := range strings.SplitAfter(line, ". ") {
				sentence = strings.TrimSpace(sentence)
				if !anIssue.MatchString(strings.ReplaceAll(sentence, "Linked Issue", "")) {
					continue
				}
				if told[sentence] == nil {
					sentences = append(sentences, sentence)
				}
				told[sentence] = append(told[sentence], id)
			}
		}
	}
	for _, sentence := range sentences {
		t.Errorf("the agents of %q are told %q, want the Work Item, its description, or its conversation", told[sentence], sentence)
	}
}
