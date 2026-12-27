package doctor

// M7 slice S7 (M7 plan section 2: M7-Q74 as amended by M7-Q79, with
// M7-Q54; design sections 3.7 and 3.9): doctor reports a missing bypass
// when a Definition with a repository_publish Stage with merge targets a
// default branch that requires approving reviews and the Developer App
// cannot bypass that requirement; any bypass that lets it merge is
// accepted. A repository_publish Stage without merge merges nothing, since
// a human merges its Side Pull Request, so doctor reports nothing for it.
// The scenarios reuse the fake GitHub and the branch policies of the
// github_merge part (m7_s5_merge_bypass_test.go) and are written from the
// plan before the implementation.

import (
	"testing"

	"github.com/jozala/omnigrex/internal/role"
)

// publishDefinition plans and publishes the plan with a repository_publish
// Stage, with the merge member when merge is set (section 3.9).
func publishDefinition(merge bool) string {
	definition := `version: 1
stages:
  planning:
    profile: planner
    instructions: Investigate the milestone and write its plan.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      planned:
        kind: plan_published
  publish_plan:
    kind: repository_publish
    document: plan
    path: docs/plans/milestone-{work_item}.md
    message: "Add the plan for {work_item}"
`
	if merge {
		definition += "    merge: {method: squash, deadline: 2h}\n"
	}
	return definition + `    triggers:
      - omnigrex_action: publish
        description: Runs publish.
    outcomes:
      published:
        ends_attempt: true
`
}

// publishFiles is a repository whose Workflow Definition is definition.
func publishFiles(definition string) map[string]string {
	return map[string]string{
		".omnigrex/team/planner.md": preflightProfile("planner", role.Planner, "openai/gpt-4o-mini"),
		preflightWorkflow:           definition,
	}
}

// doctor-reports-missing-publish-bypass: a Definition with a
// repository_publish Stage with merge publishes into a default branch that
// requires approving reviews, and the Developer App cannot bypass that
// requirement, through a ruleset or classic branch protection: doctor
// reports the missing bypass, as a warning that does not fail the check
// (M7-Q74, Q79). Any bypass is accepted, and a Stage without merge, which a
// human merges, gets no report; each such case checks against the same
// repository without the bypass, or with merge, that doctor reports it there.
func TestDoctorReportsMissingPublishBypass(t *testing.T) {
	for name, policy := range map[string]branchPolicy{
		"ruleset the Developer App cannot bypass":      rulesetRequiringApprovals(1, "never"),
		"classic protection without the Developer App": classicRequiringApprovals(false),
	} {
		t.Run(name, func(t *testing.T) {
			wantMissingBypass(t, name, bypassResult(t, publishFiles(publishDefinition(true)), policy))
		})
	}
	for name, accepted := range map[string]branchPolicy{
		"ruleset bypass mode always":                    rulesetRequiringApprovals(1, "always"),
		"ruleset bypass mode pull requests only":        rulesetRequiringApprovals(1, "pull_requests_only"),
		"ruleset bypass mode exempt":                    rulesetRequiringApprovals(1, "exempt"),
		"classic protection allowing the Developer App": classicRequiringApprovals(true),
	} {
		t.Run(name, func(t *testing.T) {
			wantNoBypassReport(t, name, bypassResult(t, publishFiles(publishDefinition(true)), accepted))
		})
	}
	t.Run("publish without merge", func(t *testing.T) {
		missing := rulesetRequiringApprovals(1, "never")
		wantMissingBypass(t, "control with merge", bypassResult(t, publishFiles(publishDefinition(true)), missing))
		wantNoBypassReport(t, "publish without merge", bypassResult(t, publishFiles(publishDefinition(false)), missing))
	})
}
