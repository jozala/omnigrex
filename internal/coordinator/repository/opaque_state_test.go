package repository_test

// Phase-two slice F2e-3a (approved F2e-3 split, decisions 2 and 3; plan
// section 3.13: coordinator tables are provider-neutral): what a provider
// records for a non-agent Stage's evaluation and for the evidence of an
// activation is the provider's opaque state. The core keeps only what its
// own poll job and lifecycle need.
//
//   - ChecksEvaluation keeps the evaluated head, the start, the absolute
//     deadline, the next poll, and the poll's claim; the base and test merge
//     commits and the frozen required checks, GitHub's, become State, the
//     provider's opaque evaluation state.
//   - M7 S10 (M7-Q66): ChecksEvaluation also keeps ProviderHead, which
//     marks an evaluation of a head that its provider reads once the
//     activation has started, such as the default branch's, instead of the
//     Change Proposal head of its trigger: the core's own invariant that an
//     evaluation has a head needs it, and it names no provider's data.
//   - Activation records no GitHub review or Pull Request ID: the review
//     watermark becomes EvidenceState, the provider's opaque evidence state
//     recorded with the activation's Turn grant.

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

func TestAChecksEvaluationKeepsOnlyTheCoresFieldsAndTheProvidersState(t *testing.T) {
	want := map[string]reflect.Type{
		"Head":         reflect.TypeFor[string](),
		"Started":      reflect.TypeFor[time.Time](),
		"Deadline":     reflect.TypeFor[time.Time](),
		"NextPoll":     reflect.TypeFor[time.Time](),
		"ClaimedUntil": reflect.TypeFor[time.Time](),
		"State":        reflect.TypeFor[json.RawMessage](),
		"ProviderHead": reflect.TypeFor[bool](),
	}
	evaluation := reflect.TypeFor[repository.ChecksEvaluation]()
	var names []string
	for index := range evaluation.NumField() {
		field := evaluation.Field(index)
		names = append(names, field.Name)
		if wanted, found := want[field.Name]; !found {
			t.Errorf("repository.ChecksEvaluation has the field %s %s, which is no field of the core's poll job; the provider keeps it in State", field.Name, field.Type)
		} else if field.Type != wanted {
			t.Errorf("repository.ChecksEvaluation.%s is %s, want %s", field.Name, field.Type, wanted)
		}
	}
	for name := range want {
		if !slices.Contains(names, name) {
			t.Errorf("repository.ChecksEvaluation has no field %s", name)
		}
	}
}

func TestAnActivationRecordsTheProvidersEvidenceStateAndNoReviewIDs(t *testing.T) {
	activation := reflect.TypeFor[repository.Activation]()
	for _, name := range []string{"ReviewWatermark", "ReviewWatermarkProposal"} {
		if field, found := activation.FieldByName(name); found {
			t.Errorf("repository.Activation has the field %s %s, a GitHub ID; the provider keeps it in EvidenceState", name, field.Type)
		}
	}
	field, found := activation.FieldByName("EvidenceState")
	if !found || field.Type != reflect.TypeFor[json.RawMessage]() {
		t.Errorf("repository.Activation.EvidenceState = %v (found %t), want the provider's opaque json.RawMessage", field.Type, found)
	}
}
