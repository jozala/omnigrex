package github

import (
	"regexp"
	"strings"
)

// markdown renders a Stage output as Markdown, not quoted (M6-Q19), so a
// plan reads as a document. Its text mentions nobody, since a mention
// breaks with a zero-width space after its @; forms no HTML entity, since
// its & is escaped, so no &#64; becomes a mention; holds no HTML comment,
// terminated or not, so it can forge no Omnigrex marker; and no line of it
// reads as an /omnigrex command, since such a line escapes its slash.
// Code, a fenced code block or a code span, keeps its text, since GitHub
// shows it literally and mentions nobody in it; only an HTML comment that
// would read as an Omnigrex marker is left out of it, since Omnigrex finds
// its markers in the raw body. No line of a fenced code block is the first
// line of a body, the only line a command reads from, so code needs no
// command escape. Code is recognized conservatively: where GitHub might
// render the text as other than code, such as beside raw HTML or in a
// table, it is rendered as text. Control characters but line feeds and
// tabs are left out. An output that renders empty, such as one made only
// of an HTML comment, renders "".
func markdown(text string) string {
	lines := strings.Split(strings.TrimSpace(withoutControlCharacters(text)), "\n")
	renderer := outputRenderer{blank: true}
	for index, line := range lines {
		lines[index] = renderer.line(line)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// rawHTML is how far raw HTML in an output keeps the renderer from
// recognizing code, since GitHub renders the lines of an HTML block as
// HTML, whatever backticks or fences they hold.
type rawHTML int

const (
	noHTML rawHTML = iota
	// htmlUntilBlank is an HTML tag or a block that ends at a blank line.
	htmlUntilBlank
	// htmlForever is HTML whose end the renderer does not track, such as a
	// <pre> block or a processing instruction, or a fenced code block whose
	// end it is unsure of: no code is recognized after it.
	htmlForever
)

// outputRenderer renders the lines of a Stage output in order.
type outputRenderer struct {
	// fence is the fence of the open fenced code block, "" outside one,
	// and indent its opener's indentation in columns.
	fence  string
	indent int
	html   rawHTML
	// comment is an HTML comment that a previous line opened and no line
	// closed yet.
	comment bool
	// spansOff keeps code spans from being recognized until a blank line,
	// after a backtick run without a closing run in its line, which GitHub
	// may close in a later line.
	spansOff bool
	// blank is whether the previous line was blank.
	blank bool
}

func (renderer *outputRenderer) line(line string) string {
	if renderer.fence != "" {
		if rendered, inside := renderer.fenced(line); inside {
			return rendered
		}
	}
	if renderer.comment {
		end := strings.Index(line, "-->")
		if end < 0 {
			line = ""
		} else {
			line, renderer.comment = line[end+len("-->"):], false
		}
	}
	if strings.TrimSpace(line) == "" {
		if renderer.html == htmlUntilBlank {
			renderer.html = noHTML
		}
		renderer.spansOff, renderer.blank = false, true
		return ""
	}
	previousBlank := renderer.blank
	renderer.blank = false
	if renderer.html == noHTML {
		if fence, indent, opens := fenceOpener(line); opens && (indent <= 3 || previousBlank) {
			renderer.fence, renderer.indent = fence, indent
			return withoutMarkerComments(line)
		}
	}
	return escapeCommand(renderer.text(line))
}

// fenced renders line inside the open fenced code block: unchanged but for
// a marker comment, or as the closing fence. It reports false when the
// line falls out of the block, since its indentation is less than the
// opener's, so the block of a list item may have ended; the renderer then
// recognizes no further code, being unsure where GitHub's block ended.
func (renderer *outputRenderer) fenced(line string) (string, bool) {
	indent, rest := indentation(line)
	if strings.TrimSpace(line) != "" && indent < renderer.indent {
		renderer.fence, renderer.html = "", htmlForever
		return "", false
	}
	run := strings.TrimLeft(rest, renderer.fence[:1])
	if strings.HasPrefix(rest, renderer.fence) && strings.TrimSpace(run) == "" && indent <= renderer.indent+3 {
		// GitHub closes the block at the opener's indentation for sure;
		// elsewhere it might not, and an indented opener might have been an
		// indented code block, which ends otherwise.
		if renderer.indent >= 4 || (renderer.indent > 0 && indent != renderer.indent) {
			renderer.html = htmlForever
		}
		renderer.fence, renderer.blank = "", false
	}
	return withoutMarkerComments(line), true
}

// fenceOpener reports whether line opens a fenced code block: after its
// indentation, a run of at least three backticks or tildes, followed for
// backticks by an info string without a backtick. It returns the run and
// the indentation in columns. A line indented by a tab is not one.
func fenceOpener(line string) (string, int, bool) {
	trimmed := strings.TrimLeft(line, " ")
	indent := len(line) - len(trimmed)
	for _, character := range []string{"`", "~"} {
		run := trimmed[:len(trimmed)-len(strings.TrimLeft(trimmed, character))]
		if len(run) < 3 {
			continue
		}
		if character == "`" && strings.Contains(trimmed[len(run):], "`") {
			return "", 0, false
		}
		return run, indent, true
	}
	return "", 0, false
}

// indentation returns the columns of line's leading spaces and tabs, a tab
// reaching the next multiple of four, and the rest of the line.
func indentation(line string) (int, string) {
	columns := 0
	for index, character := range line {
		switch character {
		case ' ':
			columns++
		case '\t':
			columns += 4 - columns%4
		default:
			return columns, line[index:]
		}
	}
	return columns, ""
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
var markerComment = regexp.MustCompile(`(?i)<!--[ \t]*omnigrex.*?(?:-->|$)`)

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
