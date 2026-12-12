package agentinstructions_test

// Phase-two slice V9 (plan section 3.15 LL2, decision 0003 as V9 amends it):
// role-guidance-requires-mergeability-check. The built-in Role guidance
// carries the Stage-independent guidance of main that F1 dropped without a
// decision, because Stages are repository-defined now:
//
//   - The Developer verifies mergeability against a fresh default-branch
//     observation before declaring change_proposal_published.
//   - The Reviewer re-checks earlier substantive findings, including human
//     ones, requests changes for merge conflicts, distinguishes blocking
//     from non-blocking findings, and uses inline review comments.
//
// The guidance is checked in what is composed for one Role and not for the
// other, so it is the Role's own guidance, whatever Stage the Turn serves,
// and it names only tools the Role Policy grants (stage_tools_test.go and
// review_stage_tools_test.go check the grant).

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/role"
)

// roleLines returns the lines of the guidance composed for Role id, for a
// custom Stage of the repository, that the guidance composed for Role other
// does not hold: the Role's own guidance.
func roleLines(t *testing.T, id, other role.ID) []string {
	t.Helper()
	compose := func(id role.ID) []string {
		policy, found := role.BuiltinPolicyCatalog().Lookup(id)
		if !found {
			t.Fatalf("the built-in Role Policy has no %s", id)
		}
		stage := agentinstructions.Stage{ID: "polish", Role: id, Instructions: "Polish the Change Proposal."}
		return strings.Split((agentinstructions.Operator{}).Compose(policy, stage, ""), "\n")
	}
	others := compose(other)
	var own []string
	for _, line := range compose(id) {
		if strings.TrimSpace(line) != "" && !slices.Contains(others, line) {
			own = append(own, line)
		}
	}
	return own
}

// wantLine checks that one of lines matches every pattern.
func wantLine(t *testing.T, what string, lines []string, patterns ...*regexp.Regexp) {
	t.Helper()
	for _, line := range lines {
		matches := true
		for _, pattern := range patterns {
			matches = matches && pattern.MatchString(line)
		}
		if matches {
			return
		}
	}
	t.Errorf("no line of the guidance %s; its own lines:\n%s", what, strings.Join(lines, "\n"))
}

var (
	mergeability  = regexp.MustCompile(`(?i)mergeab|merges? cleanly|merge conflicts?`)
	freshBase     = regexp.MustCompile(`\brefresh_default_branch\b`)
	freshness     = regexp.MustCompile(`(?i)\b(fresh|current)\b`)
	published     = regexp.MustCompile(`\bchange_proposal_published\b`)
	findings      = regexp.MustCompile(`(?i)\bfindings?\b`)
	earlier       = regexp.MustCompile(`(?i)\b(earlier|previous)\b`)
	human         = regexp.MustCompile(`(?i)\bhuman\b`)
	conflicts     = regexp.MustCompile(`(?i)\bconflicts?\b`)
	requestChange = regexp.MustCompile("(?i)request(s|ing)? changes|`?review_changes_requested`?|REQUEST_CHANGES")
	blocking      = regexp.MustCompile(`(?i)(^|[^-])\bblocking\b`)
	nonBlocking   = regexp.MustCompile(`(?i)\bnon-blocking\b`)
	inline        = regexp.MustCompile(`(?i)\binline\b`)
	submitReview  = regexp.MustCompile(`\bsubmit_review\b`)
)

func TestTheDeveloperGuidanceRequiresAFreshMergeabilityCheck(t *testing.T) {
	own := roleLines(t, role.Developer, role.Reviewer)
	wantLine(t, "requires the Developer to verify mergeability before declaring `change_proposal_published`", own, mergeability, published)
	wantLine(t, "asks the Developer for a fresh default-branch observation with `refresh_default_branch`", own, freshBase, freshness)
}

func TestTheReviewerGuidanceCarriesTheReviewRigor(t *testing.T) {
	own := roleLines(t, role.Reviewer, role.Developer)
	wantLine(t, "asks the Reviewer to re-check earlier findings, including human ones", own, findings, earlier, human)
	wantLine(t, "asks the Reviewer to request changes for merge conflicts", own, conflicts, requestChange)
	wantLine(t, "distinguishes blocking from non-blocking findings", own, nonBlocking)
	wantLine(t, "names blocking findings", own, blocking, findings)
	wantLine(t, "asks the Reviewer for inline review comments with `submit_review`", own, inline, submitReview)
}
