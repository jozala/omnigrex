package integration_test

// Phase-two slice V12 (plan sections 3.11 and 3.14, Q31, Q32; decision 3 of
// the F2e split): the core presents states through the indicators that an
// Attempt's own Definition snapshot declares, of kinds the providers
// register, so neither the presentation contract nor the Attempt the core
// stores carries a label. Until V12 an Attempt recorded the COMPLETED and
// Human Handoff labels of the repository's GitHub settings, and the
// presentation passed them to the provider (CompletedLabel, HandoffLabel).

import (
	"reflect"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// labelFields returns the struct fields reachable from typ, at any depth,
// whose name names a label, as owner.field paths.
func labelFields(typ reflect.Type, owner string, seen map[reflect.Type]bool) []string {
	for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Array || typ.Kind() == reflect.Map {
		typ = typ.Elem()
	}
	if typ.Kind() != reflect.Struct || seen[typ] {
		return nil
	}
	seen[typ] = true
	var found []string
	for index := range typ.NumField() {
		field := typ.Field(index)
		if strings.Contains(strings.ToLower(field.Name), "label") {
			found = append(found, owner+"."+field.Name)
		}
		if field.Type.PkgPath() == "github.com/jozala/omnigrex/internal/coordinator/definition" {
			// A Definition is the snapshot's, and its indicators are the
			// providers' kinds; its unexported model is not the contract.
			continue
		}
		found = append(found, labelFields(field.Type, owner+"."+field.Name, seen)...)
	}
	return found
}

func TestThePresentationContractCarriesNoLabel(t *testing.T) {
	if fields := labelFields(reflect.TypeFor[integration.Presentation](), "integration.Presentation", map[reflect.Type]bool{}); len(fields) != 0 {
		t.Errorf("the presentation contract carries the label fields %q; V12 presents the Definition's indicators instead", fields)
	}
}

func TestAnAttemptRecordsNoPresentationLabels(t *testing.T) {
	if fields := labelFields(reflect.TypeFor[repository.Attempt](), "repository.Attempt", map[reflect.Type]bool{}); len(fields) != 0 {
		t.Errorf("an Attempt records the label fields %q; it presents its own Definition snapshot's indicators (V12, Q8)", fields)
	}
}

func TestTheDefinitionProviderDeclaresNoPresentationLabels(t *testing.T) {
	provider := reflect.TypeFor[definition.Provider]()
	for index := range provider.NumField() {
		if name := provider.Field(index).Name; strings.Contains(strings.ToLower(name), "label") {
			t.Errorf("definition.Provider has the field %s; V12 replaces the presentation labels with the Definition's indicators", name)
		}
	}
}
