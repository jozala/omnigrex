package store

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/store/migrations"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// promptErrorClassifications reads every prompt error classification of the
// platform contract from its single source, the PromptErrorClassification
// constants of internal/turnexecution/prompt.go, with the names that declare
// them, so a classification added there is checked here without a second
// list to keep in step.
func promptErrorClassifications(t *testing.T) map[turnexecution.PromptErrorClassification]string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "../turnexecution/prompt.go", nil, 0)
	if err != nil {
		t.Fatalf("parse the prompt error classifications: %v", err)
	}
	classes := map[turnexecution.PromptErrorClassification]string{}
	for _, declaration := range file.Decls {
		general, ok := declaration.(*ast.GenDecl)
		if !ok || general.Tok != token.CONST {
			continue
		}
		for _, spec := range general.Specs {
			value := spec.(*ast.ValueSpec)
			if typed, ok := value.Type.(*ast.Ident); !ok || typed.Name != "PromptErrorClassification" {
				continue
			}
			for index, name := range value.Names {
				literal, ok := value.Values[index].(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING {
					t.Fatalf("classification %s is no string literal", name.Name)
				}
				unquoted, err := strconv.Unquote(literal.Value)
				if err != nil {
					t.Fatal(err)
				}
				classes[turnexecution.PromptErrorClassification(unquoted)] = name.Name
			}
		}
	}
	if len(classes) == 0 {
		t.Fatal("internal/turnexecution/prompt.go declares no PromptErrorClassification")
	}
	return classes
}

func sqlLiterals(list string) []string {
	var literals []string
	for _, literal := range strings.Split(list, ",") {
		literal = strings.TrimSuffix(strings.TrimSpace(literal), "::text")
		literals = append(literals, strings.Trim(literal, "'"))
	}
	slices.Sort(literals)
	return literals
}

// TestSubscriptionPrerequisiteClassesAgreeAcrossSQLAndGo pins that every
// copy of the prompt error classifications agrees with their source, the
// constants of internal/turnexecution/prompt.go:
//
//   - the subscription prerequisite classes excluded from prompt activity in
//     SQL (agentTurnPromptActivitySQL, read by the terminal capture
//     requirement and the never-started proof) are exactly the classes the
//     platform treats as early-prerequisite evidence
//     (turnexecution.SubscriptionPromptFailure, through
//     subscriptionPrerequisiteClass), which are exactly the
//     PromptErrorSubscription constants. A class the SQL omits would demand
//     a terminal capture of a Turn whose prompt never ran; a class only the
//     SQL lists would exempt a Turn whose prompt ran.
//   - the classes the Store accepts as published and prompt evidence
//     (validPromptErrorClass, validAgentTurnPromptEvidence) and the
//     embedded migrations' agent_turns_prompt_error_class_check are exactly
//     the source's classes.
func TestSubscriptionPrerequisiteClassesAgreeAcrossSQLAndGo(t *testing.T) {
	t.Parallel()
	classes := promptErrorClassifications(t)
	var all, subscription []string
	for class, name := range classes {
		all = append(all, string(class))
		platform := turnexecution.SubscriptionPromptFailure(class)
		if platform != strings.HasPrefix(name, "PromptErrorSubscription") {
			t.Errorf("turnexecution.SubscriptionPromptFailure(%s) = %t, want it exactly for the PromptErrorSubscription constants", name, platform)
		}
		if store := subscriptionPrerequisiteClass(string(class)); store != platform {
			t.Errorf("subscriptionPrerequisiteClass(%s) = %t, turnexecution.SubscriptionPromptFailure = %t", class, store, platform)
		}
		if !validPromptErrorClass(string(class)) || !validAgentTurnPromptEvidence("", string(class)) {
			t.Errorf("classification %s is not valid published or prompt evidence", class)
		}
		if platform {
			subscription = append(subscription, string(class))
		}
	}
	slices.Sort(all)
	slices.Sort(subscription)

	match := regexp.MustCompile(`prompt_error_class, ''\) NOT IN \(([^)]*)\)`).FindStringSubmatch(agentTurnPromptActivitySQL)
	if match == nil {
		t.Fatalf("agentTurnPromptActivitySQL has no subscription class exclusion:\n%s", agentTurnPromptActivitySQL)
	}
	if inSQL := sqlLiterals(match[1]); !slices.Equal(inSQL, subscription) {
		t.Errorf("SQL subscription classes = %v, Go subscription classes = %v, want one set", inSQL, subscription)
	}

	// The latest definition of the check in any embedded migration holds.
	checks := regexp.MustCompile(`agent_turns_prompt_error_class_check CHECK \(\(prompt_error_class = ANY \(ARRAY\[([^\]]*)\]\)\)\)`).FindAllStringSubmatch(migrationsSQL(t), -1)
	if len(checks) == 0 {
		t.Fatal("no embedded migration defines agent_turns_prompt_error_class_check")
	}
	check := checks[len(checks)-1]
	if inCheck := sqlLiterals(check[1]); !slices.Equal(inCheck, all) {
		t.Errorf("agent_turns_prompt_error_class_check classes = %v, source classes = %v, want one set", inCheck, all)
	}

	for _, unknown := range []string{"", "SUBSCRIPTION", "subscription_quota", "SUBSCRIPTION_OTHER", "deadline", "TIMEOUT"} {
		if classes[turnexecution.PromptErrorClassification(unknown)] != "" {
			continue
		}
		if validPromptErrorClass(unknown) {
			t.Errorf("validPromptErrorClass(%q) = true for a class the source does not declare", unknown)
		}
		if subscriptionPrerequisiteClass(unknown) || turnexecution.SubscriptionPromptFailure(turnexecution.PromptErrorClassification(unknown)) {
			t.Errorf("unknown class %q is treated as a subscription prerequisite", unknown)
		}
	}
}

// migrationsSQL returns the SQL of every embedded migration, in version
// order: the baseline and the forward migrations after it.
func migrationsSQL(t *testing.T) string {
	t.Helper()
	names, err := fs.Glob(migrations.Files, "*.sql")
	if err != nil || len(names) == 0 {
		t.Fatalf("read the embedded migrations: %v", err)
	}
	slices.Sort(names)
	var schema strings.Builder
	for _, name := range names {
		content, err := fs.ReadFile(migrations.Files, name)
		if err != nil {
			t.Fatal(err)
		}
		schema.Write(content)
	}
	return schema.String()
}
