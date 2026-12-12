package definition_test

// Phase-two slice V12 (plan section 3.11, Q19, Q31, Q32; decision 0083): a
// Definition declares the indicators that present its states. states: maps
// COMPLETED, Human Handoff, and waiting for human input to provider
// indicators, and a Stage's status: declares the indicator shown while its
// activation is active. An indicator is a one-member object named after a
// provider's indicator kind, as an action is: the GitHub provider registers
// github_label, whose value is a label name.
//
//	version: 1
//	states:
//	  completed: {github_label: work:done}
//	  human_handoff: {github_label: work:stuck}
//	  waiting_for_input: {github_label: work:asking}
//	stages:
//	  development:
//	    status: {github_label: work:building}
//	    ...
//
// Every member of states: is optional: a state without a declared indicator
// shows nothing (Q32). The Stage status_label field and the repository's
// .omnigrex/github.yaml are removed (Q31), so the old default labels
// omnigrex:completed, omnigrex:human-handoff, and omnigrex:waiting-for-input
// are no longer labels that Omnigrex owns.
//
// The projected-label conflict rules are Definition validation of the
// declared indicators, which binding and omnigrex doctor share through the
// Definition loader: no indicator is a label that Omnigrex owns (a binding
// label, omnigrex:run, or omnigrex:plan), no indicator is used by two states
// or Stages, and no label action or github_label trigger names an
// indicator, in any case, since GitHub compares label names without regard
// to case.
//
// An Attempt presents its own Definition snapshot (Q8), so the snapshot keeps
// the indicators: a Definition that differs only in an indicator has
// another snapshot hash, and a restored snapshot has the same indicators. A
// Definition without indicators keeps the canonical form it had before V12.
//
// Expected API of package internal/coordinator/definition, beside today's:
//
//	// Indicator is a provider indicator: its registered kind and value.
//	type Indicator struct{ Kind, Value string }
//
//	// IndicatorKind is an indicator kind that a provider registers
//	// (RegisterIndicatorKind): a one-member object whose member name is
//	// the kind and whose string value Value describes as a JSON Schema.
//	type IndicatorKind struct {
//		Name  string
//		Value func() map[string]any
//	}
//	func RegisterIndicatorKind(kind IndicatorKind)
//
//	// Registries gains Indicators, the sorted indicator kind names.
//	type Registries struct{ StageKinds, Triggers, OutcomeKinds, Actions, Indicators []string }
//
//	// StateIndicator returns the indicator the Definition declares for a
//	// state: completed, human_handoff, or waiting_for_input.
//	func (Definition) StateIndicator(state string) (Indicator, bool)
//
//	// Status returns the Stage's status indicator.
//	func (Stage) Status() (Indicator, bool)
//
// Stage.StatusLabel and Definition.StatusLabels are removed with
// status_label.

import (
	"context"
	"errors"
	"maps"
	"regexp"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/role"
)

// indicatorStates are the states a Definition may declare an indicator for.
var indicatorStates = []string{"completed", "human_handoff", "waiting_for_input"}

// presentedChain is the review chain with every state indicator declared beside
// its Stage status indicators.
var presentedChain = strings.Replace(reviewChain, "version: 1\n", `version: 1
states:
  completed: {github_label: work:done}
  human_handoff:
    github_label: work:stuck
  waiting_for_input: {github_label: work:asking}
`, 1)

func githubLabel(value string) definition.Indicator {
	return definition.Indicator{Kind: "github_label", Value: value}
}

// withPresented replaces old of presentedChain with replacement, once.
func withPresented(t *testing.T, old, replacement string) string {
	t.Helper()
	if !strings.Contains(presentedChain, old) {
		t.Fatalf("the presentedChain review chain has no %q", old)
	}
	return strings.Replace(presentedChain, old, replacement, 1)
}

func TestADefinitionDeclaresItsStateAndStageIndicators(t *testing.T) {
	parsed := mustParse(t, definitionX, presentedChain)
	for state, want := range map[string]definition.Indicator{
		"completed": githubLabel("work:done"), "human_handoff": githubLabel("work:stuck"), "waiting_for_input": githubLabel("work:asking"),
	} {
		if got, declared := parsed.StateIndicator(state); !declared || got != want {
			t.Errorf("StateIndicator(%s) = %+v, %t, want %+v", state, got, declared, want)
		}
	}
	for stage, want := range map[string]definition.Indicator{"development": githubLabel("omnigrex:developing"), "review": githubLabel("omnigrex:reviewing")} {
		parsedStage, _ := parsed.Stage(stage)
		if got, declared := parsedStage.Status(); !declared || got != want {
			t.Errorf("Stage(%s).Status() = %+v, %t, want %+v", stage, got, declared, want)
		}
	}
}

// Q32: every indicator is optional, and an undeclared one is no indicator,
// never a default.
func TestAStateOrStageWithoutAnIndicatorDeclaresNone(t *testing.T) {
	parsed := mustParse(t, definitionX, walkingSkeleton)
	for _, state := range indicatorStates {
		if got, declared := parsed.StateIndicator(state); declared {
			t.Errorf("StateIndicator(%s) of a Definition without states = %+v, want none", state, got)
		}
	}
	development, _ := parsed.Stage("development")
	if got, declared := development.Status(); declared {
		t.Errorf("Status() of a Stage without status = %+v, want none", got)
	}
	partial := mustParse(t, definitionX, strings.Replace(walkingSkeleton, "version: 1\n", "version: 1\nstates:\n  human_handoff: {github_label: work:stuck}\n", 1))
	if got, declared := partial.StateIndicator("human_handoff"); !declared || got != githubLabel("work:stuck") {
		t.Errorf("StateIndicator(human_handoff) = %+v, %t, want work:stuck", got, declared)
	}
	for _, state := range []string{"completed", "waiting_for_input"} {
		if got, declared := partial.StateIndicator(state); declared {
			t.Errorf("StateIndicator(%s) of a Definition declaring only human_handoff = %+v, want none", state, got)
		}
	}
}

// The schema and the validator accept only the declared shapes: the three
// states, one indicator object of a registered kind each, and status: on a
// Stage of any kind; status_label is no member any more (Q31).
func TestIndicatorsAreValidatedStructurally(t *testing.T) {
	schema := generatedSchema(t)
	checks := strings.Replace(ciGate, "    status: {github_label: omnigrex:waiting-for-ci}\n", "", 1)
	for name, tc := range map[string]struct {
		content string
		valid   bool
	}{
		"every state":                       {content: presentedChain, valid: true},
		"a block indicator":                 {content: withPresented(t, "  completed: {github_label: work:done}\n", "  completed:\n    github_label: work:done\n"), valid: true},
		"a github_checks Stage status":      {content: ciGate, valid: true},
		"a github_checks Stage without one": {content: checks, valid: true},
		"an unknown state":                  {content: withPresented(t, "  completed: {github_label: work:done}\n", "  cancelled: {github_label: work:done}\n")},
		"an active state":                   {content: withPresented(t, "  completed: {github_label: work:done}\n", "  active: {github_label: work:done}\n")},
		"a state of no indicator":           {content: withPresented(t, "  completed: {github_label: work:done}\n", "  completed: work:done\n")},
		"states of no object":               {content: strings.Replace(walkingSkeleton, "version: 1\n", "version: 1\nstates: [completed]\n", 1)},
		"an unregistered indicator kind":    {content: withPresented(t, "  completed: {github_label: work:done}\n", "  completed: {github_project_field: done}\n")},
		"an indicator of two kinds":         {content: withPresented(t, "  completed: {github_label: work:done}\n", "  completed: {github_label: work:done, github_label_add: work:done}\n")},
		"an empty indicator":                {content: withPresented(t, "  completed: {github_label: work:done}\n", "  completed: {}\n")},
		"an empty label":                    {content: withPresented(t, "  completed: {github_label: work:done}\n", "  completed: {github_label: \"\"}\n")},
		"an overlong label":                 {content: withPresented(t, "  completed: {github_label: work:done}\n", "  completed: {github_label: "+strings.Repeat("l", 51)+"}\n")},
		"a non-string label":                {content: withPresented(t, "  completed: {github_label: work:done}\n", "  completed: {github_label: [work:done]}\n")},
		"a Stage status of no indicator":    {content: withPresented(t, "    status: {github_label: omnigrex:reviewing}\n", "    status: omnigrex:reviewing\n")},
		"a Stage status of an unknown kind": {content: withPresented(t, "    status: {github_label: omnigrex:reviewing}\n", "    status: {github_comment: Reviewing.}\n")},
		"a Stage status_label":              {content: withPresented(t, "    status: {github_label: omnigrex:reviewing}\n", "    status_label: omnigrex:reviewing\n")},
		"states on a Stage":                 {content: withPresented(t, "    status: {github_label: omnigrex:reviewing}\n", "    states:\n      completed: {github_label: work:reviewed}\n")},
	} {
		t.Run(name, func(t *testing.T) {
			if err := validateDocument(t, schema, tc.content); (err == nil) != tc.valid {
				t.Errorf("schema verdict %v, want valid %t", err, tc.valid)
			}
			_, err := definition.Parse(definitionX, []byte(tc.content))
			if (err == nil) != tc.valid {
				t.Errorf("Parse() error = %v, want valid %t", err, tc.valid)
			}
		})
	}
}

// The conflict rules of the declared indicators (Q19, Q31): an indicator is
// no label that Omnigrex owns, a state's indicator belongs to that state
// only, shared with no other state and no Stage status, and neither a label
// action nor a github_label trigger names one, since the provider presents
// them level-based. Stages may share a status (V12 fix round 1,
// TestStagesMayShareAStatusIndicator). Each rejection names the label it
// rejects.
func TestIndicatorConflictsInvalidateTheDefinition(t *testing.T) {
	type conflict struct{ content, label string }
	cases := map[string]conflict{
		"two states":                           {withPresented(t, "  human_handoff:\n    github_label: work:stuck\n", "  human_handoff:\n    github_label: Work:Done\n"), "work:done"},
		"a state and the waiting state":        {withPresented(t, "  waiting_for_input: {github_label: work:asking}\n", "  waiting_for_input: {github_label: WORK:STUCK}\n"), "work:stuck"},
		"a state and a Stage status":           {withPresented(t, "    status: {github_label: omnigrex:reviewing}\n", "    status: {github_label: Work:Asking}\n"), "work:asking"},
		"a state and the first Stage's status": {withPresented(t, "    status: {github_label: omnigrex:developing}\n", "    status: {github_label: WORK:DONE}\n"), "work:done"},
		"a state and two Stages' shared status": {strings.NewReplacer(
			"status: {github_label: omnigrex:developing}", "status: {github_label: work:stuck}",
			"status: {github_label: omnigrex:reviewing}", "status: {github_label: Work:Stuck}",
		).Replace(presentedChain), "work:stuck"},
	}
	for _, owned := range []string{"omnigrex:workflow:x", "Omnigrex:Workflow:y", "omnigrex:run", "OMNIGREX:PLAN"} {
		cases["the Omnigrex label "+owned+" as a state indicator"] = conflict{withPresented(t, "  completed: {github_label: work:done}\n", "  completed: {github_label: "+owned+"}\n"), owned}
		cases["the Omnigrex label "+owned+" as a Stage status"] = conflict{withPresented(t, "    status: {github_label: omnigrex:reviewing}\n", "    status: {github_label: "+owned+"}\n"), owned}
	}
	for _, indicator := range []string{"work:done", "Work:Stuck", "WORK:ASKING", "Omnigrex:Reviewing"} {
		cases["an outcome label addition of "+indicator] = conflict{withPresented(t, "          - github_label_remove: work:started\n", "          - github_label_add: "+indicator+"\n"), indicator}
		cases["an on_start label removal of "+indicator] = conflict{withPresented(t, "      - github_label_add: work:started\n", "      - github_label_remove: "+indicator+"\n"), indicator}
		cases["an on_handoff label addition of "+indicator] = conflict{withPresented(t, "version: 1\n", "version: 1\non_handoff:\n  - github_label_add: "+indicator+"\n"), indicator}
		cases["an on_cancel label removal of "+indicator] = conflict{withPresented(t, "version: 1\n", "version: 1\non_cancel:\n  - github_label_remove: "+indicator+"\n"), indicator}
		cases["a github_label trigger of "+indicator] = conflict{withPresented(t, "      - omnigrex_event: workflow.started\n", "      - omnigrex_event: workflow.started\n      - github_label: "+indicator+"\n"), indicator}
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := definition.Parse(definitionX, []byte(tc.content))
			wantInvalid(t, name, err)
			if err != nil && !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.label)) {
				t.Errorf("Parse() error = %v, want it to name the label %s", err, tc.label)
			}
		})
	}
}

// V12 fix round 1 (Q19, Q31): Stages may share one status indicator, in any
// case: a Work Item has at most one active activation, so the statuses of
// two Stages never show together.
func TestStagesMayShareAStatusIndicator(t *testing.T) {
	shared := withPresented(t, "    status: {github_label: omnigrex:reviewing}\n", "    status: {github_label: OMNIGREX:Developing}\n")
	parsed, err := definition.Parse(definitionX, []byte(shared))
	if err != nil {
		t.Fatalf("Parse() error = %v, want two Stages sharing a status accepted", err)
	}
	for stage, want := range map[string]string{"development": "omnigrex:developing", "review": "OMNIGREX:Developing"} {
		parsedStage, _ := parsed.Stage(stage)
		if status, declared := parsedStage.Status(); !declared || status != githubLabel(want) {
			t.Errorf("%s Status() = %+v, %t, want %s", stage, status, declared, want)
		}
	}
	source := newFakeSource(map[string]map[string]string{commitA: repositoryFiles(map[string]string{definitionX: shared})}, commitA)
	if _, err := definition.NewLoader(role.BuiltinPolicyCatalog(), githubprovider.Provider()).Load(context.Background(), bound{source}); err != nil {
		t.Errorf("Load() for the GitHub provider error = %v, want two Stages sharing a status accepted", err)
	}
}

// Q32 with Q31: no label is Omnigrex's by default any more, so the former
// default labels are the repository's own where the Definition does not
// declare them as indicators.
func TestTheFormerDefaultLabelsAreOrdinaryLabels(t *testing.T) {
	for _, former := range []string{"omnigrex:completed", "omnigrex:human-handoff", "omnigrex:waiting-for-input"} {
		for name, content := range map[string]string{
			"a Stage status":         withLabel(t, "status: {github_label: omnigrex:reviewing}", "status: {github_label: "+former+"}"),
			"an outcome label":       withLabel(t, "          - github_label_remove: work:started\n", "          - github_label_add: "+former+"\n"),
			"a github_label trigger": withLabel(t, "      - omnigrex_event: workflow.started\n", "      - omnigrex_event: workflow.started\n      - github_label: "+former+"\n"),
		} {
			if _, err := definition.Parse(definitionX, []byte(content)); err != nil {
				t.Errorf("%s %s: Parse() error = %v, want the label accepted", name, former, err)
			}
		}
	}
}

// The conflict rules are the Definition's, so the loader that binding and
// omnigrex doctor share rejects them for the GitHub provider, as an
// invalid Definition fails the whole load (Q7).
func TestTheLoaderRejectsAnIndicatorConflictForTheGitHubProvider(t *testing.T) {
	conflicting := withPresented(t, "    status: {github_label: omnigrex:reviewing}\n", "    status: {github_label: work:done}\n")
	source := newFakeSource(map[string]map[string]string{commitA: repositoryFiles(map[string]string{definitionX: presentedChain, definitionY: conflicting})}, commitA)
	_, err := definition.NewLoader(role.BuiltinPolicyCatalog(), githubprovider.Provider()).Load(context.Background(), bound{source})
	if !errors.Is(err, definition.ErrInvalidDefinition) || !strings.Contains(err.Error(), definitionY) || !strings.Contains(err.Error(), "work:done") {
		t.Errorf("Load() error = %v, want ErrInvalidDefinition naming %s and work:done", err, definitionY)
	}
	source = newFakeSource(map[string]map[string]string{commitA: repositoryFiles(map[string]string{definitionX: presentedChain})}, commitA)
	if _, err := definition.NewLoader(role.BuiltinPolicyCatalog(), githubprovider.Provider()).Load(context.Background(), bound{source}); err != nil {
		t.Errorf("Load() of the presentedChain review chain error = %v, want nil", err)
	}
}

// An Attempt presents its own snapshot (Q8): the indicators are part of it.
func TestTheSnapshotKeepsTheIndicators(t *testing.T) {
	original := snapshotOf(t, presentedChain, commitA)
	for name, changed := range map[string]string{
		"another completed indicator":     strings.Replace(presentedChain, "work:done", "work:finished", 1),
		"another Human Handoff indicator": strings.Replace(presentedChain, "work:stuck", "work:blocked", 1),
		"another waiting indicator":       strings.Replace(presentedChain, "work:asking", "work:question", 1),
		"no waiting indicator":            strings.Replace(presentedChain, "  waiting_for_input: {github_label: work:asking}\n", "", 1),
		"another Stage status":            strings.Replace(presentedChain, "status: {github_label: omnigrex:reviewing}", "status: {github_label: omnigrex:in-review}", 1),
		"no Stage status":                 strings.Replace(presentedChain, "    status: {github_label: omnigrex:reviewing}\n", "", 1),
	} {
		if changed == presentedChain {
			t.Fatalf("%s: the fixture changes nothing", name)
		}
		if snapshotOf(t, changed, commitA).Hash == original.Hash {
			t.Errorf("%s: the snapshot hash did not change", name)
		}
	}
	restored, err := definition.Restore(original.Hash, original.Canonical)
	if err != nil {
		t.Fatalf("Restore() error = %v", err)
	}
	for state, want := range map[string]definition.Indicator{
		"completed": githubLabel("work:done"), "human_handoff": githubLabel("work:stuck"), "waiting_for_input": githubLabel("work:asking"),
	} {
		if got, declared := restored.StateIndicator(state); !declared || got != want {
			t.Errorf("restored StateIndicator(%s) = %+v, %t, want %+v", state, got, declared, want)
		}
	}
	review, _ := restored.Stage("review")
	if got, declared := review.Status(); !declared || got != githubLabel("omnigrex:reviewing") {
		t.Errorf("restored review Status() = %+v, %t, want omnigrex:reviewing", got, declared)
	}
	again, err := restored.Snapshot(commitA)
	if err != nil {
		t.Fatal(err)
	}
	if again.Hash != original.Hash {
		t.Errorf("the restored snapshot is\n%s\nwant\n%s", again.Canonical, original.Canonical)
	}
}

// A Definition without indicators keeps the canonical form it had before
// V12: no states or status member, and no status_label.
func TestADefinitionWithoutIndicatorsKeepsItsCanonicalForm(t *testing.T) {
	snapshot := snapshotOf(t, walkingSkeleton, commitA)
	for _, member := range []string{`"states"`, `"status"`, `"status_label"`} {
		if strings.Contains(string(snapshot.Canonical), member) {
			t.Errorf("canonical form without indicators = %s, want no %s member", snapshot.Canonical, member)
		}
	}
}

// Q32: the legacy-equivalent template declares every indicator with today's
// label names, so it presents exactly what the legacy Workflow did: the
// COMPLETED, Human Handoff, and waiting labels of the legacy coordinator,
// the CI gate's and the review's status labels, and omnigrex:developing as
// the shared status of its three Developer Stages (V12 fix round 1), which
// therefore need no omnigrex:developing label actions (plan section 3.11).
// developingActions matches a label action of omnigrex:developing, in any
// case.
var developingActions = regexp.MustCompile(`(?i)github_label_(add|remove):\s*["']?omnigrex:developing`)

func TestTheTemplateDeclaresEveryIndicatorWithTodaysLabels(t *testing.T) {
	parsed, err := definition.Parse(templatePath, repositoryFile(t, templatePath))
	if err != nil {
		t.Fatalf("the strict validator rejects the template: %v", err)
	}
	for state, want := range map[string]definition.Indicator{
		"completed": githubLabel("omnigrex:pr-ready"), "human_handoff": githubLabel("omnigrex:needs-human"), "waiting_for_input": githubLabel("omnigrex:waiting-for-input"),
	} {
		if got, declared := parsed.StateIndicator(state); !declared || got != want {
			t.Errorf("template StateIndicator(%s) = %+v, %t, want %+v", state, got, declared, want)
		}
	}
	statuses := map[string]definition.Indicator{}
	for _, name := range parsed.StageNames() {
		stage, _ := parsed.Stage(name)
		if status, declared := stage.Status(); declared {
			statuses[name] = status
		}
	}
	want := map[string]definition.Indicator{
		"development": githubLabel("omnigrex:developing"), "ci_fix": githubLabel("omnigrex:developing"), "review_fix": githubLabel("omnigrex:developing"),
		"ci": githubLabel("omnigrex:waiting-for-ci"), "review": githubLabel("omnigrex:reviewing"),
	}
	if !maps.Equal(statuses, want) {
		t.Errorf("template Stage statuses = %+v, want exactly %+v", statuses, want)
	}
	if action := developingActions.Find(repositoryFile(t, templatePath)); action != nil {
		t.Errorf("the template has the label action %q, want omnigrex:developing presented as a Stage status only", action)
	}
}
