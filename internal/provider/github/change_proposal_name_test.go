package github_test

import (
	"encoding/json"
	"testing"

	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

// The overview links a Change Proposal by the reference that Omnigrex stored,
// without a read (M9 slice U1). One that was stored before it held the address,
// or that holds something else than a web address, has no link.
func TestNameChangeProposal(t *testing.T) {
	for name, tc := range map[string]struct{ reference, name, url string }{
		"with its address":   {`{"integration":"github","pull_request_id":70,"number":7,"url":"https://github.example/acme/widgets/pull/7"}`, "Pull Request #7", "https://github.example/acme/widgets/pull/7"},
		"without one":        {`{"integration":"github","pull_request_id":70,"number":7}`, "", ""},
		"with a script":      {`{"integration":"github","pull_request_id":70,"number":7,"url":"javascript:alert(1)"}`, "", ""},
		"of no Pull Request": {`"unreadable"`, "", ""},
	} {
		if gotName, gotURL := new(githubprovider.Integration).NameChangeProposal(json.RawMessage(tc.reference)); gotName != tc.name || gotURL != tc.url {
			t.Errorf("a reference %s is named (%q, %q), want (%q, %q)", name, gotName, gotURL, tc.name, tc.url)
		}
	}
}
