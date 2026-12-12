package configurabletarget_test

// Phase-two F2 (plan sections 4, 6.3, 6.4, and 8): the parity suite of the
// legacy-equivalent template. "The legacy-equivalent template must pass
// every scenario that the legacy coordinator passes, compared with the
// golden transcripts and the reviewed divergence map."
//
// The template is this repository's own Workflow Definition
// .omnigrex/workflows/development.yaml, bound by omnigrex:workflow:development,
// which declares the legacy COMPLETED and Human Handoff labels
// omnigrex:pr-ready and omnigrex:needs-human as its state indicators (V12,
// Q32; before V12 the GitHub settings file .omnigrex/github.yaml named
// them). The suite reads it from the repository root and never from a
// copy, so the file a repository owner adopts is the file the suite proves.
// Its one substitution is the ci Stage's deadline: the template ships the
// two-hour default of decision 0068, and the suite replays it at the
// baseline fixture's CIDeadline, the deadline the legacy goldens were
// recorded with (templateAtFixtureDeadline).
// Its Agent Profiles developer and reviewer are the scripted
// scenario Profiles of the same names. The deployment configures the legacy
// infrastructure retry limit, one retry (DIVERGENCES entry 13).
//
// Every baseline scenario runs unchanged, with one template, on every target
// (memory, and postgres in the integration tier), exactly as the legacy
// coordinator recorded it: the play, then one Step. Its transcript is then
// compared with the scenario's golden. Unlike the per-slice comparisons of
// V1-V7, which also waived what their slice did not build yet, the only
// waivers here are entries of the reviewed divergence map
// (testdata/baseline/DIVERGENCES.md of package scenario), and every rule
// names its entry:
//
// Both sides:
//
//   - baseline.Normalize: comment edits (entry 7) and repository label
//     provisioning (entry 12).
//   - State labels on the Change Proposal (entry 6): Omnigrex label changes
//     of the legacy state and wait labels on the Change Proposal, and those
//     labels in its projection, are not compared, so the template may mirror
//     them or not.
//   - Comments (entry 11), except the Human Handoff comment on the Issue,
//     which every Human Handoff must still post.
//   - Order (entry 6): within each run of consecutive Omnigrex label changes
//     and Omnigrex comments, the order is canonical.
//
// Golden side:
//
//   - Binding and resume labels (entries 1 and 5): the first omnigrex:run is
//     the binding label and its consumption is dropped; a later omnigrex:run
//     is the resume label, which stays compared with its consumption.
//   - Stage names (entry 4): a legacy implementation Turn is the template's
//     review_fix when it addresses the changes requested on the head it
//     works on, ci_fix when it repairs the CI failure of that head, and
//     development otherwise.
//   - No separate CI Stage (entry 9): the legacy omnigrex:reviewing label
//     during a CI wait moves to the end of the wait, where the template's
//     review Stage starts, and is dropped with its removal when CI failed or
//     timed out, and when the wait never ends.
//   - Change Proposal as a resumed Turn input (entry 18).
//
// Replay side:
//
//   - Binding label (entry 1), as V1's rule.
//   - Review as a fix Turn input (entry 15) and CI result as a Turn input
//     (entry 16): the review_fix, ci_fix, and review admissions' event input.
//
// Nothing else is waived. In particular the Issue's state labels compare
// exactly, omnigrex:developing included while a Developer Turn repairs CI
// or addresses requested changes, and so do omnigrex:waiting-for-ci and
// omnigrex:waiting-for-input on the Issue, the check runs in place, every
// human and CI mutation, every publication and review, the admissions with
// their Profiles, Roles, Stages, and remaining inputs, the Human Handoff
// comment on the Issue, and the final Issue and Change Proposal.

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
)

const (
	// templateWorkflow is the legacy-equivalent template's single source.
	templateWorkflow = ".omnigrex/workflows/development.yaml"
	// templateBindingLabel binds an Issue to the template's Workflow.
	templateBindingLabel = "omnigrex:workflow:development"
	// legacyInfrastructureRetryLimit is the legacy coordinator's single
	// retry of a crashed Runtime Process (DIVERGENCES entry 13).
	legacyInfrastructureRetryLimit = 1
)

// repositoryFile reads path, relative to the repository root.
func repositoryFile(t testing.TB, path string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("..", "..", "..", filepath.FromSlash(path)))
	if err != nil {
		t.Fatalf("read the legacy-equivalent template's %s from the repository: %v", path, err)
	}
	return string(content)
}

// templateCIDeadline is the deadline line of the template's ci Stage.
var templateCIDeadline = regexp.MustCompile(`(?m)^(  ci:\n(?:    .*\n)*?    deadline: )\S+$`)

// templateAtFixtureDeadline is the template, read from this repository,
// with its ci Stage's deadline replaced by the baseline fixture's
// CIDeadline, at which the legacy goldens were recorded, so that a
// comparison with them does not depend on the deadline the template ships.
func templateAtFixtureDeadline(t testing.TB) string {
	t.Helper()
	template := repositoryFile(t, templateWorkflow)
	if !templateCIDeadline.MatchString(template) {
		t.Fatalf("the template's ci Stage sets no block-style deadline to replace with the fixture's %v", baseline.CIDeadline)
	}
	return templateCIDeadline.ReplaceAllString(template, "${1}"+baseline.CIDeadline.String())
}

// templateSetup is the setup of the parity suite: the scripted Agent
// Profiles and the template, read from this repository, at the fixture's
// CI deadline.
func templateSetup(t testing.TB) baseline.Setup {
	t.Helper()
	return baseline.Setup{
		StartLabel:  templateBindingLabel,
		ResumeLabel: legacyStartLabel,
		Files: map[string]string{
			".omnigrex/team/developer.md": developerProfile,
			".omnigrex/team/reviewer.md":  reviewerProfile,
			templateWorkflow:              templateAtFixtureDeadline(t),
		},
	}
}

// TestTemplateReproducesEveryLegacyGolden plays every baseline scenario on
// the template, on every target, and compares its transcript with the
// scenario's legacy golden through the reviewed divergence map only.
func TestTemplateReproducesEveryLegacyGolden(t *testing.T) {
	t.Parallel()
	setup := templateSetup(t)
	for _, defined := range baseline.Scenarios(setup) {
		t.Run(defined.Name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run := scenario.New(t, scenario.Config{
					Target:     observedOn(t, target),
					Files:      defined.Files,
					Deployment: scenario.Deployment{InfrastructureRetryLimit: legacyInfrastructureRetryLimit},
				})
				defined.Play(run)
				run.Step()
				compareTemplateWithLegacyGolden(t, defined.Name, run.Transcript())
			})
		})
	}
}

func compareTemplateWithLegacyGolden(t *testing.T, name string, replay []byte) {
	t.Helper()
	want := templateScoped(t, readGolden(t, name), templateGoldenRules())
	got := templateScoped(t, replay, templateReplayRules())
	if !bytes.Equal(got, want) {
		t.Errorf("the template's replay of %s differs from its legacy golden through the divergence map\n--- scoped golden\n%s+++ scoped replay\n%s\nraw replay:\n%s", name, want, got, replay)
	}
}

// changeProposalStateLabels are the legacy state and wait labels that entry
// 6 waives on the Change Proposal.
var changeProposalStateLabels = []string{developingLabel, reviewingLabel, waitingForCILabel, "omnigrex:waiting-for-input", "omnigrex:pr-ready", needsHumanLabel}

func templateGoldenRules() []scopeRule {
	return []scopeRule{
		{"DIVERGENCES 1 and 5. Binding label, then the resume label", startThenResumeLabel(legacyStartLabel)},
		{"DIVERGENCES 4. Stage names", templateStageNames},
		{"DIVERGENCES 6. State labels on the Change Proposal", omnigrexLabels([]int{pullRequest}, changeProposalStateLabels...)},
		{"DIVERGENCES 9. No separate CI Stage", reviewingOnlyOnceCIPassed},
		{"DIVERGENCES 11. Comment wording, count, and placement", commentsButTheHandoffComment(needsHumanLabel)},
		{"DIVERGENCES 18. Change Proposal as a resumed Turn input", resumedDevelopmentInput},
	}
}

func templateReplayRules() []scopeRule {
	return []scopeRule{
		{"DIVERGENCES 1. Binding label", bindingLabel(templateBindingLabel, false)},
		{"DIVERGENCES 6. State labels on the Change Proposal", omnigrexLabels([]int{pullRequest}, changeProposalStateLabels...)},
		{"DIVERGENCES 11. Comment wording, count, and placement", commentsButTheHandoffComment(needsHumanLabel)},
		{"DIVERGENCES 15. Review as a fix Turn input", fixEventInput},
		{"DIVERGENCES 16. CI result as a Turn input", ciEventInputs},
	}
}

// templateScoped normalizes transcript, applies rules, and renders it with
// the order of Omnigrex label changes and Omnigrex comments canonical within
// each run of them (DIVERGENCES entry 6). A rule applies to every scenario
// and may find nothing of its class in one; TestTemplateGoldenRulesAreLive
// checks that each golden rule rewrites some golden.
func templateScoped(t *testing.T, transcript []byte, rules []scopeRule) []byte {
	t.Helper()
	parts := parseTranscript(t, baseline.Normalize(bytes.Clone(transcript)))
	for _, rule := range rules {
		rule.apply(&parts)
	}
	return canonicalRuns(parts)
}

var admittedHead = regexp.MustCompile(`pull_request #2 at (commit-\d+)`)

// templateStageNames renames each legacy implementation admission to the
// template's Stage: review_fix when the Change Proposal has a requested
// change review on the head the Turn works on, ci_fix when CI failed on that
// head, and development otherwise (the first Turn, a retry, a Turn that
// continues after a clarification answer, and a resumed Turn).
func templateStageNames(parts *transcriptParts) int {
	changed := 0
	for index, entry := range parts.admissions {
		if !strings.Contains(entry, " stage=implementation ") {
			continue
		}
		stage := "development"
		if match := admittedHead.FindStringSubmatch(entry); match != nil {
			switch {
			case slices.Contains(parts.pulls, "    review omnigrex-reviewer[bot] CHANGES_REQUESTED "+match[1]):
				stage = "review_fix"
			case slices.Contains(parts.checks, fmt.Sprintf("  %s %q completed failure", match[1], baseline.CheckName)):
				stage = "ci_fix"
			}
		}
		parts.admissions[index] = strings.Replace(entry, " stage=implementation ", " stage="+stage+" ", 1)
		changed++
	}
	return changed
}

// resumedDevelopmentInput drops the Change Proposal input of a development
// admission: the legacy resumed Turn references the open Change Proposal,
// and the template's resumed development activation takes its Stage's
// inputs, the Issue only (entry 18). It runs after templateStageNames.
func resumedDevelopmentInput(parts *transcriptParts) int {
	changed := 0
	for index, entry := range parts.admissions {
		if !strings.Contains(entry, " stage=development ") {
			continue
		}
		if rewritten := admittedChangeProposalInput.ReplaceAllString(entry, ""); rewritten != entry {
			parts.admissions[index] = rewritten
			changed++
		}
	}
	return changed
}

var admittedChangeProposalInput = regexp.MustCompile(`, pull_request #2 at commit-\d+`)

// reviewingOnlyOnceCIPassed is entry 9 on the legacy golden. The template's
// review Stage starts only once its ci Stage passed, so a legacy
// omnigrex:reviewing addition that precedes a CI wait which never ends is
// dropped, with the label from the Issue's projection, and the remaining
// ones are moved to the end of their wait, or dropped with their removal
// when CI failed or timed out, by V4's reviewingDuringTheCIWait.
func reviewingOnlyOnceCIPassed(parts *transcriptParts) int {
	changed := 0
	var kept []string
	for index, entry := range parts.mutations {
		if issueLabelChange(entry, "POST", reviewingLabel) && ciWaitNeverEnds(parts.mutations[index+1:]) {
			changed++
			continue
		}
		kept = append(kept, entry)
	}
	parts.mutations = kept
	if changed > 0 {
		changed += dropProjectedLabels(parts, []int{workItem}, reviewingLabel)
	}
	return changed + reviewingDuringTheCIWait(parts)
}

// ciWaitNeverEnds reports whether the mutations after an addition of
// omnigrex:reviewing start a CI wait before they remove omnigrex:reviewing
// or submit a review, and never end that wait.
func ciWaitNeverEnds(after []string) bool {
	for index, entry := range after {
		switch {
		case issueLabelChange(entry, "DELETE", reviewingLabel) || isReviewSubmission(entry):
			return false
		case issueLabelChange(entry, "POST", waitingForCILabel):
			return !slices.ContainsFunc(after[index+1:], func(later string) bool {
				return issueLabelChange(later, "DELETE", waitingForCILabel)
			})
		}
	}
	return false
}

// The suite covers every golden of testdata/baseline: each golden is a
// baseline scenario and each baseline scenario has a golden.
func TestTemplateParityCoversEveryGolden(t *testing.T) {
	t.Parallel()
	paths, err := filepath.Glob(filepath.Join("..", "testdata", "baseline", "*.golden"))
	if err != nil {
		t.Fatal(err)
	}
	var goldens []string
	for _, path := range paths {
		goldens = append(goldens, strings.TrimSuffix(filepath.Base(path), ".golden"))
	}
	if want := slices.Sorted(slices.Values(baseline.Names)); !slices.Equal(goldens, want) {
		t.Fatalf("goldens = %q, want one per baseline scenario %q", goldens, want)
	}
}

// Every golden rule rewrites some golden, so none is dead.
func TestTemplateGoldenRulesAreLive(t *testing.T) {
	t.Parallel()
	for _, rule := range templateGoldenRules() {
		changed := 0
		for _, name := range baseline.Names {
			parts := parseTranscript(t, baseline.Normalize(readGolden(t, name)))
			for _, earlier := range templateGoldenRules() {
				if earlier.id == rule.id {
					break
				}
				earlier.apply(&parts)
			}
			changed += rule.apply(&parts)
		}
		if changed == 0 {
			t.Errorf("golden rule %q rewrites no golden", rule.id)
		}
	}
}

// The golden rules keep everything outside their classes. They may change
// only: the legacy start label's consumption (entries 1 and 5, applied to
// both sides here); the Stage names and the resumed Turn's Change Proposal
// input of the admissions (entries 4 and 18); the state and wait labels on
// the Change Proposal (entry 6); omnigrex:reviewing on the Issue (entry 9);
// every Omnigrex comment but the Human Handoff comment on the Issue (entry
// 11); and the order within each run of Omnigrex label changes and comments
// (entry 6). So every other mutation stays, the Issue's other state and wait
// labels and the Human Handoff comment among them; every admission's Profile
// and Role; the Issue and Change Proposal headers with their labels but the
// waived ones, their reviews and non-Omnigrex comments, and as many Omnigrex
// comments on the Issue as it has Human Handoff comments; and the check runs.
func TestTemplateGoldenRulesKeepEverythingOutsideTheirClasses(t *testing.T) {
	t.Parallel()
	for _, name := range baseline.Names {
		raw := parseTranscript(t, baseline.Normalize(readGolden(t, name)))
		startThenResumeLabel(legacyStartLabel)(&raw)
		scoped := parseTranscript(t, templateScoped(t, readGolden(t, name), templateGoldenRules()))
		if got, want := outsideTheWaivedClasses(scoped), outsideTheWaivedClasses(raw); got != want {
			t.Errorf("%s: the golden rules change lines outside their classes:\n%s\nwant:\n%s", name, got, want)
		}
		want := map[int]int{}
		if handoffs := len(handoffComments(raw.mutations)); handoffs > 0 {
			want[workItem] = handoffs
		}
		if got := projectedOmnigrexComments(scoped); !maps.Equal(got, want) {
			t.Errorf("%s: the scoped golden projects Omnigrex comments %v, want only the Human Handoff comment on the Issue %v", name, got, want)
		}
	}
}

var (
	admittedActor = regexp.MustCompile(`^(profile=\S+ role=\S+) stage=`)
	itemHeader    = regexp.MustCompile(`^  #(\d+) `)
)

// waivedLabelChange reports whether entry is an Omnigrex label change that a
// golden rule may drop or move: a state or wait label on the Change Proposal
// (entry 6) or omnigrex:reviewing on the Issue (entry 9).
func waivedLabelChange(entry string) bool {
	actor, _, path, _ := mutation(entry)
	if !omnigrexApp.MatchString(actor) {
		return false
	}
	if onItems(path, []int{pullRequest}) && slices.ContainsFunc(changeProposalStateLabels, func(label string) bool { return isLabelChange(entry, label) }) {
		return true
	}
	return onItems(path, []int{workItem}) && isLabelChange(entry, reviewingLabel)
}

// handoffComments returns the indexes of the Human Handoff comments among
// mutations: the first Omnigrex comment on the Issue at or after the start of
// the run of Omnigrex label changes and comments in which an Omnigrex App
// adds the Human Handoff label to the Issue, for each such addition. Within
// a run the order is free (entry 6), so the comment may precede the label.
func handoffComments(mutations []string) []int {
	inRun := func(entry string) bool { return isOmnigrexLabelChange(entry) || isOmnigrexComment(entry) }
	var comments []int
	for index, entry := range mutations {
		if !issueLabelChange(entry, "POST", needsHumanLabel) {
			continue
		}
		start := index
		for start > 0 && inRun(mutations[start-1]) {
			start--
		}
		for next := start; next < len(mutations); next++ {
			if _, _, path, _ := mutation(mutations[next]); isOmnigrexComment(mutations[next]) && onItems(path, []int{workItem}) {
				if !slices.Contains(comments, next) {
					comments = append(comments, next)
				}
				break
			}
		}
	}
	return comments
}

func outsideTheWaivedClasses(parts transcriptParts) string {
	handoffs := handoffComments(parts.mutations)
	var kept transcriptParts
	for index, entry := range parts.mutations {
		if waivedLabelChange(entry) || isOmnigrexComment(entry) && !slices.Contains(handoffs, index) {
			continue
		}
		kept.mutations = append(kept.mutations, entry)
	}
	kept.issues, kept.pulls = slices.Clone(parts.issues), slices.Clone(parts.pulls)
	dropProjectedLabels(&kept, []int{pullRequest}, changeProposalStateLabels...)
	dropProjectedLabels(&kept, []int{workItem}, reviewingLabel)
	view := parseTranscriptLines(canonicalRuns(kept))
	for _, entry := range parts.admissions {
		view = append(view, "admission "+admittedActor.FindStringSubmatch(entry)[1])
	}
	for _, line := range slices.Concat(kept.issues, kept.pulls) {
		if match := projectedNote.FindStringSubmatch(line); match != nil && omnigrexApp.MatchString(match[1]) && match[2] == "omnigrex" {
			continue
		}
		view = append(view, "projection "+line)
	}
	for _, line := range parts.checks {
		view = append(view, "check "+line)
	}
	return strings.Join(view, "\n") + "\n"
}

// parseTranscriptLines returns the numbered mutation entries of a rendered
// transcript, without their numbers.
func parseTranscriptLines(rendered []byte) []string {
	var mutations []string
	for _, line := range strings.Split(string(rendered), "\n") {
		if line == "admissions:" {
			break
		}
		if match := numberedEntry.FindStringSubmatch(line); match != nil {
			mutations = append(mutations, "mutation "+match[1])
		}
	}
	return mutations
}

// projectedOmnigrexComments counts the Omnigrex comments of each projected
// Issue and Pull Request that has any.
func projectedOmnigrexComments(parts transcriptParts) map[int]int {
	counts := map[int]int{}
	number := 0
	for _, line := range slices.Concat(parts.issues, parts.pulls) {
		if match := itemHeader.FindStringSubmatch(line); match != nil {
			number, _ = strconv.Atoi(match[1])
		}
		if match := projectedNote.FindStringSubmatch(line); match != nil && omnigrexApp.MatchString(match[1]) && match[2] == "omnigrex" {
			counts[number]++
		}
	}
	return counts
}

// The Stage names of the scoped goldens: the template's Stages for each
// legacy Turn.
func TestTemplateStageNamesOnTheGoldens(t *testing.T) {
	t.Parallel()
	developmentThenReview := []string{"development", "review"}
	want := map[string][]string{
		"activation-to-pr":               {"development"},
		"duplicate-binding-delivery":     {"development"},
		"review-approve":                 developmentThenReview,
		"changes-requested-loop":         {"development", "review", "review_fix", "review"},
		"review-limit-exhausted-handoff": {"development", "review", "review_fix", "review", "review_fix", "review"},
		"ci-pass-then-review":            developmentThenReview,
		"ci-fail-repair-limit":           {"development", "ci_fix", "ci_fix", "ci_fix"},
		"ci-timeout":                     {"development"},
		"stale-review-on-push":           {"development", "review", "review"},
		"handoff-and-resume":             {"development", "development"},
		"clarification-round-trip":       {"development", "development"},
		"non-user-comment-not-an-answer": {"development"},
		"closure-mid-activity":           {"development"},
		"blocked-outcome-handoff":        {"development"},
		"infra-retry-limit":              {"development", "development"},
	}
	if names := slices.Sorted(maps.Keys(want)); !slices.Equal(names, slices.Sorted(slices.Values(baseline.Names))) {
		t.Fatalf("Stage names are listed for %q, want every baseline scenario", names)
	}
	stage := regexp.MustCompile(` stage=(\S+) `)
	for _, name := range baseline.Names {
		parts := parseTranscript(t, templateScoped(t, readGolden(t, name), templateGoldenRules()))
		var got []string
		for _, entry := range parts.admissions {
			got = append(got, stage.FindStringSubmatch(entry)[1])
		}
		if !slices.Equal(got, want[name]) {
			t.Errorf("%s: scoped golden Stages = %q, want %q", name, got, want[name])
		}
	}
}

// After the golden rules, no golden shows omnigrex:reviewing on the Issue
// while it shows omnigrex:waiting-for-ci (entry 9), and only
// handoff-and-resume's resumed admission lost its Change Proposal input
// (entry 18).
func TestTemplateGoldenRulesForTheCIStageAndTheResumedTurn(t *testing.T) {
	t.Parallel()
	for _, name := range baseline.Names {
		parts := parseTranscript(t, templateScoped(t, readGolden(t, name), templateGoldenRules()))
		// The labels are checked at the end of each run of Omnigrex label
		// changes and comments, whose order entry 6 waives.
		labels := map[string]bool{}
		for index, entry := range parts.mutations {
			for _, label := range []string{reviewingLabel, waitingForCILabel} {
				switch {
				case issueLabelChange(entry, "POST", label):
					labels[label] = true
				case issueLabelChange(entry, "DELETE", label):
					labels[label] = false
				}
			}
			inRun := func(entry string) bool { return isOmnigrexLabelChange(entry) || isOmnigrexComment(entry) }
			if index+1 < len(parts.mutations) && inRun(entry) && inRun(parts.mutations[index+1]) {
				continue
			}
			if labels[reviewingLabel] && labels[waitingForCILabel] {
				t.Errorf("%s: the scoped golden shows %s during the CI wait at %q", name, reviewingLabel, entry)
			}
		}
		for _, line := range parts.issues {
			if strings.HasPrefix(line, "  #1 ") && strings.Contains(line, `"`+reviewingLabel+`"`) && strings.Contains(line, `"`+waitingForCILabel+`"`) {
				t.Errorf("%s: the scoped golden's Issue ends with both labels: %s", name, line)
			}
		}
		raw := parseTranscript(t, baseline.Normalize(readGolden(t, name)))
		for index, entry := range parts.admissions {
			lost := admittedChangeProposalInput.MatchString(raw.admissions[index]) && !admittedChangeProposalInput.MatchString(entry)
			if want := name == "handoff-and-resume" && index == 1; lost != want {
				t.Errorf("%s: admission %d %q lost its Change Proposal input: %t, want %t", name, index+1, entry, lost, want)
			}
		}
	}
}
