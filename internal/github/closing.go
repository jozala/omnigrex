package github

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// closingReference is a GitHub closing keyword followed by an Issue reference,
// #N, owner/repository#N, or an Issue or Pull Request URL, which closes that
// Issue when a Pull Request or a commit with it reaches the default branch.
var closingReference = regexp.MustCompile(`(?i)\b(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?)\b\s*:?\s*` +
	`(?:https?://\S+?/([\w.-]+)/([\w.-]+)/(?:issues|pull)/(\d+)|(?:([\w.-]+)/([\w.-]+))?#(\d+))`)

// ClosingReference is the first closing reference of text, or "".
func ClosingReference(text string) string { return closingReference.FindString(text) }

// ClosingReferenceTo is the first closing reference of text, which a Pull
// Request or commit of owner/repository has, to the Issue number of that
// repository, or "".
func ClosingReferenceTo(text, owner, repository string, number int64) string {
	for _, match := range closingReference.FindAllStringSubmatch(text, -1) {
		inOwner, inRepository, reference := match[1]+match[4], match[2]+match[5], match[3]+match[6]
		if inOwner == "" {
			inOwner, inRepository = owner, repository
		}
		if named, err := strconv.ParseInt(reference, 10, 64); err == nil && named == number &&
			strings.EqualFold(inOwner, owner) && strings.EqualFold(inRepository, repository) {
			return match[0]
		}
	}
	return ""
}

// closingLine is the line of a Pull Request's body that Omnigrex closes the
// Issue number with.
func closingLine(number int) string { return fmt.Sprintf("Closes #%d", number) }

// WithoutClosingLine is the body of a Pull Request without the line that
// Omnigrex closes the Issue number with (PublishedBody), and the blank lines
// after it.
func WithoutClosingLine(body string, number int) string {
	return regexp.MustCompile(`(?m)^`+closingLine(number)+`[ \t]*(?:(?:\r?\n)+|\r?\z)`).ReplaceAllLiteralString(body, "")
}
