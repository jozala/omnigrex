package definition_test

// Phase-two slice V8 (plan sections 3.7, 3.8, 3.10, and 3.15 LL3; Q5, Q13,
// Q14, Q18; decided 2026-12-10 and 2026-12-11): outcome guidance and
// published output, as the Definition expresses them. Written from the
// plan before the implementation.
//
// The Definition vocabulary these tests assume:
//
//   - An agent Stage's outcome takes an optional description, a string of 1
//     to 1000 characters that the Turn's prompt lists with the outcome
//     (Q5, Q18). The coordinator decides a github_checks outcome, so its
//     outcomes take no description.
//   - github_comment keeps its scalar form, the text alone, and gains an
//     object form: text (required, 1 to 4096 characters, as the scalar),
//     include_agent_output, include_handoff_cause, and redact, all
//     booleans, as in the example below. The object form without any
//     option is the scalar form, and redact: true, the default, is the same
//     action as no redact member.
//   - include_agent_output is valid wherever an agent output can exist: an
//     agent Stage's outcome actions, whatever the outcome kind, and the
//     Workflow's on_handoff hook. include_handoff_cause is valid only in
//     on_handoff. Parse rejects both, when true, anywhere else (on_start,
//     on_cancel, on_limit_exhausted, a github_checks Stage's outcomes) with
//     an error that names the option and the place.
//   - redact (LL3) is valid beside include_agent_output or
//     include_handoff_cause: a comment whose text appends no agent text
//     cannot redact anything, so redact without either option is rejected.
//   - omnigrex_event, the other action that takes agent text (the summary
//     its event carries to the next Stage's prompt), takes redact as a
//     sibling member, as ignore_failure is one: { omnigrex_event: e,
//     redact: false }. It is valid only where the event carries an agent's
//     summary, an agent Stage's outcome actions.
//   - A needs_human_input outcome may carry github_label_add,
//     github_label_remove, and github_comment actions, which run when its
//     activation starts waiting (Q13); omnigrex_event stays forbidden
//     there. This replaces the merged assertion that a waiting outcome takes
//     no actions (schema_test.go, "action on a needs_human_input outcome"),
//     as the V8 row of the plan sanctions.
//   - The snapshot (Q8) holds every new member, so an Attempt keeps the
//     descriptions and options it started with.
//
// The object form of github_comment in the Workflow's on_handoff hook:
//
//	on_handoff:
//	  - github_comment:
//	      text: A human needs to take over.
//	      include_handoff_cause: true
//	      include_agent_output: true

import (
	"strings"
	"testing"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

const (
	// v8Commit is the source commit of the V8 snapshots.
	v8Commit = "8888888888888888888888888888888888888888"
	// maxOutcomeDescription is the bound of an outcome description, in
	// characters.
	maxOutcomeDescription = 1000
)

// withPublishedActions is the walking skeleton whose published outcome runs
// actions, a YAML list indented for the outcome.
func withPublishedActions(actions string) string {
	return walkingSkeleton + "        actions:\n" + actions
}

// withOnHandoff is the walking skeleton with the Workflow's on_handoff hook.
func withOnHandoff(actions string) string {
	return strings.Replace(walkingSkeleton, "version: 1\n", "version: 1\non_handoff:\n"+actions, 1)
}

// withOnCancel is the walking skeleton with the Workflow's on_cancel hook.
func withOnCancel(actions string) string {
	return strings.Replace(walkingSkeleton, "version: 1\n", "version: 1\non_cancel:\n"+actions, 1)
}

// withOnStart is the walking skeleton with the development Stage's
// on_start hook.
func withOnStart(actions string) string {
	return strings.Replace(walkingSkeleton, "    profile: developer\n", "    profile: developer\n    on_start:\n"+actions, 1)
}

// withOnLimitExhausted is the walking skeleton with the development Stage's
// on_limit_exhausted hook.
func withOnLimitExhausted(actions string) string {
	return strings.Replace(walkingSkeleton, "    profile: developer\n", "    profile: developer\n    on_limit_exhausted:\n"+actions, 1)
}

// withChecksPassedActions is ciGate whose passed outcome runs actions
// before it emits ci.passed.
func withChecksPassedActions(actions string) string {
	return strings.Replace(ciGate, "      passed:\n        actions:\n", "      passed:\n        actions:\n"+actions, 1)
}

// withWaitingActions is clarifyingSkeleton whose needs_input outcome runs
// actions.
func withWaitingActions(actions string) string {
	return clarifyingSkeleton + "        actions:\n" + actions
}

// The actions of the V8 tests, indented for an outcome's actions; a hook's
// list is indented less (hookActions).
const (
	outcomeIndent       = "          "
	commentWithOutput   = "- github_comment: { text: The work is done., include_agent_output: true }\n"
	commentWithCause    = "- github_comment: { text: A human needs to take over., include_handoff_cause: true }\n"
	commentWithBoth     = "- github_comment: { text: A human needs to take over., include_handoff_cause: true, include_agent_output: true }\n"
	commentUnredacted   = "- github_comment: { text: The work is done., include_agent_output: true, redact: false }\n"
	commentCauseOptOut  = "- github_comment: { text: A human needs to take over., include_handoff_cause: true, redact: false }\n"
	commentRedactAlone  = "- github_comment: { text: The work is done., redact: false }\n"
	commentObjectOnly   = "- github_comment: { text: The work is done. }\n"
	eventUnredacted     = "- { omnigrex_event: work.done, redact: false }\n"
	eventRedacted       = "- { omnigrex_event: work.done, redact: true }\n"
	labelAddAction      = "- github_label_add: work:waiting\n"
	labelRemoveAction   = "- github_label_remove: work:started\n"
	plainCommentAction  = "- github_comment: Waiting for an answer.\n"
	ignoredOutputAction = "- github_comment: { text: Waiting for an answer., include_agent_output: true }\n  ignore_failure: true\n"
)

// outcomeActions indents actions for an outcome's actions list.
func outcomeActions(actions ...string) string {
	return indented(outcomeIndent, actions...)
}

// hookActions indents actions for a hook's list at the given indentation.
func hookActions(indent string, actions ...string) string {
	return indented(indent, actions...)
}

func indented(indent string, actions ...string) string {
	var text strings.Builder
	for _, action := range actions {
		for _, line := range strings.SplitAfter(action, "\n") {
			if line != "" {
				text.WriteString(indent + line)
			}
		}
	}
	return text.String()
}

// wantRejected checks that Parse rejects content with an error naming
// every one of names, such as the option and the place it is not valid in.
func wantRejected(t *testing.T, what, content string, names ...string) {
	t.Helper()
	_, err := definition.Parse(definitionX, []byte(content))
	if err == nil {
		t.Errorf("%s: Parse() accepted it, want it rejected\n%s", what, content)
		return
	}
	wantInvalid(t, what, err)
	for _, name := range names {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("%s: Parse() error = %q, want it to name %s", what, err, name)
		}
	}
}

func wantAccepted(t *testing.T, what, content string) {
	t.Helper()
	if _, err := definition.Parse(definitionX, []byte(content)); err != nil {
		t.Errorf("%s: Parse() error = %v, want it accepted\n%s", what, err, content)
	}
}

// Q5, Q18: every agent outcome may carry a description, whatever its kind,
// bounded in characters like the Stage instructions; the coordinator decides
// a github_checks outcome, so a description there is rejected.
func TestAnAgentOutcomeTakesABoundedDescription(t *testing.T) {
	described := func(description string) string {
		return strings.Replace(walkingSkeleton, "        kind: change_proposal_published\n",
			"        kind: change_proposal_published\n        description: "+description+"\n", 1)
	}
	wantAccepted(t, "a described outcome", described("Declare once the Change Proposal implements the Issue."))
	wantAccepted(t, "a description of the bound", described(`"`+strings.Repeat("é", maxOutcomeDescription)+`"`))
	if utf8.RuneCountInString(strings.Repeat("é", maxOutcomeDescription)) != maxOutcomeDescription {
		t.Fatal("the bound fixture is not maxOutcomeDescription characters")
	}
	wantRejected(t, "a description over the bound", described(`"`+strings.Repeat("a", maxOutcomeDescription+1)+`"`), "description")
	wantRejected(t, "an empty description", described(`""`), "description")
	wantRejected(t, "a non-string description", described("[a, b]"), "description")

	// Every agent outcome kind, including those that wait or hand off.
	for _, content := range []string{
		strings.Replace(lifecycle, "        kind: done\n        ends_attempt: true\n", "        kind: done\n        ends_attempt: true\n        description: Declare when nothing needs to change.\n", 1),
		strings.Replace(lifecycle, "      blocked:\n        kind: blocked\n        actions:", "      blocked:\n        kind: blocked\n        description: Declare when a human must decide.\n        actions:", 1),
		clarifyingSkeleton + "        description: Declare after asking the Issue's humans a question.\n",
		strings.Replace(reviewChain, "        kind: review_approved\n", "        kind: review_approved\n        description: Declare after approving the current head.\n", 1),
	} {
		wantAccepted(t, "a described outcome of another kind", content)
	}

	checksDescribed := strings.Replace(ciGate, "      passed:\n        actions:\n", "      passed:\n        description: Every check passed.\n        actions:\n", 1)
	wantRejected(t, "a described github_checks outcome", checksDescribed, "description")
}

// Q14: the object form of github_comment is accepted wherever its options
// can have content, and the scalar form stays.
func TestTheCommentObjectFormIsAcceptedWhereItsContentExists(t *testing.T) {
	for name, content := range map[string]string{
		"agent output in an outcome's actions":                    withPublishedActions(outcomeActions(commentWithOutput)),
		"the object form without options":                         withPublishedActions(outcomeActions(commentObjectOnly)),
		"the object form in on_start":                             withOnStart(hookActions("      ", commentObjectOnly)),
		"the unredacted agent output":                             withPublishedActions(outcomeActions(commentUnredacted)),
		"agent output in on_handoff":                              withOnHandoff(hookActions("  ", commentWithOutput)),
		"the Handoff cause in on_handoff":                         withOnHandoff(hookActions("  ", commentWithCause)),
		"both in on_handoff":                                      withOnHandoff(hookActions("  ", commentWithBoth)),
		"the unredacted Handoff cause":                            withOnHandoff(hookActions("  ", commentCauseOptOut)),
		"ignore_failure beside the object form":                   withPublishedActions(outcomeActions(ignoredOutputAction)),
		"agent output on a blocked outcome":                       strings.Replace(lifecycle, "        actions:\n          - github_label_add: work:blocked\n", "        actions:\n          - github_label_add: work:blocked\n"+outcomeActions(commentWithOutput), 1),
		"agent output on a done outcome of the Reviewer":          strings.Replace(lifecycle, "          - github_comment: The review is done.\n", outcomeActions(commentWithOutput), 1),
		"the scalar form with a summary-like text and a block":    withPublishedActions(outcomeActions("- github_comment: >-\n    The work is done.\n    See the Change Proposal.\n")),
		"the object form in block style":                          withPublishedActions(outcomeActions("- github_comment:\n    text: The work is done.\n    include_agent_output: true\n")),
		"include_agent_output false in on_start (no content)":     withOnStart(hookActions("      ", "- github_comment: { text: Started., include_agent_output: false }\n")),
		"an unredacted event carrying an agent's summary":         withPublishedActions(outcomeActions(eventUnredacted)),
		"a redacted event, the default spelled out":               withPublishedActions(outcomeActions(eventRedacted)),
		"agent output on a waiting outcome":                       withWaitingActions(outcomeActions(commentWithOutput)),
		"the unredacted agent output of a waiting outcome":        withWaitingActions(outcomeActions(commentUnredacted)),
		"agent output on the Reviewer's changes_requested":        strings.Replace(reviewLoop, "          - omnigrex_event: review.changes_requested\n", "          - omnigrex_event: review.changes_requested\n"+outcomeActions(commentWithOutput), 1),
		"agent output and the cause in the review loop's handoff": strings.Replace(reviewLoop, "  - github_comment: A human needs to take over.\n", hookActions("  ", commentWithBoth), 1),
	} {
		wantAccepted(t, name, content)
	}
}

// Q14 and the 2026-12-10 decision: validation rejects an option where its
// content can never exist, with an error naming the option and the place.
func TestTheCommentOptionsAreRejectedWhereTheirContentCannotExist(t *testing.T) {
	for name, tc := range map[string]struct {
		content string
		names   []string
	}{
		"agent output in on_start":                {withOnStart(hookActions("      ", commentWithOutput)), []string{"include_agent_output", "on_start"}},
		"agent output in on_cancel":               {withOnCancel(hookActions("  ", commentWithOutput)), []string{"include_agent_output", "on_cancel"}},
		"agent output in on_limit_exhausted":      {withOnLimitExhausted(hookActions("      ", commentWithOutput)), []string{"include_agent_output", "on_limit_exhausted"}},
		"agent output in a checks outcome":        {withChecksPassedActions(outcomeActions(commentWithOutput)), []string{"include_agent_output", "passed"}},
		"the cause in an outcome's actions":       {withPublishedActions(outcomeActions(commentWithCause)), []string{"include_handoff_cause", "published"}},
		"the cause in a waiting outcome":          {withWaitingActions(outcomeActions(commentWithCause)), []string{"include_handoff_cause", "needs_input"}},
		"the cause in on_start":                   {withOnStart(hookActions("      ", commentWithCause)), []string{"include_handoff_cause", "on_start"}},
		"the cause in on_cancel":                  {withOnCancel(hookActions("  ", commentWithCause)), []string{"include_handoff_cause", "on_cancel"}},
		"the cause in on_limit_exhausted":         {withOnLimitExhausted(hookActions("      ", commentWithCause)), []string{"include_handoff_cause", "on_limit_exhausted"}},
		"the cause in a checks outcome":           {withChecksPassedActions(outcomeActions(commentWithCause)), []string{"include_handoff_cause", "passed"}},
		"redact without agent text":               {withPublishedActions(outcomeActions(commentRedactAlone)), []string{"redact"}},
		"redact without agent text in hooks":      {withOnHandoff(hookActions("  ", commentRedactAlone)), []string{"redact"}},
		"an unredacted event of on_start":         {withOnStart(hookActions("      ", "- { omnigrex_event: work.started, redact: false }\n")) + "  followup:\n    profile: developer\n    triggers:\n      - omnigrex_event: work.started\n    outcomes:\n      done:\n        kind: done\n", []string{"redact", "on_start"}},
		"an unredacted event of a checks outcome": {strings.Replace(ciGate, "          - omnigrex_event: ci.passed\n", "          - { omnigrex_event: ci.passed, redact: false }\n", 1), []string{"redact", "passed"}},
	} {
		wantRejected(t, name, tc.content, tc.names...)
	}
}

// Q13: the waiting state's visible actions are the actions of a
// needs_human_input outcome: labels and comments, run when its activation
// starts waiting, while omnigrex_event stays forbidden there.
func TestAWaitingOutcomeTakesLabelAndCommentActionsButNoEvent(t *testing.T) {
	wantAccepted(t, "label and comment actions on a waiting outcome",
		withWaitingActions(outcomeActions(labelAddAction, labelRemoveAction, plainCommentAction, commentWithOutput)))
	wantAccepted(t, "an ignored failure of a waiting action",
		withWaitingActions(outcomeActions("- github_label_add: work:waiting\n  ignore_failure: true\n")))

	// A Stage that the event would activate, so only the waiting rule
	// rejects it.
	chained := withWaitingActions(outcomeActions(labelAddAction, "- omnigrex_event: work.waiting\n")) +
		"  followup:\n    profile: developer\n    triggers:\n      - omnigrex_event: work.waiting\n    outcomes:\n      done:\n        kind: done\n"
	wantRejected(t, "an event on a waiting outcome", chained, "needs_input", "omnigrex_event")
}

// Q8: the snapshot of an Attempt holds the descriptions and the action
// options, so a restored Definition runs them as the Attempt started. The
// object form without options is the scalar form, and a default spelled
// out is the default.
func TestTheSnapshotHoldsTheDescriptionsAndTheActionOptions(t *testing.T) {
	hash := func(content string) string {
		t.Helper()
		return snapshotOf(t, content, v8Commit).Hash
	}
	scalar := withPublishedActions(outcomeActions("- github_comment: The work is done.\n"))
	for name, pair := range map[string][2]string{
		"the object form without options is the scalar form": {scalar, withPublishedActions(outcomeActions(commentObjectOnly))},
		"redact: true is the default of a comment":           {withPublishedActions(outcomeActions(commentWithOutput)), withPublishedActions(outcomeActions("- github_comment: { text: The work is done., include_agent_output: true, redact: true }\n"))},
		"include_agent_output: false is no option":           {scalar, withPublishedActions(outcomeActions("- github_comment: { text: The work is done., include_agent_output: false }\n"))},
		"redact: true is the default of an event":            {withPublishedActions(outcomeActions("- omnigrex_event: work.done\n")), withPublishedActions(outcomeActions(eventRedacted))},
	} {
		if hash(pair[0]) != hash(pair[1]) {
			t.Errorf("%s: the snapshots differ", name)
		}
	}
	described := strings.Replace(walkingSkeleton, "        kind: change_proposal_published\n",
		"        kind: change_proposal_published\n        description: Declare once the Change Proposal implements the Issue.\n", 1)
	for name, pair := range map[string][2]string{
		"a description":                {walkingSkeleton, described},
		"another description":          {described, strings.Replace(described, "implements the Issue.", "is ready.", 1)},
		"include_agent_output":         {scalar, withPublishedActions(outcomeActions(commentWithOutput))},
		"redact: false of a comment":   {withPublishedActions(outcomeActions(commentWithOutput)), withPublishedActions(outcomeActions(commentUnredacted))},
		"include_handoff_cause":        {withOnHandoff(hookActions("  ", "- github_comment: { text: A human needs to take over., include_agent_output: true }\n")), withOnHandoff(hookActions("  ", commentWithBoth))},
		"redact: false of an event":    {withPublishedActions(outcomeActions("- omnigrex_event: work.done\n")), withPublishedActions(outcomeActions(eventUnredacted))},
		"actions of a waiting outcome": {clarifyingSkeleton, withWaitingActions(outcomeActions(labelAddAction))},
	} {
		if hash(pair[0]) == hash(pair[1]) {
			t.Errorf("%s: the snapshots are equal, want the member in the snapshot", name)
		}
	}

	// A restored snapshot is the Definition it was taken of: its own
	// snapshot is the same.
	full := withOnHandoff(hookActions("  ", commentWithBoth, commentCauseOptOut))
	full = strings.Replace(full, "        kind: change_proposal_published\n        ends_attempt: true\n",
		"        kind: change_proposal_published\n        description: Declare once the Change Proposal implements the Issue.\n", 1)
	full += "        actions:\n" + outcomeActions(commentUnredacted, eventUnredacted) +
		"      needs_input:\n        kind: needs_human_input\n        description: Declare after asking a question.\n        actions:\n" + outcomeActions(labelAddAction, commentWithOutput) +
		"  followup:\n    profile: developer\n    triggers:\n      - omnigrex_event: work.done\n    outcomes:\n      done:\n        kind: done\n"
	snapshot := snapshotOf(t, full, v8Commit)
	restored, err := definition.Restore(snapshot.Hash, snapshot.Canonical)
	if err != nil {
		t.Fatalf("Restore() error = %v", err)
	}
	again, err := restored.Snapshot(v8Commit)
	if err != nil {
		t.Fatalf("Snapshot() of the restored Definition error = %v", err)
	}
	if again.Hash != snapshot.Hash {
		t.Errorf("the restored Definition's snapshot %s, want the snapshot it was restored from:\n%s\nrestored:\n%s", again.Canonical, snapshot.Canonical, again.Canonical)
	}
	for _, member := range []string{"description", "include_agent_output", "include_handoff_cause", "redact"} {
		if !strings.Contains(string(snapshot.Canonical), member) {
			t.Errorf("the snapshot %s holds no %s", snapshot.Canonical, member)
		}
	}
}

// The shipped templates (plan section 6.4, V8 brief): every agent outcome
// describes when to declare it, and none comments on a Human Handoff itself,
// since Omnigrex mirrors the notice with the cause and the agent's output
// (UI-Q33).
func TestTheTemplatesDescribeTheirOutcomesAndLeaveTheHandoffNoticeToOmnigrex(t *testing.T) {
	for _, name := range []string{"development", "planning", "planned-development", "milestone", "slice"} {
		path := ".omnigrex/workflows/" + name + ".yaml"
		var document struct {
			OnHandoff []map[string]any `yaml:"on_handoff"`
			Stages    map[string]struct {
				Kind     string                    `yaml:"kind"`
				Outcomes map[string]map[string]any `yaml:"outcomes"`
			} `yaml:"stages"`
		}
		if err := yaml.Unmarshal(repositoryFile(t, path), &document); err != nil {
			t.Fatal(err)
		}
		for stageName, stage := range document.Stages {
			if stage.Kind != "" && stage.Kind != "agent" {
				continue
			}
			for outcomeName, outcome := range stage.Outcomes {
				if description, _ := outcome["description"].(string); strings.TrimSpace(description) == "" {
					t.Errorf("%s: the outcome %s of Stage %s has no description", name, outcomeName, stageName)
				}
			}
		}
		for _, action := range document.OnHandoff {
			if _, comments := action["github_comment"]; comments {
				t.Errorf("%s: on_handoff %v comments beside the mirrored notice", name, document.OnHandoff)
			}
		}
		if got, want := len(document.OnHandoff), map[string]int{"slice": 1}[name]; got != want {
			t.Errorf("%s: on_handoff has %d actions, want %d", name, got, want)
		}
		mustParse(t, path, string(repositoryFile(t, path)))
	}
}
