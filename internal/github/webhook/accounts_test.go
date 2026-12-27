package webhook_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
)

// Only the deliveries of the allowed accounts reach the inbox. GitHub gets the
// same answer for the others.
func TestAccountInboxStoresTheDeliveriesOfItsAccounts(t *testing.T) {
	const secret = "webhook-secret"
	for _, test := range []struct {
		name, event, body string
		accounts          githubapi.Accounts
		stored            int
	}{
		{"allowed owner", "issues", `{"action":"labeled","repository":{"id":1,"name":"app","owner":{"login":"Acme"}},"issue":{"id":2,"number":3}}`, githubapi.Accounts{"zebra", "acme"}, 1},
		{"other owner", "issues", `{"action":"labeled","repository":{"id":1,"name":"app","owner":{"login":"stranger"}},"issue":{"id":2,"number":3}}`, githubapi.Accounts{"acme"}, 0},
		{"other owner of an event without a consumer", "check_run", `{"action":"completed","repository":{"owner":{"login":"stranger"}}}`, githubapi.Accounts{"acme"}, 0},
		{"allowed installation", "installation", `{"action":"created","installation":{"id":1,"account":{"login":"acme"}}}`, githubapi.Accounts{"acme"}, 1},
		{"other installation", "installation", `{"action":"created","installation":{"id":1,"account":{"login":"stranger"}}}`, githubapi.Accounts{"acme"}, 0},
		{"other installation that changes", "installation_repositories", `{"action":"added","installation":{"id":1,"account":{"login":"stranger"}},"repositories_added":[{"id":2,"full_name":"stranger/app"}]}`, githubapi.Accounts{"acme"}, 0},
		{"other account that is renamed", "installation_target", `{"action":"renamed","account":{"login":"stranger"},"installation":{"id":1},"changes":{"login":{"from":"somebody"}}}`, githubapi.Accounts{"acme"}, 0},
		{"no account", "ping", `{"zen":"Keep it logically awesome."}`, githubapi.Accounts{"acme"}, 1},
		{"every account", "installation", `{"action":"created","installation":{"id":1,"account":{"login":"stranger"}}}`, nil, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			inbox := &recordingInbox{inserted: true}
			handler, err := webhook.NewHandler([]byte(secret), webhook.AccountInbox{Inbox: inbox, Accounts: test.accounts}, nil)
			if err != nil {
				t.Fatal(err)
			}
			request := signedRequest([]byte(test.body), secret)
			request.Header.Set("X-GitHub-Delivery", "123e4567-e89b-12d3-a456-426614174000")
			request.Header.Set("X-GitHub-Event", test.event)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusAccepted || inbox.calls != test.stored {
				t.Errorf("status %d with %d stored deliveries, want %d with %d", response.Code, inbox.calls, http.StatusAccepted, test.stored)
			}
		})
	}
}
