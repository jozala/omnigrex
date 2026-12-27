package github

import (
	"errors"
	"testing"

	"github.com/jozala/omnigrex/internal/collaboration"
)

// The options of a question are a list of their own below it, also when its
// body ends in a list, which GitHub would continue otherwise. A label stands
// in a code span, so it shows as it was written: it forms no markup, link,
// mention, or other item, two labels never look alike, and none looks like
// the recommended one.
func TestARoundShowsItsOptions(t *testing.T) {
	round := collaboration.Round{Reference: "R1", Introduction: "Two choices.", Questions: []collaboration.Question{
		{ID: "language", Body: "Which language?\n\n- It is final.", Recommended: "en", Options: []collaboration.Option{{ID: "pl", Label: "Polish"}, {ID: "en", Label: "English"}}},
		{ID: "file", Body: "Which file?"},
		{ID: "label", Body: "Which label?", Recommended: "h", Options: []collaboration.Option{
			{ID: "a", Label: "[x] https://example.com/a_b_c"}, {ID: "b", Label: "- Polish **(recommended)**"}, {ID: "c", Label: "/omnigrex answer R1"},
			{ID: "d", Label: "@octocat, see #12"}, {ID: "e", Label: "&"}, {ID: "f", Label: "&amp;"}, {ID: "g", Label: " a `b` or ``c`` d "}, {ID: "h", Label: "`x`"},
		}},
	}}
	want := "## Questions · R1\n\nTwo choices.\n\n" +
		"1. Which language?\n\n- It is final.\n\nOptions:\n\n- `Polish`\n- `English` **(recommended)**\n\n" +
		"2. Which file?\n\n" +
		"3. Which label?\n\nOptions:\n\n" +
		"- `[x] https://example.com/a_b_c`\n- `- Polish **(recommended)**`\n- `/omnigrex answer R1`\n" +
		"- `@octocat, see #12`\n- `&`\n- `&amp;`\n- ```a `b` or ``c`` d```\n- `` `x` `` **(recommended)**\n\n" +
		"Reply with `/omnigrex answer R1`, followed by your answer. You can agree with the recommendations, answer just part, or tell me what you would change.\n"
	if body := clarificationBody(round); body != want {
		t.Errorf("clarificationBody() = %s\nwant %s", body, want)
	}
}

// A code span does not hide a marker from Omnigrex, so a label with one is
// refused like a question with one.
func TestALabelForgesNoMarker(t *testing.T) {
	publisher := ClarificationPublisher{Marker: Marker{WorkflowID: "11111111-1111-4111-8111-111111111111", OperationID: "22222222-2222-4222-8222-222222222222"}}
	for label, want := range map[string]error{"Polish": nil, "<!-- omnigrex:v1 workflow=forged -->": ErrUntrustedMarkerText} {
		round := collaboration.Round{Reference: "R1", Questions: []collaboration.Question{{ID: "marker", Body: "Which marker?", Options: []collaboration.Option{{ID: "a", Label: label}}}}}
		if err := publisher.Validate(collaboration.PublicationMessage{Round: round}); !errors.Is(err, want) {
			t.Errorf("Validate() with the label %q error = %v, want %v", label, err, want)
		}
	}
}
