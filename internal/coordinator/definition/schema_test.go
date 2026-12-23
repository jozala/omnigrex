package definition_test

// The published JSON Schema of version 1 is generated from the code
// registries, so the schema and the validator cannot drift (Q7, plan
// sections 3.1 and 6.5). These tests check the generated schema against
// Parse on a corpus of documents and on every registered kind, with a small
// JSON Schema evaluator of the keywords listed in schemaKeywords. A schema
// that uses any other keyword fails, so the drift check never silently
// skips part of the schema.
//
// Some rules are semantic and need not be expressed in the schema, such as
// an event that nothing emits or an input that no trigger provides: for those
// documents only Parse's verdict is checked. Every other document must get
// the same verdict from both.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

func generatedSchema(t *testing.T) map[string]any {
	t.Helper()
	content, err := definition.Schema()
	if err != nil {
		t.Fatalf("Schema() error = %v", err)
	}
	again, err := definition.Schema()
	if err != nil || !bytes.Equal(again, content) {
		t.Fatalf("Schema() is not deterministic")
	}
	schema, ok := decodeJSON(t, content).(map[string]any)
	if !ok {
		t.Fatalf("Schema() = %s is not a JSON object", content)
	}
	return schema
}

func TestSchemaUsesOnlyCheckedKeywordsAndClosesEveryObject(t *testing.T) {
	schema := generatedSchema(t)
	if schema["$schema"] != "https://json-schema.org/draft/2020-12/schema" {
		t.Errorf("$schema = %v, want draft 2020-12", schema["$schema"])
	}
	walkSchemas(schema, "#", func(path string, node map[string]any) {
		for keyword := range node {
			if !schemaKeywords[keyword] {
				t.Errorf("%s uses keyword %q, which the drift check cannot evaluate", path, keyword)
			}
		}
		// Strict decoding rejects unknown keys, so no object schema may
		// accept undeclared members.
		if node["type"] == "object" {
			additional, present := node["additionalProperties"]
			if !present || additional == true {
				t.Errorf("%s is an object schema that accepts undeclared members", path)
			}
		}
	})
}

// schemaCase is one corpus document with the verdict both checks must give,
// or, when semantic, an invalid document whose schema verdict is free.
type schemaCase struct {
	content  string
	valid    bool
	semantic bool
}

func schemaCorpus() map[string]schemaCase {
	replace := func(old, replacement string) string { return strings.Replace(walkingSkeleton, old, replacement, 1) }
	return map[string]schemaCase{
		"walking skeleton":        {content: walkingSkeleton, valid: true},
		"reformatted":             {content: reformatted, valid: true},
		"without optional fields": {content: "version: 1\nstages:\n  development:\n    profile: developer\n    triggers: [{ omnigrex_event: workflow.started }]\n    outcomes: { published: { kind: change_proposal_published } }\n", valid: true},
		"ends_attempt false":      {content: replace("ends_attempt: true", "ends_attempt: false"), valid: true},
		"two outcomes":            {content: walkingSkeleton + "      opened:\n        kind: change_proposal_published\n", valid: true},
		"no version":              {content: replace("version: 1\n", "")},
		"version 2":               {content: replace("version: 1\n", "version: 2\n")},
		"string version":          {content: replace("version: 1\n", "version: \"1\"\n")},
		"unknown top-level key":   {content: walkingSkeleton + "name: x\n"},
		"no stages":               {content: "version: 1\n"},
		"empty stages":            {content: "version: 1\nstages: {}\n"},
		"invalid stage name":      {content: replace("  development:\n", "  Development:\n")},
		"unknown stage key":       {content: replace("    profile: developer\n", "    profile: developer\n    max_activations: 3\n")},
		"Stage kind":              {content: replace("    profile: developer\n", "    kind: github_checks\n")},
		"no profile":              {content: replace("    profile: developer\n", "")},
		"invalid profile name":    {content: replace("profile: developer", "profile: \"Developer Profile\"")},
		"non-string instructions": {content: replace("instructions: Implement the Issue and open one Change Proposal.", "instructions: 7")},
		// V9 (Q17) registers review as an input source, which only a
		// github_pull_request_review trigger supplies: from the built-in
		// start it is a semantic error, and an unregistered name stays a
		// schema error.
		"unknown input source":      {content: replace("inputs: [work_item]", "inputs: [pull_request]")},
		"unsupplied input source":   {content: replace("inputs: [work_item]", "inputs: [review]"), semantic: true},
		"duplicate input":           {content: replace("inputs: [work_item]", "inputs: [work_item, work_item]")},
		"no triggers":               {content: replace("    triggers:\n      - omnigrex_event: workflow.started\n", "")},
		"empty triggers":            {content: replace("    triggers:\n      - omnigrex_event: workflow.started\n", "    triggers: []\n")},
		"unregistered trigger":      {content: replace("omnigrex_event: workflow.started", "github_issue_assigned: alice")},
		"empty trigger":             {content: replace("      - omnigrex_event: workflow.started\n", "      - {}\n")},
		"two trigger kinds":         {content: replace("      - omnigrex_event: workflow.started\n", "      - { omnigrex_event: workflow.started, github_push: change_proposal }\n")},
		"non-string event":          {content: replace("omnigrex_event: workflow.started", "omnigrex_event: [workflow.started]")},
		"no outcomes":               {content: strings.Split(walkingSkeleton, "    outcomes:\n")[0]},
		"empty outcomes":            {content: strings.Split(walkingSkeleton, "    outcomes:\n")[0] + "    outcomes: {}\n"},
		"invalid outcome name":      {content: replace("      published:\n", "      Published:\n")},
		"outcome without kind":      {content: replace("        kind: change_proposal_published\n", "")},
		"unregistered outcome kind": {content: replace("kind: change_proposal_published", "kind: merged")},
		"outcome actions":           {content: walkingSkeleton + "        actions: [{ omnigrex_event: proposal.published }]\n", valid: true},
		"non-boolean ends_attempt":  {content: replace("ends_attempt: true", "ends_attempt: \"true\"")},
		"event that nothing emits":  {content: replace("omnigrex_event: workflow.started", "omnigrex_event: proposal.published"), semantic: true},
		// workflow.started provides no Change Proposal; V2 offers the input
		// source to Stages whose trigger provides one (Q17), so only the
		// semantic rule rejects it here.
		"change_proposal input": {content: replace("inputs: [work_item]", "inputs: [change_proposal]"), semantic: true},
		// V2 (v2_test.go): the review chain, hooks, Stage status labels, and
		// actions, and what V2 still rejects.
		"review chain":           {content: reviewChain, valid: true},
		"on_start hook":          {content: replace("    profile: developer\n", "    profile: developer\n    on_start: [{ github_label_add: omnigrex:developing }]\n"), valid: true},
		"status indicator":       {content: replace("    profile: developer\n", "    profile: developer\n    status: {github_label: omnigrex:developing}\n"), valid: true},
		"every action kind":      {content: walkingSkeleton + "        actions:\n          - github_label_add: work:done\n          - github_label_remove: work:started\n          - github_comment: The work is done.\n          - omnigrex_event: work.done\n", valid: true},
		"empty actions":          {content: walkingSkeleton + "        actions: []\n"},
		"unregistered action":    {content: walkingSkeleton + "        actions: [{ github_close: true }]\n"},
		"action with two kinds":  {content: walkingSkeleton + "        actions: [{ github_label_add: a, github_label_remove: b }]\n"},
		"empty label action":     {content: walkingSkeleton + "        actions: [{ github_label_add: \"\" }]\n"},
		"empty comment action":   {content: walkingSkeleton + "        actions: [{ github_comment: \"\" }]\n"},
		"invalid emitted event":  {content: walkingSkeleton + "        actions: [{ omnigrex_event: Done }]\n"},
		"ignore_failure":         {content: walkingSkeleton + "        actions: [{ github_comment: Done., ignore_failure: true }]\n", valid: true},
		"status of no indicator": {content: replace("    profile: developer\n", "    profile: developer\n    status: omnigrex:developing\n")},
		"Stage on_handoff hook":  {content: replace("    profile: developer\n", "    profile: developer\n    on_handoff: [{ github_comment: Handed off. }]\n")},
		// V3 (v3_test.go): budgets, the hooks, and the change loop.
		"review loop":                    {content: reviewLoop, valid: true},
		"Stage budget":                   {content: replace("    profile: developer\n", "    profile: developer\n    max_activations_per_attempt: 2\n"), valid: true},
		"zero Stage budget":              {content: replace("    profile: developer\n", "    profile: developer\n    max_activations_per_attempt: 0\n")},
		"string Stage budget":            {content: replace("    profile: developer\n", "    profile: developer\n    max_activations_per_attempt: \"2\"\n")},
		"on_limit_exhausted hook":        {content: replace("    profile: developer\n", "    profile: developer\n    on_limit_exhausted: [{ github_comment: Limit reached. }]\n"), valid: true},
		"empty on_limit_exhausted hook":  {content: replace("    profile: developer\n", "    profile: developer\n    on_limit_exhausted: []\n")},
		"Workflow on_handoff hook":       {content: replace("version: 1\n", "version: 1\non_handoff: [{ github_label_add: work:handed-off }]\n"), valid: true},
		"empty Workflow on_handoff hook": {content: replace("version: 1\n", "version: 1\non_handoff: []\n")},
		"on_handoff event":               {content: replace("version: 1\n", "version: 1\non_handoff: [{ omnigrex_event: work.handed-off }]\n"), semantic: true},
		"changes requested outcome":      {content: replace("kind: change_proposal_published", "kind: review_changes_requested"), valid: true},
		"event input of an event":        {content: strings.Replace(reviewChain, "inputs: [work_item, change_proposal, event]", "inputs: [event]", 1), valid: true},
		"review subscribed to nothing":   {content: strings.Replace(reviewChain, "omnigrex_event: proposal.published\n    outcomes", "omnigrex_event: proposal.ready\n    outcomes", 1), semantic: true},
		// V4 (v4_test.go): the github_checks Stage kind.
		"CI gate":                          {content: ciGate, valid: true},
		"explicit check selectors":         {content: strings.Replace(ciGate, "    checks: required\n", "    checks:\n      - { name: build, source: check, app_id: 7 }\n      - { name: lint, source: status }\n", 1), valid: true},
		"timed_out outcome":                {content: strings.Replace(ciGate, "          - omnigrex_event: ci.failed\n  ci_fix:", "          - omnigrex_event: ci.failed\n      timed_out:\n        ends_attempt: false\n  ci_fix:", 1), valid: true},
		"checks Stage without checks":      {content: strings.Replace(ciGate, "    checks: required\n", "", 1)},
		"checks Stage without a deadline":  {content: strings.Replace(ciGate, "    deadline: 60m\n", "", 1)},
		"unknown check selection":          {content: strings.Replace(ciGate, "checks: required", "checks: any", 1)},
		"all checks of a Change Proposal":  {content: strings.Replace(ciGate, "checks: required", "checks: all", 1), semantic: true},
		"empty check selectors":            {content: strings.Replace(ciGate, "checks: required", "checks: []", 1)},
		"check selector without a name":    {content: strings.Replace(ciGate, "    checks: required\n", "    checks:\n      - { source: check }\n", 1)},
		"check selector of another source": {content: strings.Replace(ciGate, "    checks: required\n", "    checks:\n      - { name: ci, source: deployment }\n", 1)},
		"check selector of App 0":          {content: strings.Replace(ciGate, "    checks: required\n", "    checks:\n      - { name: ci, app_id: 0 }\n", 1)},
		"checks Stage with a profile":      {content: strings.Replace(ciGate, "    deadline: 60m\n", "    deadline: 60m\n    profile: developer\n", 1)},
		"checks Stage with a budget":       {content: strings.Replace(ciGate, "    deadline: 60m\n", "    deadline: 60m\n    max_activations_per_attempt: 2\n", 1)},
		"checks outcome with a kind":       {content: strings.Replace(ciGate, "      passed:\n        actions:\n", "      passed:\n        kind: review_approved\n        actions:\n", 1)},
		"unknown checks outcome":           {content: strings.Replace(ciGate, "          - omnigrex_event: ci.failed\n  ci_fix:", "          - omnigrex_event: ci.failed\n      skipped:\n        ends_attempt: false\n  ci_fix:", 1)},
		"checks Stage without failed":      {content: strings.Replace(ciGate, "      failed:\n        actions:\n          - omnigrex_event: ci.failed\n", "", 1)},
		"checks on an agent Stage":         {content: replace("    profile: developer\n", "    profile: developer\n    checks: required\n")},
		"unregistered Stage kind":          {content: strings.Replace(ciGate, "kind: github_checks", "kind: github_deployment", 1)},
		// The duration bounds and the trigger rules are semantic.
		"deadline over 2h":                     {content: strings.Replace(ciGate, "deadline: 60m", "deadline: 3h", 1), semantic: true},
		"unparsable deadline":                  {content: strings.Replace(ciGate, "deadline: 60m", "deadline: an hour", 1), semantic: true},
		"checks Stage started by the Workflow": {content: checksOnly, semantic: true},
		// V6 (v6_test.go): the needs_human_input outcome kind, which does
		// not end the Attempt. V8 (v8_test.go, Q13) replaces V6's rule that
		// it runs no action: its label and comment actions run when its
		// activation starts waiting, and only omnigrex_event stays
		// forbidden there.
		"needs_human_input outcome":             {content: clarifyingSkeleton, valid: true},
		"needs_human_input ending the Attempt":  {content: clarifyingSkeleton + "        ends_attempt: true\n", semantic: true},
		"action on a needs_human_input outcome": {content: clarifyingSkeleton + "        actions: [{ github_comment: Waiting for an answer. }]\n", valid: true},
		"event on a needs_human_input outcome":  {content: clarifyingSkeleton + "        actions: [{ omnigrex_event: work.waiting }]\n", semantic: true},
		// V7 (v7_test.go): the blocked and done outcome kinds, ignore_failure,
		// and the Workflow's on_cancel hook.
		"lifecycle constructs":          {content: lifecycle, valid: true},
		"done outcome":                  {content: replace("kind: change_proposal_published", "kind: done"), valid: true},
		"blocked outcome":               {content: replace("kind: change_proposal_published\n        ends_attempt: true\n", "kind: blocked\n"), valid: true},
		"blocked ending the Attempt":    {content: replace("kind: change_proposal_published", "kind: blocked"), semantic: true},
		"non-boolean ignore_failure":    {content: walkingSkeleton + "        actions: [{ github_comment: Done., ignore_failure: yes please }]\n"},
		"ignore_failure alone":          {content: walkingSkeleton + "        actions: [{ ignore_failure: true }]\n"},
		"ignore_failure on an event":    {content: walkingSkeleton + "        actions: [{ omnigrex_event: work.done, ignore_failure: true }]\n", semantic: true},
		"Workflow on_cancel hook":       {content: replace("version: 1\n", "version: 1\non_cancel: [{ github_comment: Cancelled. }]\n"), valid: true},
		"empty Workflow on_cancel hook": {content: replace("version: 1\n", "version: 1\non_cancel: []\n")},
		"Stage on_cancel hook":          {content: replace("    profile: developer\n", "    profile: developer\n    on_cancel: [{ github_comment: Cancelled. }]\n")},
		"on_cancel event":               {content: replace("version: 1\n", "version: 1\non_cancel: [{ omnigrex_event: work.cancelled }]\n"), semantic: true},
		// V8 (v8_test.go): outcome descriptions and the github_comment object
		// form are structural; where an option may stand is semantic.
		"outcome description":                 {content: replace("        kind: change_proposal_published\n", "        kind: change_proposal_published\n        description: Declare once the Change Proposal is open.\n"), valid: true},
		"empty outcome description":           {content: replace("        kind: change_proposal_published\n", "        kind: change_proposal_published\n        description: \"\"\n")},
		"non-string outcome description":      {content: replace("        kind: change_proposal_published\n", "        kind: change_proposal_published\n        description: 7\n")},
		"outcome description over the bound":  {content: replace("        kind: change_proposal_published\n", "        kind: change_proposal_published\n        description: "+strings.Repeat("a", 1001)+"\n")},
		"checks outcome with a description":   {content: strings.Replace(ciGate, "      passed:\n        actions:\n", "      passed:\n        description: Every check passed.\n        actions:\n", 1)},
		"comment object form":                 {content: walkingSkeleton + "        actions: [{ github_comment: { text: Done., include_agent_output: true, redact: false } }]\n", valid: true},
		"comment object form without options": {content: walkingSkeleton + "        actions: [{ github_comment: { text: Done. } }]\n", valid: true},
		"comment object without text":         {content: walkingSkeleton + "        actions: [{ github_comment: { include_agent_output: true } }]\n"},
		"comment object with empty text":      {content: walkingSkeleton + "        actions: [{ github_comment: { text: \"\", include_agent_output: true } }]\n"},
		"comment object text over the bound":  {content: walkingSkeleton + "        actions: [{ github_comment: { text: " + strings.Repeat("a", 4097) + ", include_agent_output: true } }]\n"},
		"comment object with unknown member":  {content: walkingSkeleton + "        actions: [{ github_comment: { text: Done., mention: true } }]\n"},
		"non-boolean include_agent_output":    {content: walkingSkeleton + "        actions: [{ github_comment: { text: Done., include_agent_output: yes please } }]\n"},
		"non-boolean redact":                  {content: walkingSkeleton + "        actions: [{ github_comment: { text: Done., include_agent_output: true, redact: never } }]\n"},
		"comment options beside the object":   {content: walkingSkeleton + "        actions: [{ github_comment: Done., include_agent_output: true }]\n"},
		"redact on a label action":            {content: walkingSkeleton + "        actions: [{ github_label_add: work:done, redact: false }]\n"},
		"unredacted event of an outcome":      {content: walkingSkeleton + "        actions: [{ omnigrex_event: work.done, redact: false }]\n", valid: true},
		"Handoff cause in on_handoff":         {content: replace("version: 1\n", "version: 1\non_handoff: [{ github_comment: { text: Handed off., include_handoff_cause: true, include_agent_output: true } }]\n"), valid: true},
		"Handoff cause in an outcome":         {content: walkingSkeleton + "        actions: [{ github_comment: { text: Done., include_handoff_cause: true } }]\n", semantic: true},
		"agent output in on_start":            {content: replace("    profile: developer\n", "    profile: developer\n    on_start: [{ github_comment: { text: Started., include_agent_output: true } }]\n"), semantic: true},
		"agent output in on_cancel":           {content: replace("version: 1\n", "version: 1\non_cancel: [{ github_comment: { text: Cancelled., include_agent_output: true } }]\n"), semantic: true},
		"redact without agent text":           {content: walkingSkeleton + "        actions: [{ github_comment: { text: Done., redact: false } }]\n", semantic: true},
	}
}

func TestSchemaAndValidatorAgreeOnTheCorpus(t *testing.T) {
	schema := generatedSchema(t)
	for name, tc := range schemaCorpus() {
		schemaErr := validateDocument(t, schema, tc.content)
		_, parseErr := definition.Parse(definitionX, []byte(tc.content))
		if !tc.semantic && (schemaErr == nil) != tc.valid {
			t.Errorf("%s: schema verdict %v, want valid %t", name, schemaErr, tc.valid)
		}
		if (parseErr == nil) != tc.valid {
			t.Errorf("%s: Parse() error = %v, want valid %t", name, parseErr, tc.valid)
		}
	}
}

// Every registered outcome kind is accepted by both the schema and Parse,
// and a kind outside the registry by neither, so registering a kind in a
// later slice changes both at once. A kind that waits (V6,
// definition.KindWaits) keeps its activation, and V7's blocked hands the
// Work Item to a human, so neither ends the Attempt: their outcome is
// written without ends_attempt; with ends_attempt Parse rejects it, a
// semantic rule whose schema verdict is free, like the corpus entries
// "needs_human_input ending the Attempt" and "blocked ending the Attempt".
func TestSchemaAndValidatorFollowTheOutcomeKindRegistry(t *testing.T) {
	schema := generatedSchema(t)
	registered := definition.Registered().OutcomeKinds
	if len(registered) == 0 {
		t.Fatal("no outcome kind is registered")
	}
	const endsAttempt = "        ends_attempt: true\n"
	for _, kind := range append(slices.Clone(registered), "not_registered") {
		content := strings.Replace(walkingSkeleton, "kind: change_proposal_published", "kind: "+kind, 1)
		if definition.KindWaits(kind) || kind == "blocked" {
			if _, err := definition.Parse(definitionX, []byte(content)); err == nil {
				t.Errorf("outcome kind %s with ends_attempt: Parse() accepted it, want it rejected", kind)
			}
			content = strings.Replace(content, endsAttempt, "", 1)
		}
		want := slices.Contains(registered, kind)
		if err := validateDocument(t, schema, content); (err == nil) != want {
			t.Errorf("outcome kind %s: schema verdict %v, want valid %t", kind, err, want)
		}
		if _, err := definition.Parse(definitionX, []byte(content)); (err == nil) != want {
			t.Errorf("outcome kind %s: Parse() error = %v, want valid %t", kind, err, want)
		}
	}
}

// Every registered trigger and action kind is a member name of the schema,
// and no unregistered trigger or action kind of the plan is. V2 registers
// the first actions, so the schema offers outcome actions and the on_start
// hook, and still no member of a construct no merged slice implements.
func TestSchemaNamesExactlyTheRegisteredTriggersAndActions(t *testing.T) {
	schema := generatedSchema(t)
	members := map[string]bool{}
	walkSchemas(schema, "#", func(_ string, node map[string]any) {
		if properties, ok := node["properties"].(map[string]any); ok {
			for name := range properties {
				members[name] = true
			}
		}
	})
	registered := definition.Registered()
	kinds := append(slices.Clone(registered.Triggers), registered.Actions...)
	for _, name := range kinds {
		if !members[name] {
			t.Errorf("registered kind %s is not in the schema", name)
		}
	}
	for _, name := range []string{"github_label", "omnigrex_action", "github_pull_request_review", "github_push", "omnigrex_event", "github_label_add", "github_label_remove", "github_comment"} {
		if members[name] && !slices.Contains(kinds, name) {
			t.Errorf("the schema names %s, which no registry holds", name)
		}
	}
	for _, name := range []string{"actions", "on_start", "status", "states", "max_activations_per_attempt", "on_limit_exhausted", "on_handoff", "actor", "reactivates", "ignore_failure", "on_cancel"} {
		if !members[name] {
			t.Errorf("the schema has no %s member, which V2, V3, V5, V7, or V12 implements", name)
		}
	}
	// V12 (Q31): the Stage status_label is removed with the GitHub settings
	// file; a Stage declares its status indicator instead.
	if members["status_label"] {
		t.Error("the schema has a status_label member, which V12 removes (Q31)")
	}
}

// Each registered kind lives in a file of its own (plan section 6.5), so
// parallel slices add files instead of editing shared switches: a core kind
// in this package, and a GitHub provider kind in the provider's package
// (plan section 3.14, Q30).
func TestEveryRegisteredKindHasItsOwnFile(t *testing.T) {
	files := map[string][]string{}
	for _, root := range []string{".", "../../provider/github"} {
		err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			files[strings.TrimSuffix(entry.Name(), ".go")] = append(files[strings.TrimSuffix(entry.Name(), ".go")], path)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	registered := definition.Registered()
	for registry, names := range map[string][]string{
		"Stage kind": registered.StageKinds, "trigger": registered.Triggers, "outcome kind": registered.OutcomeKinds, "action": registered.Actions,
		"indicator": registered.Indicators,
	} {
		for _, name := range names {
			if len(files[name]) != 1 {
				t.Errorf("%s %s is defined in files %q, want exactly one file %s.go", registry, name, files[name], name)
			}
		}
	}
}

// schemaKeywords are the JSON Schema keywords evaluateSchema implements.
var schemaKeywords = map[string]bool{
	"$schema": true, "$id": true, "$defs": true, "$ref": true, "title": true, "description": true,
	"type": true, "enum": true, "const": true, "oneOf": true,
	"properties": true, "required": true, "additionalProperties": true, "propertyNames": true, "minProperties": true, "maxProperties": true,
	"items": true, "minItems": true, "maxItems": true, "uniqueItems": true,
	"minLength": true, "maxLength": true, "pattern": true, "minimum": true, "maximum": true,
}

// walkSchemas calls visit on every schema node of schema.
func walkSchemas(schema map[string]any, path string, visit func(string, map[string]any)) {
	visit(path, schema)
	for _, keyword := range []string{"properties", "$defs"} {
		if children, ok := schema[keyword].(map[string]any); ok {
			for name, child := range children {
				if node, ok := child.(map[string]any); ok {
					walkSchemas(node, path+"/"+keyword+"/"+name, visit)
				}
			}
		}
	}
	for _, keyword := range []string{"additionalProperties", "items", "propertyNames"} {
		if node, ok := schema[keyword].(map[string]any); ok {
			walkSchemas(node, path+"/"+keyword, visit)
		}
	}
	if alternatives, ok := schema["oneOf"].([]any); ok {
		for index, alternative := range alternatives {
			if node, ok := alternative.(map[string]any); ok {
				walkSchemas(node, fmt.Sprintf("%s/oneOf/%d", path, index), visit)
			}
		}
	}
}

func decodeJSON(t *testing.T, content []byte) any {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		t.Fatalf("decode JSON %s: %v", content, err)
	}
	return value
}

// validateDocument decodes the YAML document content as JSON data and
// evaluates schema on it. A document that is no single YAML mapping with
// string keys is invalid.
func validateDocument(t *testing.T, schema map[string]any, content string) error {
	t.Helper()
	var document any
	decoder := yaml.NewDecoder(strings.NewReader(content))
	if err := decoder.Decode(&document); err != nil {
		return fmt.Errorf("not YAML: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err == nil {
		return fmt.Errorf("more than one YAML document")
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		return fmt.Errorf("not JSON data: %w", err)
	}
	return evaluateSchema(schema, schema, decodeJSON(t, encoded), "$")
}

// evaluateSchema evaluates the keywords of schemaKeywords; root resolves
// local $ref pointers into $defs.
func evaluateSchema(root, schema map[string]any, value any, at string) error {
	if reference, ok := schema["$ref"].(string); ok {
		name, found := strings.CutPrefix(reference, "#/$defs/")
		definitions, _ := root["$defs"].(map[string]any)
		target, resolved := definitions[name].(map[string]any)
		if !found || !resolved {
			return fmt.Errorf("%s: unresolvable $ref %q", at, reference)
		}
		if err := evaluateSchema(root, target, value, at); err != nil {
			return err
		}
	}
	if kind, ok := schema["type"].(string); ok && !hasType(value, kind) {
		return fmt.Errorf("%s: %v is not of type %s", at, value, kind)
	}
	if constant, ok := schema["const"]; ok && !jsonEqual(constant, value) {
		return fmt.Errorf("%s: %v is not %v", at, value, constant)
	}
	if enum, ok := schema["enum"].([]any); ok && !slices.ContainsFunc(enum, func(member any) bool { return jsonEqual(member, value) }) {
		return fmt.Errorf("%s: %v is not one of %v", at, value, enum)
	}
	if alternatives, ok := schema["oneOf"].([]any); ok {
		matched := 0
		for _, alternative := range alternatives {
			if node, ok := alternative.(map[string]any); ok && evaluateSchema(root, node, value, at) == nil {
				matched++
			}
		}
		if matched != 1 {
			return fmt.Errorf("%s: %v matches %d oneOf alternatives, want exactly one", at, value, matched)
		}
	}
	switch typed := value.(type) {
	case map[string]any:
		return evaluateObject(root, schema, typed, at)
	case []any:
		return evaluateArray(root, schema, typed, at)
	case string:
		length := len([]rune(typed))
		if minimum, ok := schemaInt(schema, "minLength"); ok && length < minimum {
			return fmt.Errorf("%s: %q is shorter than %d", at, typed, minimum)
		}
		if maximum, ok := schemaInt(schema, "maxLength"); ok && length > maximum {
			return fmt.Errorf("%s: %q is longer than %d", at, typed, maximum)
		}
		if pattern, ok := schema["pattern"].(string); ok && !regexp.MustCompile(pattern).MatchString(typed) {
			return fmt.Errorf("%s: %q does not match %s", at, typed, pattern)
		}
	case json.Number:
		number, _ := new(big.Rat).SetString(typed.String())
		for keyword, below := range map[string]bool{"minimum": true, "maximum": false} {
			if bound, ok := schema[keyword].(json.Number); ok {
				limit, _ := new(big.Rat).SetString(bound.String())
				if comparison := number.Cmp(limit); below && comparison < 0 || !below && comparison > 0 {
					return fmt.Errorf("%s: %s is out of the bound %s %s", at, typed, keyword, bound)
				}
			}
		}
	}
	return nil
}

func evaluateObject(root, schema map[string]any, object map[string]any, at string) error {
	if required, ok := schema["required"].([]any); ok {
		for _, name := range required {
			if _, present := object[name.(string)]; !present {
				return fmt.Errorf("%s: missing required member %v", at, name)
			}
		}
	}
	if minimum, ok := schemaInt(schema, "minProperties"); ok && len(object) < minimum {
		return fmt.Errorf("%s: fewer than %d members", at, minimum)
	}
	if maximum, ok := schemaInt(schema, "maxProperties"); ok && len(object) > maximum {
		return fmt.Errorf("%s: more than %d members", at, maximum)
	}
	properties, _ := schema["properties"].(map[string]any)
	for name, member := range object {
		if names, ok := schema["propertyNames"].(map[string]any); ok {
			if err := evaluateSchema(root, names, name, at+"."+name+"(name)"); err != nil {
				return err
			}
		}
		if node, declared := properties[name].(map[string]any); declared {
			if err := evaluateSchema(root, node, member, at+"."+name); err != nil {
				return err
			}
			continue
		}
		switch additional := schema["additionalProperties"].(type) {
		case bool:
			if !additional {
				return fmt.Errorf("%s: undeclared member %q", at, name)
			}
		case map[string]any:
			if err := evaluateSchema(root, additional, member, at+"."+name); err != nil {
				return err
			}
		}
	}
	return nil
}

func evaluateArray(root, schema map[string]any, array []any, at string) error {
	if minimum, ok := schemaInt(schema, "minItems"); ok && len(array) < minimum {
		return fmt.Errorf("%s: fewer than %d items", at, minimum)
	}
	if maximum, ok := schemaInt(schema, "maxItems"); ok && len(array) > maximum {
		return fmt.Errorf("%s: more than %d items", at, maximum)
	}
	if unique, _ := schema["uniqueItems"].(bool); unique {
		for i := range array {
			for j := i + 1; j < len(array); j++ {
				if jsonEqual(array[i], array[j]) {
					return fmt.Errorf("%s: duplicate items %v", at, array[i])
				}
			}
		}
	}
	if items, ok := schema["items"].(map[string]any); ok {
		for index, item := range array {
			if err := evaluateSchema(root, items, item, fmt.Sprintf("%s[%d]", at, index)); err != nil {
				return err
			}
		}
	}
	return nil
}

func hasType(value any, kind string) bool {
	switch kind {
	case "object":
		_, ok := value.(map[string]any)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	case "string":
		_, ok := value.(string)
		return ok
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "integer":
		number, ok := value.(json.Number)
		if !ok {
			return false
		}
		rational, valid := new(big.Rat).SetString(number.String())
		return valid && rational.IsInt()
	case "number":
		_, ok := value.(json.Number)
		return ok
	case "null":
		return value == nil
	}
	return false
}

func schemaInt(schema map[string]any, keyword string) (int, bool) {
	number, ok := schema[keyword].(json.Number)
	if !ok {
		return 0, false
	}
	value, err := number.Int64()
	return int(value), err == nil
}

func jsonEqual(left, right any) bool {
	leftJSON, leftErr := json.Marshal(left)
	rightJSON, rightErr := json.Marshal(right)
	if leftErr != nil || rightErr != nil {
		return false
	}
	return bytes.Equal(normalizedNumbers(leftJSON), normalizedNumbers(rightJSON))
}

// normalizedNumbers re-encodes JSON so that equal numbers, such as 1 and 1.0,
// compare equal.
func normalizedNumbers(content []byte) []byte {
	var value any
	if json.Unmarshal(content, &value) != nil {
		return content
	}
	normalized, _ := json.Marshal(value)
	return normalized
}
