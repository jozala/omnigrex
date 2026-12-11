package turnexecution_test

// V8 fix round 1 (LL3, integrity finding 1): the redaction the coordinator
// applies to agent text, coordinator.Config.Redact, is composed by one named
// function that cmd/omnigrex and the scenario targets share, so the LL3
// scenarios exercise the deployed composition:
//
//	// AgentTextRedactor returns the coordinator's redactor of agent text
//	// (coordinator.Config.Redact): it leaves out the model provider
//	// credential bundle that every agent holds, as CredentialRedactor
//	// does, and, when subscription is not nil, the subscription
//	// credentials that subscription.Redact leaves out.
//	func AgentTextRedactor(providerCredential json.RawMessage, subscription *providerauth.Manager) func(string) string

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/providerauth"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

const (
	bundleAPIKey       = "sk-bundle-provider-key-Q8mZ3rT6"
	subscriptionAccess = "subscription-access-token-W4nP9kL2"
	subscriptionID     = "subscription-id-token-H7vB1xC5"
	subscriptionRenew  = "subscription-refresh-token-D2fG8jK0"
)

// signedInSubscription returns a subscription Manager over a credential
// store that holds a signed-in credential.
func signedInSubscription(t *testing.T) *providerauth.Manager {
	t.Helper()
	directory := t.TempDir()
	state, err := json.Marshal(map[string]any{
		"version": 1, "host_id": "urn:uuid:5b0a3f8e-6c1d-4b2a-9e7f-0d1c2b3a4f5e", "generation": "8c7d6e5f-4a3b-4c2d-8e1f-0a9b8c7d6e5f",
		"credential": map[string]any{
			"client_id": "app_test", "subject": "user-1", "id_token": subscriptionID, "access_token": subscriptionAccess,
			"refresh_token": subscriptionRenew, "scopes": []string{"openid"}, "expires_at": time.Now().Add(time.Hour).UTC(),
		},
		"auth_blocked": false, "quota_blocked": false, "refresh_pending": false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "chatgpt.json"), state, 0o600); err != nil {
		t.Fatal(err)
	}
	manager, err := providerauth.New(directory)
	if err != nil {
		t.Fatalf("providerauth.New() error = %v", err)
	}
	t.Cleanup(func() { manager.Close() })
	return manager
}

// LL3: the coordinator's redactor leaves out the provider API key of the
// credential bundle and the subscription's tokens, and keeps the rest of the
// text.
func TestAgentTextRedactorLeavesOutTheProviderKeyAndTheSubscriptionTokens(t *testing.T) {
	bundle := json.RawMessage(`{"openai":{"type":"api_key","key":"` + bundleAPIKey + `"}}`)
	text := "Used " + bundleAPIKey + ", then " + subscriptionAccess + ", " + subscriptionID + ", and " + subscriptionRenew + " to build it."

	redacted := turnexecution.AgentTextRedactor(bundle, signedInSubscription(t))(text)
	for _, secret := range []string{bundleAPIKey, subscriptionAccess, subscriptionID, subscriptionRenew} {
		if strings.Contains(redacted, secret) {
			t.Errorf("redacted text %q holds the secret %s", redacted, secret)
		}
	}
	if !strings.HasPrefix(redacted, "Used ") || !strings.HasSuffix(redacted, " to build it.") {
		t.Errorf("redacted text %q, want the text around the secrets kept", redacted)
	}

	withoutSubscription := turnexecution.AgentTextRedactor(bundle, nil)(text)
	if strings.Contains(withoutSubscription, bundleAPIKey) {
		t.Errorf("redacted text without a subscription %q holds the provider API key", withoutSubscription)
	}
}

// The deployed composition (cmd/omnigrex) and the scenario targets, the
// composed one of configurabletarget's tests included, set
// coordinator.Config.Redact to AgentTextRedactor, so the LL3 scenarios
// exercise the redaction the deployment runs, never a copy of its wiring.
func TestTheCoordinatorRedactsThroughAgentTextRedactorEverywhere(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "..", "..")
	for _, directory := range []string{"cmd/omnigrex", "internal/scenario/configurabletarget"} {
		found := 0
		for _, path := range sourceFiles(t, filepath.Join(root, directory)) {
			parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(parsed, func(node ast.Node) bool {
				literal, ok := node.(*ast.CompositeLit)
				if !ok || !isSelector(literal.Type, "coordinator", "Config") {
					return true
				}
				for _, element := range literal.Elts {
					field, ok := element.(*ast.KeyValueExpr)
					if !ok || !isIdent(field.Key, "Redact") {
						continue
					}
					found++
					call, ok := field.Value.(*ast.CallExpr)
					if !ok || !isSelector(call.Fun, "turnexecution", "AgentTextRedactor") {
						t.Errorf("%s: coordinator.Config.Redact is not turnexecution.AgentTextRedactor(...)", path)
						continue
					}
					if directory == "cmd/omnigrex" {
						wantDeployedRedactorArguments(t, path, parsed, call)
					}
				}
				return true
			})
		}
		if found == 0 {
			t.Errorf("%s composes no coordinator.Config with Redact: turnexecution.AgentTextRedactor(...)", directory)
		}
	}
}

// wantDeployedRedactorArguments checks that the deployment's
// AgentTextRedactor call redacts what the deployment hands its agents: its
// credential argument is the provider credential the execution Worker gives
// every Turn (the value of a ProviderCredentialJSON member in the same
// file), and its subscription argument is the deployment's
// *providerauth.Manager, never nil.
func wantDeployedRedactorArguments(t *testing.T, path string, file *ast.File, call *ast.CallExpr) {
	t.Helper()
	if len(call.Args) != 2 {
		t.Errorf("%s: AgentTextRedactor takes %d arguments, want the provider credential and the subscription", path, len(call.Args))
		return
	}
	handedToTurns := map[string]bool{}
	managers := map[string]bool{}
	ast.Inspect(file, func(node ast.Node) bool {
		switch typed := node.(type) {
		case *ast.KeyValueExpr:
			if value, ok := typed.Value.(*ast.Ident); ok && isIdent(typed.Key, "ProviderCredentialJSON") {
				handedToTurns[value.Name] = true
			}
		case *ast.ValueSpec:
			if star, ok := typed.Type.(*ast.StarExpr); ok && isSelector(star.X, "providerauth", "Manager") {
				for _, name := range typed.Names {
					managers[name.Name] = true
				}
			}
		}
		return true
	})
	if credential, ok := call.Args[0].(*ast.Ident); !ok || !handedToTurns[credential.Name] {
		t.Errorf("%s: AgentTextRedactor's credential argument %s is not the provider credential the execution Worker hands every Turn (%v)", path, types(call.Args[0]), handedToTurns)
	}
	if subscription, ok := call.Args[1].(*ast.Ident); !ok || !managers[subscription.Name] {
		t.Errorf("%s: AgentTextRedactor's subscription argument %s is not the deployment's *providerauth.Manager (%v)", path, types(call.Args[1]), managers)
	}
}

// types renders an argument expression for a test message.
func types(expression ast.Expr) string {
	if identifier, ok := expression.(*ast.Ident); ok {
		return identifier.Name
	}
	return fmt.Sprintf("%T", expression)
}

func sourceFiles(t *testing.T, directory string) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(directory, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

func isSelector(expression ast.Expr, pkg, name string) bool {
	selector, ok := expression.(*ast.SelectorExpr)
	return ok && isIdent(selector.X, pkg) && selector.Sel.Name == name
}

func isIdent(expression ast.Expr, name string) bool {
	identifier, ok := expression.(*ast.Ident)
	return ok && identifier.Name == name
}
