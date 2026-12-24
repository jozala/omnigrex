package github_test

import (
	"testing"

	"github.com/jozala/omnigrex/internal/github"
)

func TestClosingReferenceToFindsOnlyTheIssue(t *testing.T) {
	for text, want := range map[string]string{
		"Adds it.\n\nfixes #1":                           "fixes #1",
		"Closes: #1, #2":                                 "Closes: #1",
		"Resolved Acme/Widgets#1":                        "Resolved Acme/Widgets#1",
		"close https://github.com/acme/widgets/issues/1": "close https://github.com/acme/widgets/issues/1",
		"Closes #2. Fixes #1.":                           "Fixes #1",
		"Closes #12":                                     "",
		"Closes other/widgets#1":                         "",
		"fix https://github.com/other/widgets/issues/1":  "",
		"Part of #1, which it does not close":            "",
		"Discloses #1":                                   "",
	} {
		if found := github.ClosingReferenceTo(text, "acme", "widgets", 1); found != want {
			t.Errorf("ClosingReferenceTo(%q) = %q, want %q", text, found, want)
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
