package definition_test

// Phase-two V2 review fix round 1, tests T-C2 and T-C8 (plan sections 3.4
// and 3.11; Q4, Q19, Q28), written before the fix.
//
// T-C2: a Definition never names a label that Omnigrex itself owns. The
// built-in labels are the binding labels omnigrex:workflow:<name> (Q9) and
// the legacy labels omnigrex:run and omnigrex:plan; V12 removed the default
// COMPLETED label with the GitHub settings file (Q31, Q32). A Stage status
// indicator (V12 replaced status_label), and the label of a
// github_label_add or github_label_remove action of an outcome or an
// on_start hook, that names one of them is invalid. GitHub compares label
// names without regard to case, so a name that differs from a built-in
// label only in case is that label and equally invalid. V12 fix round 1:
// Stages may share a status indicator, since a Work Item has one active
// activation at a time, so two Stages' statuses never show together (Q19).
// Since V12 the Definition declares its state indicators itself, so their
// conflicts are Definition validation too (v12_indicators_test.go).
//
// T-C8: workflow.started is the built-in event that begins every Attempt
// (Q11); only the coordinator emits it, so an omnigrex_event action that
// emits it is invalid, in an outcome's actions and in an on_start hook.

import (
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

// builtinLabels are the labels Omnigrex owns, in the spelling Omnigrex uses
// and in other cases.
var builtinLabels = []string{
	"omnigrex:workflow:x", "omnigrex:workflow:y", "omnigrex:run", "omnigrex:plan",
	"Omnigrex:Workflow:x", "omnigrex:Run", "Omnigrex:plan",
}

// withLabel replaces the label old of reviewChain with label, once.
func withLabel(t *testing.T, old, label string) string {
	t.Helper()
	if !strings.Contains(reviewChain, old) {
		t.Fatalf("the review chain has no %q", old)
	}
	return strings.Replace(reviewChain, old, label, 1)
}

// T-C2: every place a Definition names a label refuses Omnigrex's own labels.
func TestParseRejectsBuiltinLabels(t *testing.T) {
	for _, label := range builtinLabels {
		for name, content := range map[string]string{
			"a Stage status label": withLabel(t, "status: {github_label: omnigrex:reviewing}", "status: {github_label: "+label+"}"),
			"an on_start label addition": withLabel(t, "      - github_label_add: work:started\n",
				"      - github_label_add: "+label+"\n"),
			"an on_start label removal": withLabel(t, "      - github_label_add: work:started\n",
				"      - github_label_remove: "+label+"\n"),
			"an outcome label removal": withLabel(t, "          - github_label_remove: work:started\n",
				"          - github_label_remove: "+label+"\n"),
			"an outcome label addition": withLabel(t, "          - github_label_remove: work:started\n",
				"          - github_label_add: "+label+"\n"),
		} {
			_, err := definition.Parse(definitionX, []byte(content))
			wantInvalid(t, name+" "+label, err)
		}
	}
}

// T-C2: labels that only resemble Omnigrex's own are the repository's. The
// review chain's own status label omnigrex:reviewing is not among them:
// since V3 a label action never names a Stage status label
// (v3_test.go).
func TestParseAcceptsLabelsThatOnlyResembleBuiltinLabels(t *testing.T) {
	for _, label := range []string{"omnigrex:reviewer", "omnigrex:completed-review", "work:completed", "omnigrex:runner", "omnigrex:planning"} {
		for name, content := range map[string]string{
			"a Stage status label": withLabel(t, "status: {github_label: omnigrex:reviewing}", "status: {github_label: "+label+"}"),
			"an outcome label addition": withLabel(t, "          - github_label_remove: work:started\n",
				"          - github_label_add: "+label+"\n"),
		} {
			if _, err := definition.Parse(definitionX, []byte(content)); err != nil {
				t.Errorf("%s %s: Parse() error = %v", name, label, err)
			}
		}
	}
}

// V12 fix round 1 (replaces T-C2's rejection of a status label of two
// Stages): Stages may share one status indicator, in any case.
func TestParseAcceptsAStatusLabelOfTwoStages(t *testing.T) {
	for _, label := range []string{"omnigrex:developing", "Omnigrex:Developing"} {
		content := withLabel(t, "status: {github_label: omnigrex:reviewing}", "status: {github_label: "+label+"}")
		parsed, err := definition.Parse(definitionX, []byte(content))
		if err != nil {
			t.Errorf("the review Stage's status %s: Parse() error = %v, want the shared status accepted", label, err)
			continue
		}
		review, _ := parsed.Stage("review")
		if status, declared := review.Status(); !declared || status.Value != label {
			t.Errorf("review Status() = %+v, %t, want %s", status, declared, label)
		}
	}
}

// T-C8: no action emits the built-in workflow.started.
func TestParseRejectsAnActionThatEmitsWorkflowStarted(t *testing.T) {
	for name, content := range map[string]string{
		"an outcome action": withLabel(t, "          - omnigrex_event: proposal.published\n",
			"          - omnigrex_event: proposal.published\n          - omnigrex_event: workflow.started\n"),
		"an on_start action": withLabel(t, "      - github_label_add: work:started\n",
			"      - github_label_add: work:started\n      - omnigrex_event: workflow.started\n"),
		"the review Stage's on_start action": strings.Replace(reviewChain, "    profile: reviewer\n",
			"    profile: reviewer\n    on_start:\n      - omnigrex_event: workflow.started\n", 1),
	} {
		if content == reviewChain {
			t.Fatalf("%s: the fixture changes nothing", name)
		}
		_, err := definition.Parse(definitionX, []byte(content))
		wantInvalid(t, name, err)
	}
}
