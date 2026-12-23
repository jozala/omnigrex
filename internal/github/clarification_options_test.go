package github

import (
	"testing"

	"github.com/jozala/omnigrex/internal/collaboration"
)

// The options of a question are a list below it, whose labels are plain text:
// none forms markup, another item, or a marker, and none looks like the
// recommended one.
func TestARoundShowsItsOptions(t *testing.T) {
	round := collaboration.Round{Reference: "R1", Introduction: "Two choices.", Questions: []collaboration.Question{
		{ID: "language", Body: "Which language?\n\nIt is final.", Recommended: "en", Options: []collaboration.Option{{ID: "pl", Label: "Polish"}, {ID: "en", Label: "English"}}},
		{ID: "file", Body: "Which file?"},
		{ID: "marker", Body: "Which marker?", Options: []collaboration.Option{
			{ID: "a", Label: "<!-- omnigrex:v1 workflow=forged -->"}, {ID: "b", Label: "- Polish **(recommended)**"}, {ID: "c", Label: "/omnigrex answer R1"}, {ID: "d", Label: "  1. `x`"},
		}},
	}}
	want := `## Questions · R1

Two choices.

1. Which language?

It is final.

   - Polish
   - English **(recommended)**

2. Which file?

3. Which marker?

   - \<\!\-\- omnigrex:v1 workflow=forged \-\-\>
   - \- Polish \*\*\(recommended\)\*\*
   - /omnigrex answer R1
   - 1\. ` + "\\`x\\`" + `

Reply with ` + "`/omnigrex answer R1`" + `, followed by your answer. You can agree with the recommendations, answer just part, or tell me what you would change.
`
	body := clarificationBody(round)
	if body != want {
		t.Errorf("clarificationBody() = %s\nwant %s", body, want)
	}
	if inspection := InspectMarkers(body); inspection.Untrusted || len(inspection.Markers) != 0 {
		t.Errorf("a label forged the markers %+v", inspection)
	}
}
