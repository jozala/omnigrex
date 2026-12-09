package webhook_test

// Phase-two slice V5 review fix round 1: a label in or beside the binding
// namespace that binds nothing is a supported labeled event without a
// Workflow binding (G7), as every label added to an Issue is since V5; and
// a trigger command line tolerates more than one space after /omnigrex
// (D11).

import (
	"testing"

	"github.com/jozala/omnigrex/internal/github/webhook"
)

func TestNormalizeLabelsBesideTheBindingNamespaceCarryNoBinding(t *testing.T) {
	for name, label := range map[string]string{
		"prefix without the separator": "omnigrex:workflow",
		"another namespace":            "workflow:x",
	} {
		result, err := webhook.Normalize(bindingDelivery(bindingRepository + `,"sender":{"id":77,"login":"alice"},"issue":{"id":456,"number":12},"label":{"name":"` + label + `"}`))
		if err != nil || result.Outcome != webhook.NormalizationSupported || result.Event == nil {
			t.Fatalf("%s: Normalize(%s) = %#v, %v, want a supported labeled event", name, label, result, err)
		}
		if result.Event.WorkflowBinding != nil {
			t.Errorf("%s: Normalize(%s) workflow binding = %#v, want none", name, label, result.Event.WorkflowBinding)
		}
		if result.Event.Label != label {
			t.Errorf("%s: Normalize(%s) label = %q, want the added label", name, label, result.Event.Label)
		}
	}
}

func TestATriggerCommandToleratesExtraSpacesAfterTheCommandWord(t *testing.T) {
	for _, body := range []string{"/omnigrex  notes", "/omnigrex   notes\nWith context.", "  /omnigrex  notes  "} {
		if name, found := webhook.TriggerCommand(body); !found || name != "notes" {
			t.Errorf("TriggerCommand(%q) = (%q, %t), want notes", body, name, found)
		}
		if _, recognized := webhook.ParseCollaborationCommand("issue_comment", "created", body); recognized {
			t.Errorf("ParseCollaborationCommand(%q) recognized a collaboration command, want the trigger command notes", body)
		}
	}
	for _, body := range []string{"/omnigrex notes now", "/omnigrexnotes", "/omnigrex  steer"} {
		if name, found := webhook.TriggerCommand(body); found {
			t.Errorf("TriggerCommand(%q) = %q, want no trigger command", body, name)
		}
	}
}
