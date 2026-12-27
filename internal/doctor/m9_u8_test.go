package doctor

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/config"
)

// The settings that decide whether people can use Omnigrex.
const (
	uiListener    = "OMNIGREX_UI_ADDR"
	uiAddress     = "OMNIGREX_UI_URL"
	uiSingleUser  = "OMNIGREX_UI_SINGLE_USER"
	uiUserHeader  = "OMNIGREX_UI_USER_HEADER"
	collaboration = "OMNIGREX_GITHUB_COLLABORATION"
)

// doctor-reports-what-the-ui-lacks (UI-Q13, Q19, Q20, Q43): doctor always passes, and
// says what is missing for people to use Omnigrex, by the setting that the operator
// has to look at.
//
//   - The UI is on without the address at which people open it. When nobody is
//     named as the single user, the same notice says how Omnigrex knows a person:
//     by the header that the authentication proxy sets, or by a single user.
//   - The UI and GitHub collaboration are both off, so nobody can use Omnigrex.
//   - It says nothing when nothing is missing, as in the default deployment, whose
//     UI is off while people work on GitHub. Whether a proxy sets the headers is
//     nothing that doctor can see, so that is no reason for a notice alone.
func TestDoctorReportsWhatTheUILacks(t *testing.T) {
	t.Parallel()
	const listener, address = "omnigrex-ui:8082", "https://omnigrex.example"
	for name, scenario := range map[string]struct {
		environment map[string]string
		// named and unnamed are what the notice names and what it does not. With
		// nothing to name there is no notice.
		named, unnamed []string
	}{
		"the default deployment":               {environment: nil},
		"the UI is off and GitHub is on":       {environment: map[string]string{collaboration: "on"}},
		"behind a proxy with its address":      {environment: map[string]string{uiListener: listener, uiAddress: address}},
		"of a single user with its address":    {environment: map[string]string{uiListener: listener, uiAddress: address, uiSingleUser: "Ann"}},
		"without GitHub, behind a proxy":       {environment: map[string]string{uiListener: listener, uiAddress: address, collaboration: "off"}},
		"the listener alone":                   {environment: map[string]string{uiListener: listener}, named: []string{uiAddress, "Remote-User", uiSingleUser}},
		"the listener with a header":           {environment: map[string]string{uiListener: listener, uiUserHeader: "X-Person"}, named: []string{uiAddress, "X-Person", uiSingleUser}, unnamed: []string{"Remote-User"}},
		"of a single user without its address": {environment: map[string]string{uiListener: listener, uiSingleUser: "Ann"}, named: []string{uiAddress}, unnamed: []string{"Remote-User", "Ann"}},
		"neither the UI nor GitHub":            {environment: map[string]string{collaboration: "off"}, named: []string{uiListener, collaboration}, unnamed: []string{"Remote-User"}},
		"neither of them, but an address":      {environment: map[string]string{collaboration: "off", uiAddress: address}, named: []string{uiListener, collaboration}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			environment := map[string]string{
				"OMNIGREX_PI_IMAGE":                          "ghcr.io/example/pi@sha256:" + strings.Repeat("a", 64),
				"OMNIGREX_PI_PLATFORM":                       "linux/amd64",
				"OMNIGREX_GITHUB_DEVELOPER_APP_ID":           "101",
				"OMNIGREX_GITHUB_REVIEWER_APP_ID":            "202",
				"OMNIGREX_GITHUB_DEVELOPER_PRIVATE_KEY_FILE": "/secrets/developer.pem",
				"OMNIGREX_GITHUB_REVIEWER_PRIVATE_KEY_FILE":  "/secrets/reviewer.pem",
				"OMNIGREX_GITHUB_WEBHOOK_SECRET_FILE":        "/secrets/webhook",
				"OMNIGREX_PROVIDER_CREDENTIALS_FILE":         "/secrets/provider.json",
			}
			maps.Copy(environment, scenario.environment)
			settings, err := config.Load(func(key string) string { return environment[key] })
			if err != nil {
				t.Fatalf("load the settings: %v", err)
			}

			err = (&productionState{settings: settings}).checkUI(context.Background())
			var notice Notice
			if err != nil && !errors.As(err, &notice) {
				t.Fatalf("the ui check failed, want it to pass: doctor reports and enforces nothing: %v", err)
			}
			if len(scenario.named) == 0 && notice != "" {
				t.Errorf("notice = %q, want none: nothing is missing", notice)
			}
			for _, word := range scenario.named {
				if !strings.Contains(string(notice), word) {
					t.Errorf("notice = %q, want it to name %s", notice, word)
				}
			}
			for _, word := range scenario.unnamed {
				if strings.Contains(string(notice), word) {
					t.Errorf("notice = %q, want it not to name %s", notice, word)
				}
			}
		})
	}
}
