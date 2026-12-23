package definition_test

// M6 slice P4 (M6 plan section 2: M6-Q2, Q13, Q15, Q16, Q17; section 3.7):
// the same-Issue planning template is this repository's own Workflow
// Definition .omnigrex/workflows/planned-development.yaml. It must pass the
// strict validator and the published JSON Schema, and name this
// repository's Agent Profiles. The binding starts planning, a Stage of the
// planner Profile with five activations per Attempt that /omnigrex replan
// runs again, whose plan_published outcome replaces the Issue description
// with the plan and then comments how to continue, and neither emits an
// event nor ends the Attempt, so the Attempt is idle, shown by
// omnigrex:plan-ready. A human's /omnigrex implement, with the default
// actor policy, starts development (the human gate of M6-Q2). development,
// ci, ci_fix, review, and review_fix are those of development.yaml,
// duplicated because a Definition is one file, except that development
// starts on the command and its instructions name the plan in the Issue
// description as the requirement (M6-Q13, section 3.6). The scenarios of
// internal/scenario/configurabletarget/m6_p4_test.go replay the template;
// this test pins its shape, which they cannot observe.
//
// The documentation of planning (M6-Q15, Q16) says how to use the template:
// the user guide names its commands and indicators and advises replanning
// only before /omnigrex implement, the repository owners' guide presents
// the template with the same advice, and a documented snippet shows the
// comment-only variant.

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/role"
)

const plannedTemplatePath = ".omnigrex/workflows/planned-development.yaml"

// templateDocument decodes the Definition at path, relative to the
// repository root, as a YAML document.
func templateDocument(t *testing.T, path string) map[string]any {
	t.Helper()
	var document map[string]any
	if err := yaml.Unmarshal(repositoryFile(t, path), &document); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return document
}

// member returns the mapping member name of value, or fails the test.
func member(t *testing.T, value any, path string) map[string]any {
	t.Helper()
	for _, name := range strings.Split(path, ".") {
		mapping, ok := value.(map[string]any)
		if !ok {
			t.Fatalf("%s: %v is not a mapping", path, value)
		}
		value = mapping[name]
	}
	mapping, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("%s = %v, want a mapping", path, value)
	}
	return mapping
}

func TestPlannedTemplateValidatesStrictlyAndAgainstThePublishedSchema(t *testing.T) {
	content := repositoryFile(t, plannedTemplatePath)
	parsed, err := definition.Parse(plannedTemplatePath, content)
	if err != nil {
		t.Fatalf("the strict validator rejects the template: %v", err)
	}
	if parsed.Name() != "planned-development" {
		t.Errorf("Workflow name = %q, want planned-development, bound by omnigrex:workflow:planned-development", parsed.Name())
	}
	if err := validateDocument(t, generatedSchema(t), string(content)); err != nil {
		t.Errorf("the published schema of omnigrex workflow-schema rejects the template: %v", err)
	}
}

// The template's Stages bind this repository's Agent Profiles with the
// Roles their outcomes need; planning allows five activations per Attempt
// (M6-Q16) and the other Stages keep development.yaml's budgets.
func TestPlannedTemplateStagesProfilesAndBudgets(t *testing.T) {
	parsed, err := definition.Parse(plannedTemplatePath, repositoryFile(t, plannedTemplatePath))
	if err != nil {
		t.Fatalf("the strict validator rejects the template: %v", err)
	}
	for name, want := range map[string]struct {
		kind, profile string
		role          role.ID
		budget        int
	}{
		"planning":    {kind: "agent", profile: "planner", role: role.Planner, budget: 5},
		"development": {kind: "agent", profile: "developer", role: role.Developer},
		"ci":          {kind: "github_checks"},
		"ci_fix":      {kind: "agent", profile: "developer", role: role.Developer, budget: 3},
		"review":      {kind: "agent", profile: "reviewer", role: role.Reviewer, budget: 3},
		"review_fix":  {kind: "agent", profile: "developer", role: role.Developer, budget: 2},
	} {
		stage, ok := parsed.Stage(name)
		if !ok {
			t.Errorf("the template has no Stage %s", name)
			continue
		}
		if stage.Kind() != want.kind || stage.Profile() != want.profile {
			t.Errorf("Stage %s kind %q, profile %q; want %q, %q", name, stage.Kind(), stage.Profile(), want.kind, want.profile)
		}
		if want.budget != 0 && stage.MaxActivationsPerAttempt() != want.budget {
			t.Errorf("Stage %s max_activations_per_attempt = %d, want %d", name, stage.MaxActivationsPerAttempt(), want.budget)
		}
		if want.profile == "" {
			continue
		}
		path := ".omnigrex/team/" + want.profile + ".md"
		profile, err := agentprofile.Parse(path, repositoryFile(t, path), role.BuiltinPolicyCatalog())
		if err != nil {
			t.Errorf("Stage %s: this repository's Agent Profile %s: %v", name, path, err)
			continue
		}
		if string(profile.Name()) != want.profile || profile.Role() != want.role {
			t.Errorf("Stage %s: Agent Profile %s is %s with Role %s, want %s with Role %s", name, path, profile.Name(), profile.Role(), want.profile, want.role)
		}
	}
}

// The planning Stage (M6-Q2, Q16, Q17, section 3.7): workflow.started and
// /omnigrex replan start it; its work_item input reads the current Issue
// (M6-Q9); its status is omnigrex:planning; its one plan_published outcome
// replaces the description with the agent's output and then comments, with
// the Definition's own text, how to continue; it emits no event and ends
// no Attempt, so the template keeps the human gate. The Planner may also
// ask a human or declare itself blocked. The idle state shows
// omnigrex:plan-ready.
func TestPlannedTemplatePlanningStage(t *testing.T) {
	document := templateDocument(t, plannedTemplatePath)
	if idle := member(t, document, "states.idle"); !reflect.DeepEqual(idle, map[string]any{"github_label": "omnigrex:plan-ready"}) {
		t.Errorf("states.idle = %v, want the indicator omnigrex:plan-ready", idle)
	}
	planning := member(t, document, "stages.planning")
	if status := member(t, planning, "status"); !reflect.DeepEqual(status, map[string]any{"github_label": "omnigrex:planning"}) {
		t.Errorf("planning status = %v, want omnigrex:planning", status)
	}
	if inputs, _ := planning["inputs"].([]any); !slices.Contains(inputs, any("work_item")) {
		t.Errorf("planning inputs = %v, want the work_item input", planning["inputs"])
	}
	wantTriggers := []any{map[string]any{"omnigrex_event": "workflow.started"}, map[string]any{"omnigrex_action": "replan", "description": "Write a new plan that takes the feedback on this Work Item into account."}}
	if triggers, _ := planning["triggers"].([]any); !reflect.DeepEqual(triggers, wantTriggers) {
		t.Errorf("planning triggers = %v, want workflow.started and the replan action with its description", planning["triggers"])
	}

	kinds := map[string]string{}
	for name, value := range member(t, planning, "outcomes") {
		outcome, _ := value.(map[string]any)
		kind, _ := outcome["kind"].(string)
		kinds[kind] = name
		if ends, _ := outcome["ends_attempt"].(bool); ends {
			t.Errorf("planning outcome %s ends the Attempt, want none to", name)
		}
	}
	for _, kind := range []string{"plan_published", "needs_human_input", "blocked"} {
		if _, ok := kinds[kind]; !ok {
			t.Errorf("planning outcomes by kind = %v, want one of kind %s", kinds, kind)
		}
	}
	if len(kinds) != 3 {
		t.Errorf("planning outcomes by kind = %v, want plan_published, needs_human_input, and blocked only", kinds)
	}
	planned := member(t, planning, "outcomes."+kinds["plan_published"])
	actions, _ := planned["actions"].([]any)
	if len(actions) != 2 {
		t.Fatalf("the plan outcome's actions = %v, want the description update and then the continue comment", actions)
	}
	update := member(t, actions[0], "github_issue_description_update")
	if update["include_agent_output"] != true {
		t.Errorf("the plan outcome's first action = %v, want github_issue_description_update with include_agent_output: true", actions[0])
	}
	comment := member(t, actions[1], "github_comment")
	text, _ := comment["text"].(string)
	for _, want := range []string{"/omnigrex implement", "/omnigrex replan", "description"} {
		if !strings.Contains(text, want) {
			t.Errorf("the continue comment %q does not name %q", text, want)
		}
	}
	if include, _ := comment["include_agent_output"].(bool); include {
		t.Errorf("the continue comment includes the agent output, want it short: the plan is in the description")
	}
}

// development, ci, ci_fix, review, and review_fix run as in
// development.yaml (M6-Q16), with its states and on_handoff: the template
// differs only in its idle state, its planning Stage, and development's
// trigger, the implement action with its description (M6-Q2),
// and instructions that name the plan in the Issue description (M6-Q13).
// development.yaml stays the legacy-equivalent template, unchanged.
func TestPlannedTemplateDevelopmentStagesAsInDevelopmentTemplate(t *testing.T) {
	planned, development := templateDocument(t, plannedTemplatePath), templateDocument(t, templatePath)
	for _, stage := range []string{"ci", "ci_fix", "review", "review_fix"} {
		if got, want := member(t, planned, "stages."+stage), member(t, development, "stages."+stage); !reflect.DeepEqual(got, want) {
			t.Errorf("Stage %s = %v, want it as in development.yaml: %v", stage, got, want)
		}
	}
	got, want := member(t, planned, "stages.development"), member(t, development, "stages.development")
	if triggers, _ := got["triggers"].([]any); !reflect.DeepEqual(triggers, []any{map[string]any{"omnigrex_action": "implement", "description": "Start the implementation of the plan."}}) {
		t.Errorf("development triggers = %v, want only the implement action with its description", got["triggers"])
	}
	instructions, _ := got["instructions"].(string)
	if !regexp.MustCompile(`(?i)\bplan\b`).MatchString(instructions) || !strings.Contains(strings.ToLower(instructions), "description") {
		t.Errorf("development instructions %q, want them to name the plan in the Issue description as the requirement", instructions)
	}
	for name, value := range want {
		if name == "triggers" || name == "instructions" {
			continue
		}
		if !reflect.DeepEqual(got[name], value) {
			t.Errorf("development %s = %v, want it as in development.yaml: %v", name, got[name], value)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("development has the member %s, which development.yaml's has not", name)
		}
	}
	if !reflect.DeepEqual(planned["on_handoff"], development["on_handoff"]) {
		t.Errorf("on_handoff = %v, want it as in development.yaml: %v", planned["on_handoff"], development["on_handoff"])
	}
	states := member(t, planned, "states")
	for name, value := range member(t, development, "states") {
		if !reflect.DeepEqual(states[name], value) {
			t.Errorf("states.%s = %v, want it as in development.yaml: %v", name, states[name], value)
		}
	}
	if len(states) != len(member(t, development, "states"))+1 {
		t.Errorf("states = %v, want development.yaml's and idle", states)
	}
	stages := member(t, planned, "stages")
	if len(stages) != len(member(t, development, "stages"))+1 {
		t.Errorf("Stages = %d, want development.yaml's and planning", len(stages))
	}
}

// documentation reads the Markdown file at path, relative to the
// repository root.
func documentation(t *testing.T, path string) string {
	t.Helper()
	return string(repositoryFile(t, path))
}

// replanAdvice matches a line that advises replanning only before
// /omnigrex implement (M6-Q15).
var replanAdvice = regexp.MustCompile(`(?i)replan.*\bbefore\b.*/omnigrex implement|/omnigrex implement.*\bafter\b.*replan`)

// The user guide's planning page presents the template's flow: its binding
// label, the commands that continue it, the indicators it shows, and the
// advice to replan only before /omnigrex implement (M6-Q15, Q16). The
// commands and labels page, the one page of every Omnigrex label (M7-Q59),
// lists the template's planning status and idle indicator.
func TestPlanningUserDocumentation(t *testing.T) {
	planning := documentation(t, "docs/users/planning.md")
	for _, want := range []string{"omnigrex:workflow:planned-development", "/omnigrex implement", "/omnigrex replan", "omnigrex:plan-ready"} {
		if !strings.Contains(planning, want) {
			t.Errorf("docs/users/planning.md does not name %s", want)
		}
	}
	if !replanAdvice.MatchString(planning) {
		t.Errorf("docs/users/planning.md has no line that advises replanning only before /omnigrex implement")
	}
	if strings.Contains(planning, "ships no planning Workflow") {
		t.Errorf("docs/users/planning.md still says that Omnigrex ships no planning Workflow")
	}
	labels := documentation(t, "docs/users/commands.md")
	for _, label := range []string{"`omnigrex:planning`", "`omnigrex:plan-ready`"} {
		if !regexp.MustCompile(`(?m)^\|\s*` + regexp.QuoteMeta(label) + `\s*\|`).MatchString(labels) {
			t.Errorf("docs/users/commands.md has no table row for %s", label)
		}
	}
}

// yamlBlocks returns the fenced YAML code blocks of Markdown content.
func yamlBlocks(content string) []string {
	var blocks []string
	for _, match := range regexp.MustCompile("(?ms)^```ya?ml\n(.*?)^```").FindAllStringSubmatch(content, -1) {
		blocks = append(blocks, match[1])
	}
	return blocks
}

// The repository owners' guide presents planned-development.yaml with the
// advice to replan only before /omnigrex implement (M6-Q15), and a
// documented snippet shows the comment-only variant (M6-Q16, section 3.7):
// a plan_published outcome whose github_comment includes the agent output
// and no description update, and development instructions that point at
// get_plan, since the conversation's entry of the comment does not hold the
// plan (decision 0107).
func TestPlanningRepositoryOwnerDocumentation(t *testing.T) {
	directory := filepath.Join("..", "..", "..", "docs", "repository-owners")
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	presented, advised, snippet := false, false, false
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".md" {
			continue
		}
		content := documentation(t, "docs/repository-owners/"+entry.Name())
		if !strings.Contains(content, "planned-development.yaml") {
			continue
		}
		presented = true
		advised = advised || replanAdvice.MatchString(content)
		for _, block := range yamlBlocks(content) {
			var parsed any
			if yaml.Unmarshal([]byte(block), &parsed) != nil {
				continue
			}
			commentOnly := strings.Contains(block, "plan_published") && strings.Contains(block, "github_comment") &&
				strings.Contains(block, "include_agent_output: true") && !strings.Contains(block, "github_issue_description_update")
			pointsAtPlan := regexp.MustCompile(`(?im)^\s*instructions:.*\bplan that get_plan returns\b`).MatchString(block)
			snippet = snippet || commentOnly && pointsAtPlan
		}
	}
	if !presented {
		t.Fatal("no guide under docs/repository-owners presents planned-development.yaml")
	}
	if !advised {
		t.Error("the repository owners' guide to planned-development.yaml does not advise replanning only before /omnigrex implement")
	}
	if !snippet {
		t.Error("the repository owners' guide to planned-development.yaml has no YAML snippet of the comment-only variant: a plan_published outcome whose github_comment has include_agent_output: true, no github_issue_description_update, and development instructions that point at the plan that get_plan returns")
	}
}
