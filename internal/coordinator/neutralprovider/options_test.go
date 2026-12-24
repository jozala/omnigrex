package neutralprovider_test

import (
	"context"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
)

// The fake provider's action kind fake_deliver has a member of its own, the
// channel, and the Workflow delivery runs it.
func init() {
	definition.RegisterActionKind(definition.ActionKind{
		Name:  "fake_deliver",
		Value: func() map[string]any { return map[string]any{"type": "string", "minLength": 1} },
		Context: &definition.ContextForm{
			Description: "Delivers a text.", Object: "What is delivered, and where.",
			Members: map[string]func() map[string]any{"channel": func() map[string]any { return map[string]any{"type": "string"} }},
		},
	})
	files[".omnigrex/workflows/delivery.yaml"] = `version: 1
stages:
  development:
    profile: developer
    instructions: Do the work the subject asks for.
    triggers:
      - omnigrex_event: workflow.started
    on_start:
      - fake_deliver: {text: Hello., channel: production}
    outcomes:
      finished:
        kind: done
        ends_attempt: true
`
}

// An action of a provider's kind reaches the provider with the kind's own
// members, which mean nothing to the core (decision 0096).
func TestAProviderGetsTheOptionsOfItsAction(t *testing.T) {
	ctx := context.Background()
	provider := &fakeProvider{}
	core, err := compose(provider, repositorymemory.New(), &platform{})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.Receive(ctx, integration.Trigger{
		Delivery: "delivery-1", Kind: integration.TriggerBinding, Value: "delivery", Permission: level("write"),
		WorkItem: integration.WorkItemReference{Repository: home, Issue: thread},
	}); err != nil {
		t.Fatal(err)
	}
	for processed := true; processed; {
		if processed, err = core.ProcessEffects(ctx); err != nil {
			t.Fatal(err)
		}
	}
	provider.mutex.Lock()
	defer provider.mutex.Unlock()
	for _, request := range provider.acted {
		if request.Kind == "fake_deliver" {
			if request.Value != "Hello." || request.Options != `{"channel":"production"}` {
				t.Errorf("Act() got the text %q with the options %q, want both of the Definition", request.Value, request.Options)
			}
			return
		}
	}
	t.Errorf("Act() got %+v, want the action fake_deliver", provider.acted)
}
