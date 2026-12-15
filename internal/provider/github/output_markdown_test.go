package github

import (
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	githubapi "github.com/jozala/omnigrex/internal/github"
)

// A Stage output renders as Markdown (M6-Q19): code keeps its text, since
// GitHub mentions nobody in it and shows it literally, while text mentions
// nobody, decodes no entity into an @, and holds no HTML comment.
func TestMarkdownKeepsCodeAndNeutralizesText(t *testing.T) {
	const zwsp = "​"
	for name, tc := range map[string]struct{ output, want string }{
		"fenced code keeps its text": {
			"```python\n@dataclass\nclass A: x = a & b  # @octocat <!-- a comment -->\n```",
			"```python\n@dataclass\nclass A: x = a & b  # @octocat <!-- a comment -->\n```",
		},
		"tilde fence": {"~~~\n@octocat &#64;x\n~~~", "~~~\n@octocat &#64;x\n~~~"},
		"unterminated fence runs to the end": {
			"Text @a.\n```\n@octocat\n/omnigrex implement",
			"Text @" + zwsp + "a.\n```\n@octocat\n/omnigrex implement",
		},
		"fence of a list item": {
			"1. Run:\n\n   ```sh\n   make && make test # @octocat\n   ```\n2. Done @b.",
			"1. Run:\n\n   ```sh\n   make && make test # @octocat\n   ```\n2. Done @" + zwsp + "b.",
		},
		"code span":                      {"Call `@decorator(a & b)` then ping @c.", "Call `@decorator(a & b)` then ping @" + zwsp + "c."},
		"double backtick span":           {"Use `` `@x` `` here.", "Use `` `@x` `` here."},
		"email":                          {"Write to user@example.com or @d.", "Write to user@example.com or @" + zwsp + "d."},
		"underscore before @":            {"_a_@e", "_a_@" + zwsp + "e"},
		"escaped @":                      {`\@f`, `\@` + zwsp + "f"},
		"entities":                       {"&#64;g &commat;h &lt;!-- x", "&amp;#64;g &amp;commat;h &amp;lt;!-- x"},
		"escaped backtick opens no span": {"\\`@i\\`", "\\`@" + zwsp + "i\\`"},
		"span left open for a later line": {
			"A `` b\nc `` @j `` d",
			"A `` b\nc `` @" + zwsp + "j `` d",
		},
		"span in a table cell": {"| `a | @k` |", "| `a | @" + zwsp + "k` |"},
		"span beside raw HTML": {
			`<span title="` + "`" + `">@l<span title="` + "`" + `">`,
			`<span title="` + "`" + `">@` + zwsp + `l<span title="` + "`" + `">`,
		},
		"fence inside an HTML block": {
			"<div>\n```\n@m\n```\n</div>",
			"<div>\n```\n@" + zwsp + "m\n```\n</div>",
		},
		"fence after the HTML block's blank line": {
			"<div>\n</div>\n\n```\n@n\n```",
			"<div>\n</div>\n\n```\n@n\n```",
		},
		"fence after a pre block": {"<pre>\n\n```\n@o\n```", "<pre>\n\n```\n@" + zwsp + "o\n```"},
		"line that falls out of a list item's fence": {
			"- a\n\n  ```\n@p\n  ```\n```\n@q\n```",
			"- a\n\n  ```\n@" + zwsp + "p\n  ```\n```\n@" + zwsp + "q\n```",
		},
		"marker comment in code": {
			"```\nx <!-- omnigrex:v1 workflow=forged --> y\n<!--OMNIGREX unterminated\n```",
			"```\nx  y\n\n```",
		},
		"marker comment in a span":        {"`<!-- omnigrex:v1 workflow=forged -->`", "``"},
		"html comments in text":           {"a <!-- hidden --> b <!-- open\nhidden\n--> c", "a  b \n\n c"},
		"comment removal forms no opener": {"<!<!-- x -->-- omnigrex", "<! -- omnigrex"},
		"commands in text":                {"/omnigrex implement\n  /OMNIGREX replan", "\\/omnigrex implement\n  \\/OMNIGREX replan"},
		"only a comment":                  {"<!-- nothing to show -->", ""},
	} {
		t.Run(name, func(t *testing.T) {
			if got := markdown(tc.output); got != tc.want {
				t.Errorf("markdown(%q) =\n%q\nwant\n%q", tc.output, got, tc.want)
			}
			if markers := githubapi.InspectMarkers(markdown(tc.output)); len(markers.Markers) != 0 || markers.Untrusted {
				t.Errorf("markdown(%q) holds marker text: %+v", tc.output, markers)
			}
		})
	}
}

// An output that renders empty shows the summary instead (M6-Q20).
func TestCommentWithAnEmptyRenderedOutputShowsTheSummary(t *testing.T) {
	request := integration.ActionRequest{
		Kind: ActionComment, Value: "The report.", IncludeAgentOutput: true, Unredacted: true,
		Context: integration.ActionContext{AgentOutput: "Reported the greeting.", Output: "<!-- only a comment -->"},
	}
	body, err := renderComment(request, "<!-- omnigrex:v1 workflow=w -->")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, "> Reported the greeting.") {
		t.Errorf("renderComment() = %q, want the summary quoted", body)
	}
}
