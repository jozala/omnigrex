package coordinator_test

// Phase-two slice F2e-3b (orchestrator decision 2 of the F2e split): a
// Turn's intent names the Change Proposal only by its provider's opaque
// reference, never by a provider's Pull Request fields, and the Work Item by
// the core's own number, repository, and Linked Issue (M8 slice S1). The
// provider renders the Issue and repository text of the prompt as input
// content, and tests read the reference through the provider's decode helper
// (githubprovider.DecodePullRequest).
//
// Expected API, written before it exists:
//
//	type Turn struct {
//		...
//		// Number, Repository, and Issue name the Work Item, its
//		// repository, and its Linked Issue.
//		Number     int64                     `json:"number"`
//		Repository repository.CodeRepository `json:"repository"`
//		Issue      repository.LinkedIssue    `json:"issue"`
//		...
//	}
//
//	// TurnChangeProposal is the Change Proposal a Turn works on: the
//	// provider's opaque reference of it, the association's or, for one the
//	// Turn adopted, the reference of the read that adopted it, with the
//	// refs it carries (decision D2, V5 r4 K1), and the verified head the
//	// Turn checks out and reviews.
//	type TurnChangeProposal struct {
//		Reference json.RawMessage `json:"reference"`
//		Head      string          `json:"head"`
//	}
//
// Every exported type and method of the core's root package is neutral: no
// field, parameter, or result reaches a type of a GitHub package or of a
// provider (the dependency test enforces the imports;
// this enforces the exported surface, such as RecoveredTurn.Publication,
// which becomes the provider's opaque publication evidence).

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

func TestTheTurnIntentNamesItsWorkItemAndAnOpaqueChangeProposal(t *testing.T) {
	turn := reflect.TypeFor[coordinator.Turn]()
	for name, want := range map[string]struct {
		typ reflect.Type
		tag string
	}{
		"Number":     {reflect.TypeFor[int64](), "number"},
		"Repository": {reflect.TypeFor[repository.CodeRepository](), "repository"},
		"Issue":      {reflect.TypeFor[repository.LinkedIssue](), "issue"},
	} {
		if field, found := turn.FieldByName(name); !found || field.Type != want.typ || field.Tag.Get("json") != want.tag {
			t.Errorf("coordinator.Turn.%s = %v, want %s under %q", name, field, want.typ, want.tag)
		}
	}
	proposal := reflect.TypeFor[coordinator.TurnChangeProposal]()
	want := map[string]struct {
		typ reflect.Type
		tag string
	}{
		"Reference": {reflect.TypeFor[json.RawMessage](), "reference"},
		"Head":      {reflect.TypeFor[string](), "head"},
	}
	if proposal.NumField() != len(want) {
		t.Errorf("coordinator.TurnChangeProposal has %d fields, want only Reference and Head", proposal.NumField())
	}
	for index := range proposal.NumField() {
		field := proposal.Field(index)
		expected, pinned := want[field.Name]
		if !pinned || field.Type != expected.typ || field.Tag.Get("json") != expected.tag {
			t.Errorf("coordinator.TurnChangeProposal.%s %v `%s`, want only Reference json.RawMessage `reference` and Head string `head`", field.Name, field.Type, field.Tag)
		}
	}
}

// forbiddenFamilies are the packages no exported type of the core reaches.
var forbiddenFamilies = []string{module + "internal/github", module + "internal/mcp/github", module + "internal/provider"}

func TestTheCoresExportedSurfaceIsNeutral(t *testing.T) {
	for _, exported := range []reflect.Type{
		reflect.TypeFor[coordinator.Turn](),
		reflect.TypeFor[coordinator.TurnChangeProposal](),
		reflect.TypeFor[coordinator.TurnEvent](),
		reflect.TypeFor[coordinator.TurnAnswer](),
		reflect.TypeFor[coordinator.TurnHandoff](),
		reflect.TypeFor[coordinator.RecoveredTurn](),
		reflect.TypeFor[coordinator.ClaimedTurn](),
		reflect.TypeFor[coordinator.Config](),
		reflect.TypeFor[coordinator.ParticipantSession](),
		reflect.TypeFor[*coordinator.Coordinator](),
	} {
		neutralType(t, exported.String(), exported, map[reflect.Type]bool{})
	}
}

// neutralType reports every type reachable from typ, through exported
// fields, elements, keys, parameters, results, and exported methods, that
// belongs to a forbidden package.
func neutralType(t *testing.T, path string, typ reflect.Type, seen map[reflect.Type]bool) {
	t.Helper()
	if seen[typ] {
		return
	}
	seen[typ] = true
	if owner := typ.PkgPath(); owner != "" {
		for _, family := range forbiddenFamilies {
			if inFamily(owner, family) {
				t.Errorf("%s is %s of %s, a provider type on the core's exported surface", path, typ, owner)
			}
		}
	}
	for index := range typ.NumMethod() {
		method := typ.Method(index)
		neutralType(t, path+"."+method.Name, method.Type, seen)
	}
	switch typ.Kind() {
	case reflect.Struct:
		for index := range typ.NumField() {
			if field := typ.Field(index); field.IsExported() {
				neutralType(t, path+"."+field.Name, field.Type, seen)
			}
		}
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Chan:
		neutralType(t, path+"[]", typ.Elem(), seen)
	case reflect.Map:
		neutralType(t, path+"[key]", typ.Key(), seen)
		neutralType(t, path+"[]", typ.Elem(), seen)
	case reflect.Func:
		for index := range typ.NumIn() {
			neutralType(t, path+"(in)", typ.In(index), seen)
		}
		for index := range typ.NumOut() {
			neutralType(t, path+"(out)", typ.Out(index), seen)
		}
	}
}
