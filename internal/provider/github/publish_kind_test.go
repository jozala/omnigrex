package github_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

// publishStageDefinition publishes the plan with a repository_publish Stage
// whose members are members (M7 plan section 3.9).
func publishStageDefinition(members string) string {
	return `version: 1
stages:
  planning:
    profile: planner
    instructions: Write the plan.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      planned:
        kind: plan_published
  publish:
    kind: repository_publish
` + members + `    triggers:
      - omnigrex_action: publish
        description: Runs publish.
    outcomes:
      published:
        actions:
          - omnigrex_event: plan.published
`
}

// A repository_publish Stage takes the document it publishes, plan or
// pinned_plan, a path and a message with the placeholders {work_item},
// {source_work_item}, and {revision}, and an optional merge with its method and
// a deadline of whole seconds from 1s to 2h (M7-Q43, Q54). It runs no
// Turn, so it takes no Agent Profile, and its one outcome is published.
func TestARepositoryPublishStageTakesItsDocumentPathMessageAndMerge(t *testing.T) {
	const valid = "    document: plan\n    path: docs/plans/{source_work_item}/slice-{work_item}.md\n" +
		"    message: \"Add revision {revision} of the plan for {work_item}\"\n"
	parsed, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(publishStageDefinition(valid+"    merge: {method: rebase, deadline: 30m}\n")))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	publish, _ := parsed.Stage("publish")
	settings := githubprovider.Publish(publish)
	if !publish.Evaluated() || !publish.WaitsForChecks() || publish.Publishes() != definition.DocumentPlan || publish.Deadline() != 30*time.Minute ||
		settings.Path != "docs/plans/{source_work_item}/slice-{work_item}.md" || settings.Message != "Add revision {revision} of the plan for {work_item}" ||
		settings.Merge == nil || settings.Merge.Method != "rebase" {
		t.Errorf("publish Stage = evaluated %t, waits for checks %t, publishes %q, deadline %s, settings %+v, want an evaluated publish of plan that waits for checks, merged by rebase within 30m",
			publish.Evaluated(), publish.WaitsForChecks(), publish.Publishes(), publish.Deadline(), settings)
	}
	if outcomes := publish.Outcomes(); len(outcomes) != 1 || outcomes[0].Name != "published" {
		t.Errorf("publish outcomes = %+v, want published only", outcomes)
	}

	// A message that would close an Issue when the plan reaches the default
	// branch is refused, with the reference named.
	for _, message := range []string{"Fix #12: add the plan of {work_item}", "Plan for {work_item}\\n\\nCloses: #{revision}",
		"resolved acme/widgets#7 with the plan", "Fixes https://github.com/acme/widgets/issues/7"} {
		_, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(publishStageDefinition("    document: plan\n    path: x.md\n    message: \""+message+"\"\n")))
		if !errors.Is(err, definition.ErrInvalidDefinition) || !strings.Contains(err.Error(), "closing reference") {
			t.Errorf("Parse() of the message %q error = %v, want the closing reference refused", message, err)
		}
	}
	for _, message := range []string{"Add the plan for {work_item}", "Fix the plan of {work_item}", "Prefix {work_item} closes nothing", "Closed-loop plan for {work_item}"} {
		if _, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(publishStageDefinition("    document: plan\n    path: x.md\n    message: \""+message+"\"\n"))); err != nil {
			t.Errorf("Parse() of the message %q error = %v, want it accepted: no closing keyword precedes an Issue reference", message, err)
		}
	}

	pinned, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(publishStageDefinition(
		"    document: pinned_plan\n    path: docs/plans/milestone-{source_work_item}.md\n    message: Publish the pinned plan\n")))
	if err != nil {
		t.Fatalf("Parse() of a pinned_plan publish error = %v", err)
	}
	publish, _ = pinned.Stage("publish")
	if publish.WaitsForChecks() || publish.Publishes() != definition.DocumentPinnedPlan || githubprovider.Publish(publish).Merge != nil || publish.Deadline() <= 0 {
		t.Errorf("pinned_plan publish = waits for checks %t, publishes %q, settings %+v, deadline %s, want pinned_plan without merge and a write deadline",
			publish.WaitsForChecks(), publish.Publishes(), githubprovider.Publish(publish), publish.Deadline())
	}

	for name, members := range map[string]string{
		"no document":               "    path: x.md\n    message: m\n",
		"an unknown document":       "    document: readme\n    path: x.md\n    message: m\n",
		"no path":                   "    document: plan\n    message: m\n",
		"no message":                "    document: plan\n    path: x.md\n",
		"a blank message":           "    document: plan\n    path: x.md\n    message: \" \"\n",
		"an unknown path field":     "    document: plan\n    path: docs/{milestone}.md\n    message: m\n",
		"an unknown message field":  "    document: plan\n    path: x.md\n    message: \"Plan {title}\"\n",
		"the former path field":     "    document: plan\n    path: docs/{issue}.md\n    message: m\n",
		"the former message field":  "    document: plan\n    path: x.md\n    message: \"Plan for {source_issue}\"\n",
		"an absolute path":          "    document: plan\n    path: /docs/x.md\n    message: m\n",
		"a parent segment":          "    document: plan\n    path: docs/../../x.md\n    message: m\n",
		"a .git path":               "    document: plan\n    path: .git/hooks/pre-commit\n    message: m\n",
		"a directory path":          "    document: plan\n    path: docs/plans/\n    message: m\n",
		"a merge without deadline":  "    document: plan\n    path: x.md\n    message: m\n    merge: {method: squash}\n",
		"a merge without method":    "    document: plan\n    path: x.md\n    message: m\n    merge: {deadline: 1h}\n",
		"an unknown merge method":   "    document: plan\n    path: x.md\n    message: m\n    merge: {method: ff, deadline: 1h}\n",
		"a merge deadline over 2h":  "    document: plan\n    path: x.md\n    message: m\n    merge: {method: merge, deadline: 3h}\n",
		"a fractional deadline":     "    document: plan\n    path: x.md\n    message: m\n    merge: {method: merge, deadline: 1500ms}\n",
		"an unknown merge member":   "    document: plan\n    path: x.md\n    message: m\n    merge: {method: merge, deadline: 1h, delete: false}\n",
		"an Agent Profile":          "    document: plan\n    path: x.md\n    message: m\n    profile: developer\n",
		"an activation budget":      "    document: plan\n    path: x.md\n    message: m\n    max_activations_per_attempt: 2\n",
		"a member of another kind":  "    document: plan\n    path: x.md\n    message: m\n    method: squash\n",
		"an unbounded long message": "    document: plan\n    path: x.md\n    message: " + longText(1025) + "\n",
	} {
		if _, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(publishStageDefinition(members))); !errors.Is(err, definition.ErrInvalidDefinition) {
			t.Errorf("%s: Parse() error = %v, want ErrInvalidDefinition", name, err)
		}
	}
}

// longText is length letters.
func longText(length int) string {
	text := make([]byte, length)
	for index := range text {
		text[index] = 'm'
	}
	return string(text)
}

// The Side Pull Request branch of a repository_publish Stage keeps the name
// that M7-Q54, as amended during S7, gives it: neither the Work Item's
// Change Proposal branch nor under it, since git cannot hold a branch under
// another.
func TestSidePullRequestBranchIsTheStagesOwnBranch(t *testing.T) {
	if got := githubprovider.SidePullRequestBranch(12, "publish_plan"); got != "omnigrex/publish/w-12/publish_plan" {
		t.Errorf("SidePullRequestBranch() = %q, want omnigrex/publish/w-12/publish_plan", got)
	}
	changeProposal := githubprovider.BranchPrefix + "w-12"
	if got := githubprovider.SidePullRequestBranch(12, "publish_plan"); got == changeProposal || strings.HasPrefix(got, changeProposal+"/") {
		t.Errorf("SidePullRequestBranch() = %q, want a branch beside the Change Proposal branch %s", got, changeProposal)
	}
}
