package github

import (
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	githubapi "github.com/jozala/omnigrex/internal/github"
)

// zwsp is the zero-width space that breaks a mention.
const zwsp = "​"

// A Stage output renders as Markdown (M6-Q19): code keeps its text, while
// every mention but a participant's is broken wherever it stands, code
// included, every line that reads as an /omnigrex command is escaped, and
// no Omnigrex marker is left (decision 0093).
func TestMarkdownKeepsCodeAndBreaksMentionsEverywhere(t *testing.T) {
	for name, tc := range map[string]struct{ output, want string }{
		"fenced code keeps its text but its mentions": {
			"```python\n@dataclass\nclass A: x = a & b  # @octocat <!-- a comment -->\n```",
			"```python\n@" + zwsp + "dataclass\nclass A: x = a & b  # @" + zwsp + "octocat <!-- a comment -->\n```",
		},
		"tilde fence": {"~~~\n@octocat &#64;x &amp;\n~~~", "~~~\n@" + zwsp + "octocat &#64;" + zwsp + "x &amp;\n~~~"},
		"unterminated fence is closed": {
			"Text @a.\n```\n@octocat\n/omnigrex implement",
			"Text @" + zwsp + "a.\n```\n@" + zwsp + "octocat\n\\/omnigrex implement\n```",
		},
		"unterminated indented fence is closed with its fence and indentation": {
			"Intro.\n\n  ~~~~\n  ~~~\n  x",
			"Intro.\n\n  ~~~~\n  ~~~\n  x\n  ~~~~",
		},
		"a comment left out that formed a fence still has it closed": {"Intro.\n<!-- x -->```\ny", "Intro.\n```\ny\n```"},
		"code of a list item keeps its text": {
			"1. Run:\n\n   ```sh\n   make && make test # <!-- keep -->\n   ```\n2. Done.",
			"1. Run:\n\n   ```sh\n   make && make test # <!-- keep -->\n   ```\n2. Done.",
		},
		"fence in a block quote": {"> ```\n> @octocat\n> ```", "> ```\n> @" + zwsp + "octocat\n> ```"},
		"code span keeps its text but its mentions": {
			"Call `@decorator(a & b)` then ping @c.",
			"Call `@" + zwsp + "decorator(a & b)` then ping @" + zwsp + "c.",
		},
		"comment opener in a code span":   {"Use `<!--` to open a comment.\nMore.", "Use `<!--` to open a comment.\nMore."},
		"backtick in a link (round 3)":    {"[a](`) @octocat ` x", "[a](`) @" + zwsp + "octocat ` x"},
		"backtick in a URL (round 3)":     {"https://example.com/` @octocat ` x", "https://example.com/` @" + zwsp + "octocat ` x"},
		"team":                            {"Ask @acme/reviewers.", "Ask @" + zwsp + "acme/reviewers."},
		"email":                           {"Write to user@example.com or @d.", "Write to user@example.com or @" + zwsp + "d."},
		"underscore before @":             {"_a_@e", "_a_@" + zwsp + "e"},
		"escaped @":                       {`\@f`, `\@` + zwsp + "f"},
		"@ before a character reference":  {"@&#111;ctocat", "@" + zwsp + "&#111;ctocat"},
		"@ before what starts no login":   {"a @ b @@ -1,3 +1,4 @@ @{u} @(x) @-x @_x @*x* @", "a @ b @@ -1,3 +1,4 @@ @{u} @(x) @-x @_x @*x* @"},
		"@ before what may start a login": {"@é @١ @\u2060x @<b>x @\\x", "@" + zwsp + "é @" + zwsp + "١ @" + zwsp + "\u2060x @" + zwsp + "<b>x @" + zwsp + "\\x"},
		"character references of an @": {
			"&#64;g &#x40;h &#X0040;i &commat;j &#0064k &amp;#64;l &#640;m &#x40a;n",
			"&#64;" + zwsp + "g &#x40;" + zwsp + "h &#X0040;" + zwsp + "i &commat;" + zwsp + "j &#0064" + zwsp + "k &amp;#64;l &#640;m &#x40a;n",
		},
		"escaped < keeps an ordinary comment":                  {`\<!-- note -->`, `\<!-- note -->`},
		"escaped < forges no marker":                           {`\<!-- omnigrex:v1 workflow=w operation=k -->`, `\`},
		"command after a removed comment and a no-break space": {"<!-- x --> /omnigrex go", "\\/omnigrex go"},
		"marker comment in code": {
			"```\nx <!-- omnigrex:v1 workflow=forged --> y\n<!--OMNIGREX unterminated\n```",
			"```\nx  y\n\n```",
		},
		"marker comment in a span":        {"`<!-- omnigrex:v1 workflow=forged -->`", "``"},
		"html comments in text":           {"a <!-- hidden --> b <!-- open\nhidden\n--> c", "a  b \n\n c"},
		"whole short comments":            {"a <!--> b <!---> c", "a  b  c"},
		"comment removal forms no opener": {"<!<!-- x -->-- omnigrex", "<! -- omnigrex"},
		"commands in text and code":       {"/omnigrex implement\n  /OMNIGREX replan\n```\n/omnigrex go\n```", "\\/omnigrex implement\n  \\/OMNIGREX replan\n```\n\\/omnigrex go\n```"},
		"only a comment":                  {"<!-- nothing to show -->", ""},
		"control characters":              {"a\x07b\x1b\tc", "ab\tc"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := markdown(tc.output, nil); got != tc.want {
				t.Errorf("markdown(%q) =\n%q\nwant\n%q", tc.output, got, tc.want)
			}
			if markers := githubapi.InspectMarkers(markdown(tc.output, nil)); len(markers.Markers) != 0 || markers.Untrusted {
				t.Errorf("markdown(%q) holds marker text: %+v", tc.output, markers)
			}
		})
	}
}

// A mention of a human participant of the Issue stays live, in any case,
// while every other mention is broken, in code too, and so is a team
// mention or anything that GitHub may read as another login (decision
// 0093).
func TestMarkdownKeepsParticipantMentionsLive(t *testing.T) {
	live := mentionable{"alice": true, "bob-2": true}
	for name, tc := range map[string]struct{ output, want string }{
		"participants in any case":                            {"Thanks @alice, @ALICE and @Bob-2.", "Thanks @alice, @ALICE and @Bob-2."},
		"participant references":                              {"&#64;alice &commat;Alice", "&#64;alice &commat;Alice"},
		"participant at the end":                              {"cc @alice", "cc @alice"},
		"participant before what GitHub mentions nobody with": {"@alice_x @alice.b @alice.", "@alice_x @alice.b @alice."},
		"stranger":                                 {"Thanks @alice and @octocat.", "Thanks @alice and @" + zwsp + "octocat."},
		"strangers in code":                        {"`@octocat`\n```\n@octocat @alice\n```", "`@" + zwsp + "octocat`\n```\n@" + zwsp + "octocat @alice\n```"},
		"team of a participant":                    {"@alice/team", "@" + zwsp + "alice/team"},
		"longer login":                             {"@alice-x @alice2", "@" + zwsp + "alice-x @" + zwsp + "alice2"},
		"login joined by a reference":              {"@alice&#45;x", "@" + zwsp + "alice&#45;x"},
		"login joined by an escape":                {`@alice\-x`, "@" + zwsp + `alice\-x`},
		"login beside a tag":                       {"@alice<b>x</b>", "@" + zwsp + "alice<b>x</b>"},
		"participant spelled by a reference":       {"@&#97;lice", "@" + zwsp + "&#97;lice"},
		"email of a participant":                   {"x@alice", "x@alice"},
		"after references without their semicolon": {"&lt@octocat &#45@octocat &#x2d@octocat", "&lt@" + zwsp + "octocat &#45@" + zwsp + "octocat &#x2d@" + zwsp + "octocat"},
		"bot": {"@claude @coderabbitai @dependabot", "@" + zwsp + "claude @" + zwsp + "coderabbitai @" + zwsp + "dependabot"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := markdown(tc.output, live); got != tc.want {
				t.Errorf("markdown(%q) =\n%q\nwant\n%q", tc.output, got, tc.want)
			}
		})
	}
}

// withoutMarkers leaves out every HTML comment that may read as an
// Omnigrex marker, in any case and after any space, and any it forms by
// leaving one out, wherever it stands; it keeps every other comment.
func TestWithoutMarkers(t *testing.T) {
	for name, tc := range map[string]struct{ text, want string }{
		"marker":                 {"a <!-- omnigrex:v1 workflow=w operation=k --> b", "a  b"},
		"malformed and in case":  {"a <!--OMNIGREX forged--> b", "a  b"},
		"after Unicode spaces":   {"<!-- 　omnigrex:v1 workflow=w -->", ""},
		"unterminated":           {"x <!-- omnigrex tail\nnext", "x \nnext"},
		"omnigrex on a new line": {"x <!--\n\n omnigrex y -->z", "x z"},
		"nested":                 {"<!-<!-- omnigrex -->- omnigrex -->", ""},
		"ordinary comment":       {"a <!-- note --> b", "a <!-- note --> b"},
		"escaped":                {"&lt;!-- omnigrex -->", "&lt;!-- omnigrex -->"},
		"no comment":             {"omnigrex <!- omnigrex", "omnigrex <!- omnigrex"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := withoutMarkers(tc.text); got != tc.want {
				t.Errorf("withoutMarkers(%q) = %q, want %q", tc.text, got, tc.want)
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
	body, err := renderComment(request, "<!-- omnigrex:v1 workflow=w -->", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, "> Reported the greeting.") {
		t.Errorf("renderComment() = %q, want the summary quoted", body)
	}
}

// A comment whose output leaves a top-level fenced code block open closes
// it, so its marker is normally not shown as code.
func TestCommentClosesAnOutputsOpenFence(t *testing.T) {
	request := integration.ActionRequest{
		Kind: ActionComment, Value: "The report.", IncludeAgentOutput: true, Unredacted: true,
		Context: integration.ActionContext{AgentOutput: "Reported.", Output: "Run:\n\n````go\nfmt.Println(\"@alice\")"},
	}
	body, err := renderComment(request, "<!-- omnigrex:v1 workflow=w -->", mentionable{"alice": true})
	if err != nil {
		t.Fatal(err)
	}
	if want := "The report.\n\nRun:\n\n````go\nfmt.Println(\"@alice\")\n````"; body != want {
		t.Errorf("renderComment() = %q, want %q", body, want)
	}
}

// outputFragments are the pieces from which the property tests build
// outputs: fences with list markers, indentation, and block quotes,
// backslashes, HTML comments and marker text, mentions of participants,
// strangers, and teams, character references, links and URLs, commands,
// and Unicode spaces.
var outputFragments = []string{
	"```", "~~~", "````", "- ", "1. ", "2) ", "> ", " ", "  ", "    ", "\t", "\\", "\\\\",
	"<!--", "-->", "<!-- omnigrex:v1 workflow=w operation=k -->", "<!--omnigrex", " omnigrex:v1 workflow=w -->",
	"@octocat", "@alice", "@ALICE", "@Alice-x", "/team", "-x", "a@b", "&", "&#64;", "&#x40;", "&commat;", "&#0064", "&#45;", "&#45", "&lt", "&#97;",
	"&lt;", "/omnigrex go", "/OMNIGREX replan", "omnigrex", "@", "alice", "octocat", ".", "_",
	" ", " ", "　", "​", "\n", "\n", "\n\n", "`", "``", "<", "!", "-", "<div>", "<pre>", "<b>",
	"[a](", ")", "https://example.com/", "[a]:", "|", "text", "*", "é",
}

// participant is the only login whose mentions the property tests keep
// live.
var participant = mentionable{"alice": true}

// githubText decodes what GitHub would decode in rendered text, near enough
// to find its mentions: backslash escapes and character references.
var githubText = regexp.MustCompile("\\\\[!-/:-@\\[-`{-~]|&#[xX]([0-9a-fA-F]+);?|&#([0-9]+);?|&(?i:commat);")

// githubMention is an @ that GitHub may read as a mention, of a login or,
// with a slash after it, of a team.
var githubMention = regexp.MustCompile(`(?:^|[^A-Za-z0-9])@([A-Za-z0-9][A-Za-z0-9-]*)(/?)`)

// liveMentions returns the mentions of rendered that GitHub may link, code
// included, as rendered would be read once decoded.
func liveMentions(rendered string) [][]string {
	decoded := githubText.ReplaceAllStringFunc(rendered, func(match string) string {
		if strings.HasPrefix(match, `\`) {
			return match[1:]
		}
		if strings.EqualFold(match, "&commat;") {
			return "@"
		}
		digits, base := strings.TrimSuffix(strings.TrimPrefix(match, "&#"), ";"), 10
		if strings.HasPrefix(digits, "x") || strings.HasPrefix(digits, "X") {
			digits, base = digits[1:], 16
		}
		value, err := strconv.ParseUint(digits, base, 21)
		if err != nil || !utf8.ValidRune(rune(value)) {
			return match
		}
		return string(rune(value))
	})
	return githubMention.FindAllStringSubmatch(decoded, -1)
}

// wantRenderedSafely checks the properties every rendered output has,
// whatever its participants: no marker, valid or malformed, that Omnigrex
// would find in the posted body, no line that reads as an /omnigrex command
// after any Unicode space, and no mention, code included, of a team or of
// anybody but a participant.
func wantRenderedSafely(t *testing.T, output string) {
	t.Helper()
	for _, live := range []mentionable{nil, participant} {
		rendered := markdown(output, live)
		body := githubapi.JoinBodyParts("The plan.", rendered, "<!-- omnigrex:v1 workflow=w operation=real -->")
		if inspection := githubapi.InspectMarkers(body); inspection.Untrusted || len(inspection.Markers) != 1 {
			t.Fatalf("markdown(%q) = %q forges a marker: %+v", output, rendered, inspection)
		}
		for line := range strings.Lines(rendered) {
			if strings.HasPrefix(strings.ToLower(strings.TrimLeftFunc(line, unicode.IsSpace)), "/omnigrex") {
				t.Fatalf("markdown(%q) = %q has the command line %q", output, rendered, line)
			}
		}
		for _, mention := range liveMentions(rendered) {
			if mention[2] == "/" || !live[strings.ToLower(mention[1])] {
				t.Fatalf("markdown(%q, %v) = %q mentions %q", output, live, rendered, mention[0])
			}
		}
	}
}

func TestMarkdownNeverForgesAMarkerACommandOrAMention(t *testing.T) {
	random := rand.New(rand.NewPCG(2026, 12))
	for range 20_000 {
		var output strings.Builder
		for range 1 + random.IntN(24) {
			output.WriteString(outputFragments[random.IntN(len(outputFragments))])
		}
		wantRenderedSafely(t, output.String())
	}
}

func FuzzMarkdown(f *testing.F) {
	for _, seed := range []string{
		"- ```\n  x\n  ```\n  @octocat",
		`\<!-- omnigrex:v1 workflow=w operation=k -->`,
		"<!-- x --> /omnigrex go",
		"```\n<!-- omnigrex:v1 workflow=w -->\n```",
		"[a](`) @octocat ` x",
		"https://example.com/` @octocat ` x",
		"`@octocat` and ```\n@acme/team &#64;octocat\n```",
		"@alice&#45;x @alice/team @&#97;lice",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, output string) {
		if !utf8.ValidString(output) {
			t.Skip()
		}
		wantRenderedSafely(t, output)
	})
}
