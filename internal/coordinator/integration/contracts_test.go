package integration_test

// Phase-two slice F2e-2 (plan section 3.14, Q29): the coordinator core
// defines neutral contracts, and an integration provider, such as the GitHub
// provider of internal/provider/github, implements them. The contracts live
// in this core package, which both the core and a provider import, so a
// provider never needs the core's root package and the core's root package
// may still import a provider for the checks and evidence that F2e-3 moves.
//
// Expected API, written before it exists:
//
//	// WorkItemReference is a Work Item as its provider references it: the
//	// core's neutral identity and the provider's opaque subject.
//	type WorkItemReference struct {
//		ID      string
//		Subject json.RawMessage
//	}
//
//	// Trigger is one occurrence a provider delivers to the core: the
//	// delivery identity that deduplicates it, the trigger kind and value
//	// a Definition subscribes to (github_label work:notes), the bound
//	// revision, and the actor's permission, with the provider's own events
//	// already filtered out (Q16).
//	type Trigger struct {
//		Delivery, Kind, Value, Revision string
//		Permission Permission
//		// ... the Work Item reference and inputs, as the implementation
//		// needs them, all neutral.
//	}
//
//	// Permission resolves the actor's permission level, in today's
//	// repository-role vocabulary ("none", "read" to "admin"), when the core
//	// asks for it (F2e-2 r2): only after a subscription matched, or for the
//	// resume label or a binding, so that an occurrence that matches nothing
//	// reads no role.
//	type Permission interface {
//		Resolve(ctx context.Context) (string, error)
//	}
//
//	// ActionRequest is one action the core asks its provider to run,
//	// idempotently under Key, the key the coordinator gives (Q14).
//	type ActionRequest struct {
//		Key      string
//		WorkItem WorkItemReference
//		Kind     string // a provider action kind, such as github_label_add
//		Value    string
//		// ... the action context, neutral (V8 fills it).
//	}
//
//	// Presentation is the current states of a Work Item that its provider
//	// projects level-based (plan section 3.11); its shape is neutral.
//	type Presentation struct{ ... }
//
//	// Provider is the integration provider of the core's Work Items. An
//	// implementation may carry more methods, such as the read-only GitHub
//	// port the provider may pass the core until F2e-3.
//	type Provider interface {
//		DefinitionProvider() definition.Provider
//		Act(ctx context.Context, request ActionRequest) error
//		Present(ctx context.Context, presentation Presentation) error
//	}
//
//	// Core is the coordinator core as a provider delivers its triggers to
//	// it; *coordinator.Coordinator implements it.
//	type Core interface {
//		Receive(ctx context.Context, trigger Trigger) error
//		// Concerns is the cheap Work Item gate: whether a human trigger
//		// concerns one of the core's Work Items, from the core's records
//		// alone. The core evaluates the match itself, once, in Receive;
//		// there is no Matches.
//		Concerns(ctx context.Context, trigger Trigger) (bool, error)
//	}

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// The method set the contracts pin; an implementation may add methods.
var (
	_ func(integration.Provider) definition.Provider                                                        = integration.Provider.DefinitionProvider
	_ func(integration.Provider, context.Context, integration.ActionRequest) (integration.Published, error) = integration.Provider.Act
	_ func(integration.Provider, context.Context, integration.Presentation) error                           = integration.Provider.Present
	_ func(integration.Core, context.Context, integration.Trigger) error                                    = integration.Core.Receive
	_ func(integration.Core, context.Context, integration.Trigger) (bool, error)                            = integration.Core.Concerns
	_ func(integration.Permission, context.Context) (string, error)                                         = integration.Permission.Resolve
	// F2e-3b: the provider names the collaboration channel of a Work Item's
	// subject, which the core opens before the Work Item's first Turn
	// (decision 0055); the core never derives it from the subject itself.
	_ func(integration.Provider, context.Context, integration.WorkItemReference) (repository.CollaborationChannel, error) = integration.Provider.CollaborationChannel
)

// levelPermission is a test-local permission of a known level.
type levelPermission string

func (level levelPermission) Resolve(context.Context) (string, error) { return string(level), nil }

// The fields the contracts pin; an implementation may add neutral fields.
var (
	_ = integration.Trigger{Delivery: "", Kind: "", Value: "", Revision: "", Permission: levelPermission("write")}
	_ = integration.ActionRequest{Key: "", WorkItem: integration.WorkItemReference{ID: "", Number: 0, Repository: repository.CodeRepository{}, Issue: repository.LinkedIssue{}}, Kind: "", Value: ""}
)

// forbidden are the packages a neutral contract may not carry a type of:
// the GitHub API and webhook packages, the integration providers, and the
// GitHub MCP group.
var forbidden = []string{
	"github.com/jozala/omnigrex/internal/github",
	"github.com/jozala/omnigrex/internal/provider",
	"github.com/jozala/omnigrex/internal/mcp/github",
}

// The core receives triggers and emits action requests and presentations
// without GitHub types (Q29): no field of a neutral contract, at any depth,
// and no parameter or result of the contract methods is a type of the
// GitHub packages or of a provider.
func TestTheNeutralContractsCarryNoProviderTypes(t *testing.T) {
	for _, contract := range []reflect.Type{
		reflect.TypeFor[integration.Trigger](),
		reflect.TypeFor[integration.ActionRequest](),
		reflect.TypeFor[integration.WorkItemReference](),
		reflect.TypeFor[integration.Presentation](),
	} {
		neutral(t, "integration."+contract.Name(), contract, map[reflect.Type]bool{})
	}
	for _, contract := range []struct {
		owner   reflect.Type
		methods []string
	}{
		// F2e-3a: Evaluate is the neutral non-agent Stage contract (plan
		// section 3.14): the provider evaluates an activation of a Stage it
		// evaluates (definition.Stage.Evaluated), such as github_checks, to
		// an outcome or not yet decided, with its opaque state.
		{reflect.TypeFor[integration.Provider](), []string{"DefinitionProvider", "Act", "Present", "Evaluate", "CollaborationChannel"}},
		{reflect.TypeFor[integration.Core](), []string{"Receive", "Concerns"}},
		{reflect.TypeFor[integration.Permission](), []string{"Resolve"}},
	} {
		for _, name := range contract.methods {
			if _, found := contract.owner.MethodByName(name); !found {
				t.Errorf("integration.%s has no method %s", contract.owner.Name(), name)
			}
		}
		// F2e-3a: every method of a contract, the pinned ones and those
		// the Work Item reads, the checks, and the evidence add, is
		// neutral, with every type it reaches.
		for index := range contract.owner.NumMethod() {
			method := contract.owner.Method(index)
			neutral(t, "integration."+contract.owner.Name()+"."+method.Name, method.Type, map[reflect.Type]bool{})
		}
	}
}

// F2e-3a (orchestrator, from F2e-2 r1 correctness nit 3): a trigger carries
// no label. The core asks its provider to consume an accepted trigger
// through a neutral consumption request, and the provider, which delivered
// the trigger, knows that it was a label and by which name.
func TestATriggerCarriesNoLabel(t *testing.T) {
	trigger := reflect.TypeFor[integration.Trigger]()
	for index := range trigger.NumField() {
		if field := trigger.Field(index); strings.Contains(strings.ToLower(field.Name), "label") {
			t.Errorf("integration.Trigger has the field %s; the provider consumes a trigger it delivered without the core naming its label", field.Name)
		}
	}
}

// F2e-3a: the core's actor policy compares permission levels of the
// trigger's Permission (today's repository-role vocabulary) in the core's
// own order, none, read, triage, write, maintain, admin, as the GitHub
// API's role order did. An unknown level or minimum permits nothing.
//
//	func PermissionAtLeast(level, minimum string) bool
func TestPermissionLevelsAreOrderedByTheCore(t *testing.T) {
	order := []string{"none", "read", "triage", "write", "maintain", "admin"}
	for levelIndex, level := range order {
		for minimumIndex, minimum := range order {
			if got, want := integration.PermissionAtLeast(level, minimum), levelIndex >= minimumIndex; got != want {
				t.Errorf("PermissionAtLeast(%q, %q) = %t, want %t", level, minimum, got, want)
			}
		}
	}
	for _, tc := range []struct{ level, minimum string }{
		{"", "none"}, {"owner", "read"}, {"Admin", "write"}, {"write", ""}, {"write", "owner"}, {"admin", "Write"},
	} {
		if integration.PermissionAtLeast(tc.level, tc.minimum) {
			t.Errorf("PermissionAtLeast(%q, %q) = true, want an unknown level or minimum to permit nothing", tc.level, tc.minimum)
		}
	}
}

// F2e-2 r2 (orchestrator decision 2): the core evaluates whether a trigger
// matches once, inside Receive, and resolves the actor's permission lazily,
// so a provider no longer asks the core whether a trigger matches before it
// delivers it.
func TestTheCoreEvaluatesTheMatchOnlyInReceive(t *testing.T) {
	if _, found := reflect.TypeFor[integration.Core]().MethodByName("Matches"); found {
		t.Error("integration.Core has Matches; the core evaluates the match once, in Receive")
	}
	if field, _ := reflect.TypeFor[integration.Trigger]().FieldByName("Permission"); field.Type != reflect.TypeFor[integration.Permission]() {
		t.Errorf("integration.Trigger.Permission is %v, want the lazy integration.Permission", field.Type)
	}
}

// F2e-3b (orchestrator, from F2e-2 r1 integrity nit 2 and correctness nit
// 3): the Turn preparation is behind the neutral contracts, so the provider
// interface offers the core no interim port of the provider's own types.
func TestTheProviderOffersNoInterimPort(t *testing.T) {
	if _, found := reflect.TypeFor[integration.Provider]().MethodByName("Interim"); found {
		t.Error("integration.Provider has Interim; the core reads nothing from its provider outside the neutral contracts")
	}
	for index := range reflect.TypeFor[integration.Provider]().NumMethod() {
		method := reflect.TypeFor[integration.Provider]().Method(index)
		for in := range method.Type.NumIn() {
			if parameter := method.Type.In(in); parameter.Kind() == reflect.Interface && parameter.NumMethod() == 0 {
				t.Errorf("integration.Provider.%s takes %s, an untyped value", method.Name, parameter)
			}
		}
		for out := range method.Type.NumOut() {
			if result := method.Type.Out(out); result.Kind() == reflect.Interface && result.NumMethod() == 0 {
				t.Errorf("integration.Provider.%s returns %s, an untyped value the core would assert a provider type of", method.Name, result)
			}
		}
	}
}

// F2e-3b (delta review of F2e-3a): the core no longer writes the text that
// names what a checks poll could not read. It passes a typed reason, which
// the provider renders in today's words (the GitHub provider's
// unread_reasons_test.go pins the bytes).
//
//	// Unread is what the core could not read for a poll of an evaluated
//	// Stage; its zero value is a poll that read everything it needed.
//	type Unread int // any kind but string
//	const (
//		UnreadChecks             Unread // the poll's claim ended before the provider read
//		UnreadDefinitionSnapshot Unread // the Attempt's Definition snapshot
//	)
//	// EvaluationRequest.Unread is an Unread.
func TestTheCorePassesATypedUnreadReason(t *testing.T) {
	field, found := reflect.TypeFor[integration.EvaluationRequest]().FieldByName("Unread")
	if !found || field.Type != reflect.TypeFor[integration.Unread]() {
		t.Fatalf("integration.EvaluationRequest.Unread = %v, want an integration.Unread", field.Type)
	}
	if field.Type.Kind() == reflect.String {
		t.Errorf("integration.Unread is a %s, which carries report text; want a typed reason the provider renders", field.Type.Kind())
	}
	var nothing integration.Unread
	reasons := []integration.Unread{integration.UnreadChecks, integration.UnreadDefinitionSnapshot}
	if reasons[0] == nothing || reasons[1] == nothing || reasons[0] == reasons[1] {
		t.Errorf("Unread reasons = %v, want two distinct reasons, neither the zero value of a complete read", reasons)
	}
}

// neutral reports every type reachable from typ, through fields, elements,
// keys, parameters, results, and interface methods, that belongs to a
// forbidden package.
func neutral(t *testing.T, path string, typ reflect.Type, seen map[reflect.Type]bool) {
	t.Helper()
	if seen[typ] {
		return
	}
	seen[typ] = true
	if owner := typ.PkgPath(); owner != "" {
		for _, prefix := range forbidden {
			if owner == prefix || strings.HasPrefix(owner, prefix+"/") {
				t.Errorf("%s is %s of %s, a provider type in a neutral contract", path, typ, owner)
			}
		}
	}
	switch typ.Kind() {
	case reflect.Struct:
		for index := range typ.NumField() {
			field := typ.Field(index)
			neutral(t, path+"."+field.Name, field.Type, seen)
		}
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Chan:
		neutral(t, path+"[]", typ.Elem(), seen)
	case reflect.Map:
		neutral(t, path+"[key]", typ.Key(), seen)
		neutral(t, path+"[]", typ.Elem(), seen)
	case reflect.Func:
		for index := range typ.NumIn() {
			neutral(t, path+"(in)", typ.In(index), seen)
		}
		for index := range typ.NumOut() {
			neutral(t, path+"(out)", typ.Out(index), seen)
		}
	case reflect.Interface:
		for index := range typ.NumMethod() {
			method := typ.Method(index)
			neutral(t, path+"."+method.Name, method.Type, seen)
		}
	}
}
