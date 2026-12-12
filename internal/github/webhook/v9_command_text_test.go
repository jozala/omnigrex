package webhook_test

// Phase-two slice V9 (Q17, Q18): a trigger command carries its comment's ID
// and the text after its command line, which reaches the activated Stage as
// its comment input; and a command comment is recognized as such, so the
// prompt never inlines it as an ordinary comment.

import (
	"testing"

	"github.com/jozala/omnigrex/internal/github/webhook"
)

func TestNormalizeCarriesTheTextAfterTheCommandLine(t *testing.T) {
	for name, tc := range map[string]struct{ body, text string }{
		"text after the line":  {body: "/omnigrex notes\nMention the changelog.\n/omnigrex answer R1 No.", text: "Mention the changelog.\n/omnigrex answer R1 No."},
		"blank lines before":   {body: "\n\n/omnigrex notes\nText.", text: "Text."},
		"no text after":        {body: "/omnigrex notes", text: ""},
		"only a trailing line": {body: "/omnigrex notes\n", text: ""},
	} {
		event := normalized(t, name, commentDelivery("created", v5Issue, tc.body, alice))
		if event.Command == nil || event.Command.Name != "notes" || event.Command.Comment != 3301 || event.Command.Text != tc.text {
			t.Errorf("%s: Command = %+v, want notes of comment 3301 with the text %q", name, event.Command, tc.text)
		}
	}
}

func TestCommandCommentRecognizesEveryOmnigrexCommand(t *testing.T) {
	for body, want := range map[string]bool{
		"/omnigrex notes\nText.":       true,
		"/omnigrex answer R1\n1. Yes.": true,
		"\n/omnigrex steer":            true,
		"/omnigrex":                    true,
		"Please run /omnigrex notes.":  false,
		"> /omnigrex notes":            false,
		"    /omnigrex notes":          false,
		"/omnigrexx notes":             false,
		"":                             false,
	} {
		if got := webhook.CommandComment(body); got != want {
			t.Errorf("CommandComment(%q) = %t, want %t", body, got, want)
		}
	}
}
