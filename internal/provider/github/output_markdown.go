package github

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// mentionable are the logins, lowercased, whose mentions a rendered Stage
// output keeps live: the human participants of the Work Item's Issue
// (decision 0093). A nil set keeps none.
type mentionable map[string]bool

// markdown renders a Stage output as Markdown, not quoted (M6-Q19), so a
// plan reads as a document. Its safety does not depend on how GitHub would
// parse it: three passes run over the whole rendering, code included. The
// first leaves out every HTML comment that may read as an Omnigrex marker
// (withoutMarkers), before and after the layout for display (readable),
// which leaves other comments out of text; the second escapes the slash of
// every line that would read as an /omnigrex command (escapeCommand); the
// last breaks every mention but those of live, the Issue's human
// participants (breakMentions). A later pass only escapes or inserts what
// forms nothing that an earlier pass left out, so none undoes another.
// Control characters but line feeds and tabs are left out, and a top-level
// fenced code block that the output leaves open is closed (closeFence). An output
// that renders empty, such as one made only of an HTML comment, renders "".
func markdown(text string, live mentionable) string {
	rendered := withoutMarkers(readable(withoutMarkers(strings.TrimSpace(withoutControlCharacters(text)))))
	lines := strings.Split(closeFence(strings.TrimSpace(rendered)), "\n")
	for index, line := range lines {
		lines[index] = escapeCommand(line)
	}
	return breakMentions(strings.Join(lines, "\n"), live)
}

// readable lays an output out for display, which no safety rests on: an
// HTML comment outside code is left out, an unterminated one to the end of
// the output, as GitHub would hide it, while a fenced code block and a code
// span keep their text as written.
func readable(text string) string {
	lines := strings.Split(text, "\n")
	var fences fenceTracker
	comment := false
	for index, line := range lines {
		if !comment && fences.code(line) {
			continue
		}
		lines[index], comment = withoutComments(line, comment)
	}
	return strings.Join(lines, "\n")
}

// closeFence closes the top-level fenced code block that text leaves open,
// with its own fence and indentation, so that what GitHub shows after text,
// such as a comment's hidden marker, normally stays out of it. It follows
// no list item or HTML block, so GitHub may still show the marker after
// some outputs; that is cosmetic, since no safety rests on it.
func closeFence(text string) string {
	var fences fenceTracker
	for line := range strings.SplitSeq(text, "\n") {
		fences.code(line)
	}
	if fences.fence == "" {
		return text
	}
	return text + "\n" + fences.indent + fences.fence
}

// fenceTracker follows the fenced code blocks of an output's lines. Only a
// top-level one is followed, whose fence is indented by at most three
// spaces, as the renderer tracks no list item, block quote, or HTML block.
type fenceTracker struct {
	// fence is the fence of the open block, "" outside one, and indent the
	// indentation of its opening line.
	fence, indent string
}

// code reports whether line belongs to a fenced code block, as its fence or
// its content, and moves past it.
func (fences *fenceTracker) code(line string) bool {
	if fences.fence != "" {
		if closesFence(line, fences.fence) {
			fences.fence = ""
		}
		return true
	}
	fences.indent, fences.fence = fenceOpener(line)
	return fences.fence != ""
}

// fenceOpener returns the indentation and the fence of line when it opens
// a fenced code block, and "" otherwise: after at most three spaces, a run
// of at least three backticks or tildes, followed for backticks by an info
// string without a backtick.
func fenceOpener(line string) (indent, fence string) {
	rest := strings.TrimLeft(line, " ")
	if len(line)-len(rest) > 3 {
		return "", ""
	}
	for _, character := range []string{"`", "~"} {
		run := rest[:len(rest)-len(strings.TrimLeft(rest, character))]
		if len(run) >= 3 && (character == "~" || !strings.Contains(rest[len(run):], "`")) {
			return line[:len(line)-len(rest)], run
		}
	}
	return "", ""
}

// closesFence reports whether line closes the fenced code block of fence:
// after at most three spaces, a run of the fence's character at least as
// long as it, followed by nothing but spaces and tabs.
func closesFence(line, fence string) bool {
	rest := strings.TrimLeft(line, " ")
	return len(line)-len(rest) <= 3 && strings.HasPrefix(rest, fence) && strings.Trim(strings.TrimLeft(rest, fence[:1]), " \t") == ""
}

// withoutComments returns line without its HTML comments, outside its code
// spans, and whether it leaves one open; open is whether an earlier line
// left one open. A comment ends at the first --> after its <!, so <!-->
// and <!---> are whole comments. An escaped character is literal: an
// escaped backtick opens no code span and an escaped < no comment.
func withoutComments(line string, open bool) (string, bool) {
	var rendered strings.Builder
	index := 0
	if open {
		end := strings.Index(line, "-->")
		if end < 0 {
			return "", true
		}
		index = end + len("-->")
	}
	for index < len(line) {
		switch {
		case line[index] == '\\' && index+1 < len(line):
			rendered.WriteString(line[index : index+2])
			index += 2
		case line[index] == '`':
			run := len(line[index:]) - len(strings.TrimLeft(line[index:], "`"))
			end := closingRun(line, index+run, run)
			if end < 0 {
				end = index + run
			}
			rendered.WriteString(line[index:end])
			index = end
		case strings.HasPrefix(line[index:], "<!--"):
			end := strings.Index(line[index+len("<!"):], "-->")
			if end < 0 {
				return rendered.String(), true
			}
			index += len("<!") + end + len("-->")
			// Leaving the comment out joins its neighbours into no new
			// comment opener.
			if current := rendered.String(); current != "" && strings.IndexByte("<!-", current[len(current)-1]) >= 0 {
				rendered.WriteByte(' ')
			}
		default:
			rendered.WriteByte(line[index])
			index++
		}
	}
	return rendered.String(), false
}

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

// markerComment is an HTML comment that may read as an Omnigrex marker, up
// to its end or the end of the line where its omnigrex stands.
var markerComment = regexp.MustCompile(`(?im)<!--[\s\p{Z}]*omnigrex.*?(?:-->|$)`)

// withoutMarkers leaves out of rendered, code included, every HTML comment
// that may read as an Omnigrex marker, in any case and after any space,
// which Omnigrex would find in the raw body however GitHub shows it.
// Leaving one out may join a new one, so it repeats until none is left.
func withoutMarkers(rendered string) string {
	for markerComment.MatchString(rendered) {
		rendered = markerComment.ReplaceAllString(rendered, "")
	}
	return rendered
}

// breakMentions breaks every GitHub mention of text, wherever it stands,
// code included, with a zero-width space right after its @, which nothing
// after it can undo, but a mention of a login of live. An @ is the
// character, or an HTML character reference that GitHub would decode into
// one (atSignAt). An @ of an email address mentions nobody and is left as
// written (emailAt), and so is one before what cannot start a login
// (startsLogin), as in @@ -1,3 +1,4 @@, @{u}, or @(x), and one that is broken
// already. Any other @ is broken unless a login of live follows it (mentioned).
func breakMentions(text string, live mentionable) string {
	var broken strings.Builder
	for index := 0; index < len(text); {
		length := atSignAt(text, index)
		if length == 0 {
			broken.WriteByte(text[index])
			index++
			continue
		}
		broken.WriteString(text[index : index+length])
		email := emailAt(text, index)
		index += length
		rest := text[index:]
		if email || !startsLogin(rest) || strings.HasPrefix(rest, zeroWidthSpace) || live.mentioned(rest) {
			continue
		}
		broken.WriteString(zeroWidthSpace)
	}
	return broken.String()
}

// startsLogin reports whether text, the text after an @, may start a login
// once GitHub decodes it, conservatively: it starts with a letter or digit,
// an invisible format character, or what may decode into one, an HTML
// character reference, a backslash escape, or a tag or comment.
func startsLogin(text string) bool {
	next, _ := utf8.DecodeRuneInString(text)
	return text != "" && (unicode.IsLetter(next) || unicode.IsDigit(next) || unicode.Is(unicode.Cf, next) || strings.ContainsRune(`&\<`, next))
}

// emailAt reports whether the @ at index of text follows an ASCII letter or
// digit, as in user@example.com, after which GitHub mentions nobody, but
// not as the end of a character reference without its semicolon, such as
// &lt@ or &#45@, which an HTML parser decodes into what may start a
// mention.
func emailAt(text string, index int) bool {
	start := index
	for start > 0 && asciiAlphanumeric(text[start-1]) {
		start--
	}
	return start < index && !strings.HasSuffix(strings.TrimSuffix(text[:start], "#"), "&")
}

// mentioned reports whether rest, the text after an @, mentions a login of
// live, in any case, and nothing else: the login, as the longest run of
// the characters of GitHub logins, is followed by nothing that makes a
// team mention of it or may join more to it once GitHub decodes the text,
// that is a slash, an HTML character reference, a backslash escape, or a
// tag, as in @login/team, @login&#45;x, or @login\-x.
func (live mentionable) mentioned(rest string) bool {
	length := len(rest) - len(strings.TrimLeftFunc(rest, func(character rune) bool {
		return character < utf8.RuneSelf && (asciiAlphanumeric(byte(character)) || character == '-')
	}))
	if length == 0 || !live[strings.ToLower(rest[:length])] {
		return false
	}
	return length == len(rest) || strings.IndexByte(`/&\<`, rest[length]) < 0
}

// atSignAt returns the length of the @ at index of text, or 0 when none
// starts there: the character itself, or an HTML character reference of it
// as Markdown or an HTML parser decodes one, &#64;, &#x40;, or &commat;,
// in any case, with leading zeros, and a numeric one without its
// semicolon.
func atSignAt(text string, index int) int {
	rest := text[index:]
	switch {
	case strings.HasPrefix(rest, "@"):
		return 1
	case len(rest) >= len("&commat;") && strings.EqualFold(rest[:len("&commat;")], "&commat;"):
		return len("&commat;")
	case !strings.HasPrefix(rest, "&#"):
		return 0
	}
	digits, base, length := "0123456789", 10, len("&#")
	if len(rest) > length && (rest[length] == 'x' || rest[length] == 'X') {
		digits, base, length = "0123456789abcdefABCDEF", 16, length+1
	}
	start := length
	for length < len(rest) && strings.IndexByte(digits, rest[length]) >= 0 {
		length++
	}
	if value, err := strconv.ParseUint(rest[start:length], base, 32); err != nil || value != '@' {
		return 0
	}
	if length < len(rest) && rest[length] == ';' {
		length++
	}
	return length
}
