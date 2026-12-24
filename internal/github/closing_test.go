package github_test

import (
	"testing"

	"github.com/jozala/omnigrex/internal/github"
)

func TestClosesIssueFindsOnlyTheIssue(t *testing.T) {
	for text, want := range map[string]bool{
		"Adds it.\n\nfixes #1":                           true,
		"Closes: #1, #2":                                 true,
		"Resolved Acme/Widgets#1":                        true,
		"close https://github.com/acme/widgets/issues/1": true,
		"Closes #2. Fixes #1.":                           true,
		"Closes #12":                                     false,
		"Closes other/widgets#1":                         false,
		"fix https://github.com/other/widgets/issues/1":  false,
		"Part of #1, which it does not close":            false,
		"Discloses #1":                                   false,
		"Fixes:\t #1":                                    true,
		"Bug fixes\n#1 is the first":                     false,
		"Fixes:\r\n\r\n#1":                               false,
	} {
		if found := github.ClosesIssue(text, "acme", "widgets", 1); found != want {
			t.Errorf("ClosesIssue(%q) = %t, want %t", text, found, want)
		}
	}
}

func TestWithoutClosingLineKeepsTheRest(t *testing.T) {
	for body, want := range map[string]string{
		"Adds it.\n\nWork Item: W-1\n\nCloses #1\n\n<!-- marker -->":             "Adds it.\n\nWork Item: W-1\n\n<!-- marker -->",
		"Adds it.\r\n\r\nWork Item: W-1\r\n\r\nCloses #1\r\n\r\n<!-- marker -->": "Adds it.\r\n\r\nWork Item: W-1\r\n\r\n<!-- marker -->",
		"Work Item: W-1\n\nCloses #1":                                            "Work Item: W-1\n\n",
		"Closes #12\n\nIt also Closes #1\n\n closes #1":                          "Closes #12\n\nIt also Closes #1\n\n closes #1",
		"": "",
	} {
		if got := github.WithoutClosingLine(body, 1); got != want {
			t.Errorf("WithoutClosingLine(%q) = %q, want %q", body, got, want)
		}
	}
}
