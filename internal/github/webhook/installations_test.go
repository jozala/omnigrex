package webhook_test

import (
	"testing"

	"github.com/jozala/omnigrex/internal/github/webhook"
)

// The events of the App's installations name no single repository (UI-Q4). One
// that changes on which repositories the App is installed tells that alone, and
// any other changes nothing.
func TestNormalizeTheEventsOfTheInstallations(t *testing.T) {
	for event, changes := range map[string]map[string]bool{
		"installation":              {"created": true, "deleted": true, "suspend": true, "unsuspend": true, "new_permissions_accepted": false},
		"installation_repositories": {"added": true, "removed": true},
		"installation_target":       {"renamed": false},
	} {
		for action, changed := range changes {
			result, err := webhook.Normalize(webhook.Delivery{
				DeliveryID: validDeliveryID(), EventName: event, Action: action,
				Payload: []byte(`{"action":"` + action + `","installation":{"id":88},"sender":{"id":77,"login":"alice"}}`),
			})
			switch {
			case err != nil:
				t.Errorf("Normalize(%s.%s) error = %v", event, action, err)
			case !changed && result.Outcome != webhook.NormalizationIgnored:
				t.Errorf("Normalize(%s.%s) = %+v, want it ignored", event, action, result)
			case changed && (result.Outcome != webhook.NormalizationSupported || result.Event == nil || !result.Event.InstallationsChanged):
				t.Errorf("Normalize(%s.%s) = %+v, want a change of the installations", event, action, result)
			}
		}
	}
}
