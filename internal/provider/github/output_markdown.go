package github

import (
	"regexp"
	"strings"
)

// markdown renders a Stage output as Markdown, not quoted (M6-Q19), so a
// plan reads as a document. Its text mentions nobody, since a mention
// breaks with a zero-width space after its @; forms no HTML entity, since
// its & is escaped, so no &#64; becomes a mention; holds no HTML comment,
// terminated or not, so it can forge no Omnigrex marker; and no line of it,
// code included, reads as an /omnigrex command, since such a line escapes
// its slash. Code, a fenced code block or a code span, otherwise keeps its
// text, since GitHub shows it literally and mentions nobody in it; only an
// HTML comment that would read as an Omnigrex marker is left out of it,
// since Omnigrex finds its markers in the raw body.
//
// Code is recognized conservatively, so that anything GitHub might not
// render as code is rendered as text, losing its exact text but never
// mentioning anybody: a fenced code block counts only when its opening
// fence starts its line, at the top level, where no list item, block
// quote, or HTML block can hold it; a code span only on a line without a
// table's |, beside no raw HTML, and closed on its line. A fence after a
// list marker, in a block quote, or indented renders as text, and so does
// everything after it, since GitHub may hold a code block there whose end
// the renderer cannot follow; an indented code block renders as text too.
// Whatever the rendering, the result holds nothing that reads as an
// Omnigrex marker. Control characters but line feeds and tabs are left
// out. An output that renders empty, such as one made only of an HTML
// comment, renders "".
func markdown(text string) string {
	lines := strings.Split(strings.TrimSpace(withoutControlCharacters(text)), "\n")
	var renderer outputRenderer
	for index, line := range lines {
		lines[index] = escapeCommand(renderer.line(line))
	}
	return withoutMarkers(strings.TrimSpace(strings.Join(lines, "\n")))
}

// rawHTML is how far raw HTML in an output keeps the renderer from
// recognizing code, since GitHub renders the lines of an HTML block as
// HTML, whatever backticks or fences they hold.
type rawHTML int

const (
	noHTML rawHTML = iota
	// htmlUntilBlank is an HTML tag or a block that ends at a blank line,
	// or a link reference definition, whose destination may be the next
	// line.
	htmlUntilBlank
	// htmlForever is HTML whose end the renderer does not track, such as a
	// <pre> block or a processing instruction: no code is recognized after
	// it.
	htmlForever
)

// outputRenderer renders the lines of a Stage output in order.
type outputRenderer struct {
	// fence is the fence of the open fenced code block, "" outside one.
	fence string
	html  rawHTML
	// comment is an HTML comment that a previous line opened and no line
	// closed yet.
	comment bool
	// spansOff keeps code spans from being recognized until a blank line,
	// after a backtick run without a closing run in its line, which GitHub
	// may close in a later line.
	spansOff bool
}

// linkDefinition is the start of a link reference definition, whose
// destination or title may follow on the next lines.
var linkDefinition = regexp.MustCompile(`^ {0,3}\[[^\]]*\]:`)

func (renderer *outputRenderer) line(line string) string {
	if renderer.fence != "" {
		return renderer.fenced(line)
	}
	if renderer.comment {
		end := strings.Index(line, "-->")
		if end < 0 {
			line = ""
		} else {
			line, renderer.comment = line[end+len("-->"):], false
		}
	}
	// Only spaces and tabs make a line blank for GitHub.
	if strings.Trim(line, " \t") == "" {
		if renderer.html == htmlUntilBlank {
			renderer.html = noHTML
		}
		renderer.spansOff = false
		return line
	}
	if renderer.html == noHTML {
		if fence, opens := fenceOpener(line); opens {
			renderer.fence = fence
			return withoutMarkerComments(line)
		}
		if linkDefinition.MatchString(line) {
			renderer.html = htmlUntilBlank
		}
	}
	// A fence that the renderer does not open, such as one after a list
	// marker or indented, may open a fenced code block on GitHub, which the
	// renderer cannot follow: no code is recognized after it.
	if fenceLike.MatchString(line) {
		renderer.html = htmlForever
	}
	return renderer.text(line)
}

// fenceLike is a line that may open or close a fenced code block on
// GitHub: a run of three backticks or tildes after nothing but whitespace
// and the markers of list items and block quotes.
var fenceLike = regexp.MustCompile("^[\\s\\p{Z}>*+\\-0-9.)]*(?:```|~~~)")

// fenced renders line inside the open top-level fenced code block:
// unchanged but for a marker comment. A closing fence, indented by at most
// three spaces and followed by nothing but spaces and tabs, closes it, as
// it does on GitHub.
func (renderer *outputRenderer) fenced(line string) string {
	rest := strings.TrimLeft(line, " ")
	if indent := len(line) - len(rest); indent <= 3 && strings.HasPrefix(rest, renderer.fence) &&
		strings.Trim(strings.TrimLeft(rest, renderer.fence[:1]), " \t") == "" {
		renderer.fence = ""
	}
	return withoutMarkerComments(line)
}

// fenceOpener reports whether line opens a top-level fenced code block: it
// starts with a run of at least three backticks or tildes, followed for
// backticks by an info string without a backtick. It returns the run. A
// fence that does not start its line may belong to a list item or another
// container, whose end the renderer does not track, so it opens none.
func fenceOpener(line string) (string, bool) {
	for _, character := range []string{"`", "~"} {
		run := line[:len(line)-len(strings.TrimLeft(line, character))]
		if len(run) < 3 {
			continue
		}
		if character == "`" && strings.Contains(line[len(run):], "`") {
			return "", false
		}
		return run, true
	}
	return "", false
}

// text renders a line of text, its code spans kept as written.
func (renderer *outputRenderer) text(line string) string {
	var rendered strings.Builder
	spans := renderer.html == noHTML && !renderer.spansOff && !strings.Contains(line, "|")
	for index := 0; index < len(line); {
		character := line[index]
		switch {
		case character == '\\' && index+1 < len(line) && strings.IndexByte(escapable, line[index+1]) >= 0:
			// An escaped character is literal: an escaped backtick opens
			// no code span, & no entity, and < no HTML. An escaped @
			// still renders an @, so it is neutralized as one.
			if line[index+1] == '@' {
				rendered.WriteByte('\\')
				index++
				continue
			}
			// An escaped < renders the same as &lt;, which leaves no raw <
			// to open a comment or a marker.
			if line[index+1] == '<' {
				rendered.WriteString("&lt;")
				index += 2
				continue
			}
			rendered.WriteString(line[index : index+2])
			index += 2
		case character == '`':
			run := len(line[index:]) - len(strings.TrimLeft(line[index:], "`"))
			if end := closingRun(line, index+run, run); spans && end >= 0 {
				rendered.WriteString(withoutMarkerComments(line[index:end]))
				index = end
				continue
			}
			renderer.spansOff, spans = true, false
			rendered.WriteString(line[index : index+run])
			index += run
		case strings.HasPrefix(line[index:], "<!--"):
			end := strings.Index(line[index+len("<!--"):], "-->")
			if end < 0 {
				renderer.comment = true
				return rendered.String()
			}
			index += len("<!--") + end + len("-->")
			// Leaving the comment out never joins its neighbours into a
			// new comment opener.
			if current := rendered.String(); strings.HasSuffix(current, "<") || strings.HasSuffix(current, "!") || strings.HasSuffix(current, "-") {
				rendered.WriteByte(' ')
			}
		case character == '<' && index+1 < len(line) && opensHTML(line[index+1]):
			if htmlWithoutBlankEnd(line[index:]) {
				renderer.html = htmlForever
			} else if renderer.html == noHTML {
				renderer.html = htmlUntilBlank
			}
			spans = false
			rendered.WriteByte('<')
			index++
		case character == '&':
			rendered.WriteString("&amp;")
			index++
		case character == '@':
			rendered.WriteByte('@')
			if mentionAt(line, index) {
				rendered.WriteString(zeroWidthSpace)
			}
			index++
		default:
			rendered.WriteByte(character)
			index++
		}
	}
	return rendered.String()
}

// escapable are the ASCII punctuation characters that a backslash escapes
// in CommonMark.
const escapable = "!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~"

// closingRun returns the end of the first run of exactly length backticks
// in line from start, which closes a code span, or -1 when none does.
func closingRun(line string, start, length int) int {
	for index := start; index < len(line); {
		if line[index] != '`' {
			index++
			continue
		}
		run := len(line[index:]) - len(strings.TrimLeft(line[index:], "`"))
		if run == length {
			return index + run
		}
		index += run
	}
	return -1
}

// opensHTML reports whether a < before character may open raw HTML: a tag,
// a closing tag, a declaration, or a processing instruction.
func opensHTML(character byte) bool {
	return asciiAlphanumeric(character) && !('0' <= character && character <= '9') || strings.IndexByte("/!?", character) >= 0
}

// htmlWithoutBlankEnd reports whether text starts raw HTML whose block
// does not end at a blank line: <pre>, <script>, <style>, <textarea>, a
// declaration, or a processing instruction.
func htmlWithoutBlankEnd(text string) bool {
	lower := strings.ToLower(text)
	for _, prefix := range []string{"<pre", "<script", "<style", "<textarea", "<!", "<?"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

// markerComment is an HTML comment that may read as an Omnigrex marker, up
// to its end or the end of its line.
var markerComment = regexp.MustCompile(`(?i)<!--[\s\p{Z}]*omnigrex.*?(?:-->|$)`)

// markerOpener is the opening of an HTML comment that may read as an
// Omnigrex marker.
var markerOpener = regexp.MustCompile(`(?i)<!--[\s\p{Z}]*omnigrex`)

// withoutMarkers escapes the < of anything in rendered that may still read
// as an Omnigrex marker, as a defense beside the rules that already leave
// marker comments out of text and code.
func withoutMarkers(rendered string) string {
	return markerOpener.ReplaceAllStringFunc(rendered, func(opener string) string { return "&lt;" + opener[1:] })
}

// withoutMarkerComments returns code without the HTML comments that may
// read as Omnigrex markers, which Omnigrex would find in the raw body
// although GitHub shows them as code. Leaving one out may join a new one,
// so it repeats until none is left.
func withoutMarkerComments(code string) string {
	for markerComment.MatchString(code) {
		code = markerComment.ReplaceAllString(code, "")
	}
	return code
}
