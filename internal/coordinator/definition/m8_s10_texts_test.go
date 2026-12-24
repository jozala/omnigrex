package definition_test

// M8 slice S10 "Templates, guides, and qualification" (M8 plan sections 2.2 and
// 4.1; design record UI-Q8, Q14, Q24, Q25): what the Workflows and Agent
// Profiles of this repository tell an agent. The scenarios that run them are in
// internal/scenario/configurabletarget/m8_s10_test.go.

import (
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/role"
)

// shippedPaths are the files of this repository that match pattern, relative to
// its root.
func shippedPaths(t *testing.T, pattern string) []string {
	t.Helper()
	root := filepath.Join("..", "..", "..")
	found, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(pattern)))
	if err != nil || len(found) == 0 {
		t.Fatalf("the files %s of this repository = %q (%v), want some", pattern, found, err)
	}
	var paths []string
	for _, path := range found {
		relative, err := filepath.Rel(root, path)
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, filepath.ToSlash(relative))
	}
	return paths
}

// agentFacingTexts are the texts of the shipped files that an agent reads or
// that describe an action wherever a person runs it, by where they stand. This
// is the one list of what counts:
//
//   - the instructions of every Stage,
//   - the description of every outcome,
//   - the description of every declared action (omnigrex_action),
//   - the instructions of every Agent Profile.
//
// The text of a github_comment is left out on purpose: it appears only on a
// Linked Issue, so it may speak of the Issue (UI-Q14). Comments in the files are
// for the reader of the repository, and no test reads them.
func agentFacingTexts(t *testing.T) map[string]string {
	t.Helper()
	texts := map[string]string{}
	for _, path := range shippedPaths(t, ".omnigrex/workflows/*.yaml") {
		parsed, err := definition.Parse(path, repositoryFile(t, path))
		if err != nil {
			t.Fatalf("the shipped Workflow %s: %v", path, err)
		}
		stages := member(t, templateDocument(t, path), "stages")
		for _, name := range parsed.StageNames() {
			stage, _ := parsed.Stage(name)
			at := path + ", Stage " + name
			texts[at+", instructions"] = stage.Instructions()
			for _, outcome := range stage.Outcomes() {
				texts[at+", outcome "+outcome.Name] = outcome.Description
			}
			triggers, _ := member(t, stages, name)["triggers"].([]any)
			for _, trigger := range triggers {
				if declared, _ := trigger.(map[string]any); declared[definition.TriggerAction] != nil {
					description, _ := declared["description"].(string)
					texts[fmt.Sprintf("%s, action %s", at, declared[definition.TriggerAction])] = description
				}
			}
		}
	}
	for _, path := range shippedPaths(t, ".omnigrex/team/*.md") {
		profile, err := agentprofile.Parse(path, repositoryFile(t, path), role.BuiltinPolicyCatalog())
		if err != nil {
			t.Fatalf("the shipped Agent Profile %s: %v", path, err)
		}
		texts[path] = profile.Instructions()
	}
	return texts
}

// aboutIssues matches an Issue, a sub-issue, and a native review.
var aboutIssues = regexp.MustCompile(`(?i:\bsub-issues?\b|\bnative reviews?\b)|\bIssues?\b`)

// The shipped agent-facing texts name the Work Item, its description, and its
// conversation, and a Review, and are right with and without a Linked Issue: a
// Work Item need not have an Issue (UI-Q24), an agent never reads one, even a
// linked one (UI-Q8), and the evidence of an approval is the Review that
// Omnigrex recorded (UI-Q25). So none of them says Issue or native review. It
// was red when it was written.
func TestShippedTextsForAgentsSpeakOfTheWorkItem(t *testing.T) {
	texts := agentFacingTexts(t)
	// The list holds one of each kind, so an empty text proves nothing.
	for _, at := range []string{
		".omnigrex/workflows/milestone.yaml, Stage design, instructions", ".omnigrex/workflows/slice.yaml, Stage integrity_review, outcome approved",
		".omnigrex/workflows/milestone.yaml, Stage publish_plan, action dispatch", ".omnigrex/team/dispatcher.md",
	} {
		if texts[at] == "" {
			t.Errorf("the agent-facing texts lack %q, or it is empty", at)
		}
	}
	for _, at := range slices.Sorted(maps.Keys(texts)) {
		for line := range strings.Lines(texts[at]) {
			for _, sentence := range strings.SplitAfter(line, ". ") {
				if aboutIssues.MatchString(sentence) {
					t.Errorf("%s says %q, want it to name the Work Item, its description, its conversation, or a Review", at, strings.TrimSpace(sentence))
				}
			}
		}
	}
}
