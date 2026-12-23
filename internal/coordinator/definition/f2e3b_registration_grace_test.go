package definition_test

// Phase-two slice F2e-3b, LL10 (plan section 3.15; legacy
// review.ci.registration-grace, lost in F1 without a decision): a
// github_checks Stage accepts an optional registration_grace, one minute by
// default, only with the required selection, and shorter than its
// deadline. It is a duration of whole hours, minutes, and seconds, as the
// deadline is. The published JSON Schema describes it (the schema golden
// testdata/workflow-schema.json of the GitHub provider is regenerated), and
// the Definition's canonical form and snapshot keep it. The GitHub
// provider's tests pin how a Stage reads it (f2e3b_registration_grace_test.go
// there) and how the evaluation applies it.

import (
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

// withGrace is the CI gate with registration_grace after its deadline.
func withGrace(t *testing.T, grace string) string {
	t.Helper()
	return withDeadline(t, "    deadline: 60m\n    registration_grace: "+grace+"\n")
}

// A Stage without registration_grace keeps today's canonical form, so its
// snapshot, and every snapshot hash recorded before LL10, is unchanged.
func TestARegistrationGraceIsCanonicalOnlyWhenSet(t *testing.T) {
	without, err := mustParse(t, definitionX, ciGate).Snapshot("0123456789abcdef0123456789abcdef01234567")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(without.Canonical), "registration_grace") {
		t.Errorf("canonical form without a registration grace = %s, want no registration_grace", without.Canonical)
	}
	with, err := mustParse(t, definitionX, withGrace(t, "3m")).Snapshot("0123456789abcdef0123456789abcdef01234567")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(with.Canonical), "registration_grace") || with.Hash == without.Hash {
		t.Errorf("canonical form with a registration grace = %s, want it to keep registration_grace", with.Canonical)
	}
}

// A registration grace is a positive duration (0s and negative values are
// rejected), valid only beside the required selection, and strictly shorter
// than the Stage's deadline; there is no other upper bound. Each rejection
// fails validation with a message naming the Stage and the setting, as the
// other Stage validation messages do: "stages.ci.registration_grace: ..."
// for a structural rejection, "Stage ci: the registration grace ..." for a
// semantic one (orchestrator decision 11 of F2e-3b).
func TestARegistrationGraceIsValidOnlyWithTheRequiredSelectionWithinTheDeadline(t *testing.T) {
	explicit := strings.Replace(withGrace(t, "3m"), "    checks: required\n", "    checks:\n      - { name: build }\n", 1)
	schema := generatedSchema(t)
	for name, tc := range map[string]struct {
		content  string
		valid    bool
		semantic bool
	}{
		"required selection with a grace":  {content: withGrace(t, "3m"), valid: true},
		"grace just under the deadline":    {content: withGrace(t, "59m59s"), valid: true},
		"explicit selection with a grace":  {content: explicit, semantic: true},
		"grace equal to the deadline":      {content: withGrace(t, "60m"), semantic: true},
		"grace equal to the deadline in h": {content: withGrace(t, "1h"), semantic: true},
		"grace longer than the deadline":   {content: withGrace(t, "2h"), semantic: true},
		"a zero grace":                     {content: withGrace(t, "0s"), semantic: true},
		"a zero grace in minutes":          {content: withGrace(t, "0m"), semantic: true},
		"a zero compound grace":            {content: withGrace(t, "0h0m0s"), semantic: true},
		"a negative grace":                 {content: withGrace(t, "-1m")},
		"the shortest grace":               {content: withGrace(t, "1s"), valid: true},
		"grace that is no duration":        {content: withGrace(t, "a minute")},
		"grace of milliseconds":            {content: withGrace(t, "1500ms")},
		"grace that is a number":           {content: withGrace(t, "60")},
	} {
		_, err := definition.Parse(definitionX, []byte(tc.content))
		if (err == nil) != tc.valid {
			t.Errorf("%s: Parse() error = %v, want valid %t", name, err, tc.valid)
		}
		// As in the schema corpus (schema_test.go), a semantic rule is the
		// validator's alone, so the schema's verdict is not checked for it.
		if schemaErr := validateDocument(t, schema, tc.content); !tc.semantic && (schemaErr == nil) != tc.valid {
			t.Errorf("%s: schema verdict %v, want valid %t", name, schemaErr, tc.valid)
		}
		if !tc.valid && err != nil && !namesTheStagesGrace(err.Error(), "ci") {
			t.Errorf("%s: Parse() error = %v, want it to name Stage ci and its registration grace", name, err)
		}
	}
	// The setting belongs to a github_checks Stage only.
	agent := strings.Replace(ciGate, "    inputs: [work_item]\n", "    inputs: [work_item]\n    registration_grace: 1m\n", 1)
	if _, err := definition.Parse(definitionX, []byte(agent)); err == nil || !strings.Contains(err.Error(), "development") || !strings.Contains(err.Error(), "registration_grace") {
		t.Errorf("Parse() of an agent Stage with a registration grace error = %v, want it to name Stage development and registration_grace", err)
	}
	if validateDocument(t, schema, agent) == nil {
		t.Error("the schema accepts a registration grace on an agent Stage")
	}
}

// namesTheStagesGrace reports whether a validation message names the Stage
// and its registration grace, in the structural form or the semantic one.
func namesTheStagesGrace(message, stage string) bool {
	return strings.Contains(message, "stages."+stage+".registration_grace") ||
		strings.Contains(message, "Stage "+stage+":") && (strings.Contains(message, "registration_grace") || strings.Contains(message, "registration grace"))
}

// The schema describes registration_grace as an optional member of a
// github_checks Stage, a duration string of the deadline's grammar.
func TestTheSchemaDescribesTheRegistrationGrace(t *testing.T) {
	definitions, _ := generatedSchema(t)["$defs"].(map[string]any)
	stage, _ := definitions["stage_github_checks"].(map[string]any)
	properties, _ := stage["properties"].(map[string]any)
	grace, found := properties["registration_grace"].(map[string]any)
	if !found {
		t.Fatalf("the github_checks Stage schema has no registration_grace member: %v", properties)
	}
	deadline, _ := properties["deadline"].(map[string]any)
	if grace["type"] != "string" || grace["pattern"] != deadline["pattern"] {
		t.Errorf("registration_grace = %v, want a string of the deadline's pattern %v", grace, deadline["pattern"])
	}
	if description, _ := grace["description"].(string); strings.TrimSpace(description) == "" {
		t.Error("registration_grace has no description")
	}
	required, _ := stage["required"].([]any)
	for _, member := range required {
		if member == "registration_grace" {
			t.Error("the github_checks Stage schema requires registration_grace; it is optional")
		}
	}
}
