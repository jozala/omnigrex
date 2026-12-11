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
//	// revision, and the actor's permission level ("read" to "admin"), with
//	// the provider's own events already filtered out (Q16).
//	type Trigger struct {
//		Delivery, Kind, Value, Revision, Permission string
//		// ... the Work Item reference and inputs, as the implementation
//		// needs them, all neutral.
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
//	}

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
)

// The method set the contracts pin; an implementation may add methods.
var (
	_ func(integration.Provider) definition.Provider                               = integration.Provider.DefinitionProvider
	_ func(integration.Provider, context.Context, integration.ActionRequest) error = integration.Provider.Act
	_ func(integration.Provider, context.Context, integration.Presentation) error  = integration.Provider.Present
	_ func(integration.Core, context.Context, integration.Trigger) error           = integration.Core.Receive
)

// The fields the contracts pin; an implementation may add neutral fields.
var (
	_ = integration.Trigger{Delivery: "", Kind: "", Value: "", Revision: "", Permission: ""}
	_ = integration.ActionRequest{Key: "", WorkItem: integration.WorkItemReference{ID: "", Subject: json.RawMessage(nil)}, Kind: "", Value: ""}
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
		{reflect.TypeFor[integration.Provider](), []string{"DefinitionProvider", "Act", "Present"}},
		{reflect.TypeFor[integration.Core](), []string{"Receive"}},
	} {
		for _, name := range contract.methods {
			method, found := contract.owner.MethodByName(name)
			if !found {
				t.Errorf("integration.%s has no method %s", contract.owner.Name(), name)
				continue
			}
			neutral(t, "integration."+contract.owner.Name()+"."+name, method.Type, map[reflect.Type]bool{})
		}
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
