package webhook_test

// Workflow binding labels go through platform normalization (phase-two V1,
// review fix C1, C6): one parser for every coordinator, which V5 extends with
// further triggers.
//
// Expected API of package webhook:
//
//	// WorkflowBindingLabelPrefix starts the binding label
//	// omnigrex:workflow:<name> that binds an Issue's Work Item to the
//	// repository-owned Workflow <name> (Q9).
//	const WorkflowBindingLabelPrefix = "omnigrex:workflow:"
//
//	// WorkflowBinding is the Workflow that a binding label names, verbatim;
//	// the coordinator validates the name.
//	type WorkflowBinding struct {
//		Workflow string `json:"workflow"`
//	}
//
//	// NormalizedEvent gains the binding of an issues.labeled delivery of a
//	// binding label; it is nil for every other event.
//	WorkflowBinding *WorkflowBinding `json:"workflow_binding,omitempty"`
//
// A binding label added to an Issue normalizes to a supported event with
// the sender, repository, Issue, label, and binding; it is never ignored. A
// binding delivery without its sender, repository, or Issue identity is
// ErrMalformedPayload, which the Processor records as a permanent failure
// (C6). A binding label on a Pull Request binds nothing in V1 and is
// ignored. The legacy omnigrex:run and omnigrex:plan events keep their
// normalization and carry no binding.

import (
	"errors"
	"testing"

	"github.com/jozala/omnigrex/internal/github/webhook"
)

const bindingRepository = `"repository":{"id":9123,"name":"widgets","owner":{"login":"acme"}}`

func bindingDelivery(fields string) webhook.Delivery {
	return webhook.Delivery{
		DeliveryID: validDeliveryID(), EventName: "issues", Action: "labeled",
		Payload: []byte(`{"action":"labeled",` + fields + `}`),
	}
}

func TestNormalizeIssuesLabeledWorkflowBinding(t *testing.T) {
	for label, workflow := range map[string]string{
		"omnigrex:workflow:x":           "x",
		"omnigrex:workflow:code-review": "code-review",
		// The name is carried verbatim: the coordinator validates it and
		// reports a label that names no valid Workflow.
		"omnigrex:workflow:Not A Name": "Not A Name",
	} {
		t.Run(label, func(t *testing.T) {
			result, err := webhook.Normalize(bindingDelivery(bindingRepository + `,
				"installation":{"id":88},
				"sender":{"id":77,"login":"alice"},
				"issue":{"id":456,"number":12},
				"label":{"name":"` + label + `"}`))
			if err != nil {
				t.Fatalf("Normalize() error = %v", err)
			}
			if result.Outcome != webhook.NormalizationSupported || result.Event == nil {
				t.Fatalf("Normalize() = %#v, want a supported binding event", result)
			}
			event := result.Event
			if event.DeliveryID != validDeliveryID() || event.EventName != "issues" || event.Action != "labeled" {
				t.Errorf("event identity = (%q, %q, %q), want the delivery's", event.DeliveryID, event.EventName, event.Action)
			}
			if event.Repository != (webhook.Repository{ID: 9123, Owner: "acme", Name: "widgets"}) {
				t.Errorf("repository = %#v", event.Repository)
			}
			if event.Sender == nil || *event.Sender != (webhook.Actor{ID: 77, Login: "alice"}) {
				t.Errorf("sender = %#v, want alice", event.Sender)
			}
			if event.Issue == nil || *event.Issue != (webhook.Issue{ID: 456, Number: 12}) {
				t.Errorf("issue = %#v, want (456, 12)", event.Issue)
			}
			if event.Label != label {
				t.Errorf("label = %q, want %q", event.Label, label)
			}
			if event.WorkflowBinding == nil || event.WorkflowBinding.Workflow != workflow {
				t.Errorf("workflow binding = %#v, want Workflow %q", event.WorkflowBinding, workflow)
			}
			if event.PullRequest != nil || event.Review != nil {
				t.Errorf("unrelated members set: %#v", event)
			}
		})
	}
}

func TestNormalizeLegacyLabelsCarryNoWorkflowBinding(t *testing.T) {
	for _, label := range []string{"omnigrex:run", "omnigrex:plan"} {
		result, err := webhook.Normalize(bindingDelivery(bindingRepository + `,"sender":{"id":77,"login":"alice"},"issue":{"id":456,"number":12},"label":{"name":"` + label + `"}`))
		if err != nil || result.Outcome != webhook.NormalizationSupported || result.Event == nil {
			t.Fatalf("Normalize(%s) = %#v, %v, want the supported legacy event", label, result, err)
		}
		if result.Event.WorkflowBinding != nil {
			t.Errorf("Normalize(%s) workflow binding = %#v, want none", label, result.Event.WorkflowBinding)
		}
	}
}

func TestNormalizeIgnoresLabelsThatBindNothing(t *testing.T) {
	const pullRequest = `"pull_request":{"id":654,"number":21,"base":{"ref":"main","sha":"base123"},"head":{"ref":"feature","sha":"head456"}}`
	for name, delivery := range map[string]webhook.Delivery{
		"binding label on a Pull Request": {
			DeliveryID: validDeliveryID(), EventName: "pull_request", Action: "labeled",
			Payload: []byte(`{"action":"labeled",` + bindingRepository + `,"sender":{"id":77,"login":"alice"},"label":{"name":"omnigrex:workflow:x"},` + pullRequest + `}`),
		},
	} {
		result, err := webhook.Normalize(delivery)
		if err != nil {
			t.Errorf("%s: Normalize() error = %v", name, err)
			continue
		}
		if result.Outcome != webhook.NormalizationIgnored || result.Event != nil {
			t.Errorf("%s: Normalize() = %#v, want ignored", name, result)
		}
	}
	// V12: a removed Issue label may be an indicator, which Omnigrex restores
	// (plan section 3.11), so its removal is passed on, but it binds nothing.
	removed, err := webhook.Normalize(webhook.Delivery{
		DeliveryID: validDeliveryID(), EventName: "issues", Action: "unlabeled",
		Payload: []byte(`{"action":"unlabeled",` + bindingRepository + `,"sender":{"id":77,"login":"alice"},"issue":{"id":456,"number":12},"label":{"name":"omnigrex:workflow:x"}}`),
	})
	if err != nil || removed.Outcome != webhook.NormalizationSupported || removed.Event == nil || removed.Event.WorkflowBinding != nil {
		t.Errorf("binding label removed: Normalize() = %#v, %v, want a supported removal without a binding", removed, err)
	}
}

// A binding delivery that lacks an identity the coordinator needs cannot be
// fixed by retrying it: it is malformed, and the Processor fails it
// permanently.
func TestNormalizeRejectsIncompleteWorkflowBindings(t *testing.T) {
	const label = `"label":{"name":"omnigrex:workflow:x"}`
	for name, fields := range map[string]string{
		"no sender":          bindingRepository + `,"issue":{"id":456,"number":12},` + label,
		"sender without ID":  bindingRepository + `,"sender":{"id":0,"login":"alice"},"issue":{"id":456,"number":12},` + label,
		"no Issue":           bindingRepository + `,"sender":{"id":77,"login":"alice"},` + label,
		"Issue without ID":   bindingRepository + `,"sender":{"id":77,"login":"alice"},"issue":{"id":0,"number":12},` + label,
		"no repository":      `"sender":{"id":77,"login":"alice"},"issue":{"id":456,"number":12},` + label,
		"repository no name": `"repository":{"id":9123,"owner":{"login":"acme"}},"sender":{"id":77,"login":"alice"},"issue":{"id":456,"number":12},` + label,
	} {
		result, err := webhook.Normalize(bindingDelivery(fields))
		if !errors.Is(err, webhook.ErrMalformedPayload) {
			t.Errorf("%s: Normalize() = %#v, %v, want ErrMalformedPayload", name, result, err)
		}
		if result.Event != nil {
			t.Errorf("%s: event = %#v, want none", name, result.Event)
		}
	}
}

func TestWorkflowBindingLabelPrefix(t *testing.T) {
	if webhook.WorkflowBindingLabelPrefix != "omnigrex:workflow:" {
		t.Errorf("WorkflowBindingLabelPrefix = %q", webhook.WorkflowBindingLabelPrefix)
	}
}

// V12 fix round 1: GitHub may deliver issues.unlabeled without a label,
// when a repository label is deleted. Such a removal restores nothing, so it
// is ignored at no cost, not failed.
func TestNormalizeIgnoresARemovalWithoutItsLabel(t *testing.T) {
	for name, label := range map[string]string{
		"no label":         "",
		"label of no name": `,"label":{"name":" "}`,
	} {
		result, err := webhook.Normalize(webhook.Delivery{
			DeliveryID: validDeliveryID(), EventName: "issues", Action: "unlabeled",
			Payload: []byte(`{"action":"unlabeled",` + bindingRepository + `,"sender":{"id":77,"login":"alice"},"issue":{"id":456,"number":12}` + label + `}`),
		})
		if err != nil || result.Outcome != webhook.NormalizationIgnored || result.Event != nil {
			t.Errorf("%s: Normalize() = %#v, %v, want ignored", name, result, err)
		}
	}
}
