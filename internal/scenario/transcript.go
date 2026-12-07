package scenario

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// commitDetails are the mutation details whose values are commit SHAs.
var commitDetails = map[string]bool{"after": true, "before": true, "head_sha": true}

// commitSymbols names commits symbolically in order of first appearance:
// commit-1, commit-2, and so on, and the zero SHA of a branch creation none.
// One commit keeps one symbol throughout a transcript, so the transcript
// keeps which commits are equal without depending on how SHAs derive.
type commitSymbols map[string]string

func (symbols commitSymbols) of(sha string) string {
	if strings.Trim(sha, "0") == "" {
		return "none"
	}
	symbol, found := symbols[sha]
	if !found {
		symbol = fmt.Sprintf("commit-%d", len(symbols)+1)
		symbols[sha] = symbol
	}
	return symbol
}

// transcript serializes effects canonically: one section per kind of effect
// in a fixed order, one line per effect with mutation details in key order,
// labels, check names, and detail values quoted, and commits named by
// commitSymbols. Equal effects always serialize to equal bytes.
func transcript(effects Effects) []byte {
	var out bytes.Buffer
	symbols := commitSymbols{}
	section := func(title string, empty bool) {
		fmt.Fprintf(&out, "%s:\n", title)
		if empty {
			out.WriteString("  (none)\n")
		}
	}

	section("mutations", len(effects.Mutations) == 0)
	for index, mutation := range effects.Mutations {
		fmt.Fprintf(&out, "  %d. %s %s %s", index+1, mutation.Actor, mutation.Method, mutation.Path)
		for _, key := range slices.Sorted(maps.Keys(mutation.Details)) {
			value := mutation.Details[key]
			if commitDetails[key] {
				value = symbols.of(value)
			}
			fmt.Fprintf(&out, " %s=%s", key, strconv.Quote(value))
		}
		out.WriteString("\n")
	}

	section("admissions", len(effects.Admissions) == 0)
	for index, admission := range effects.Admissions {
		fmt.Fprintf(&out, "  %d. profile=%s role=%s stage=%s input=%s\n", index+1,
			admission.Profile, admission.Role, admission.Stage, admission.InputDigest)
	}

	section("issues", len(effects.GitHub.Issues) == 0)
	for _, issue := range effects.GitHub.Issues {
		fmt.Fprintf(&out, "  #%d %s labels=%s\n", issue.Number, issue.State, quoted(issue.Labels))
		comments(&out, issue.Comments)
	}

	section("pull requests", len(effects.GitHub.PullRequests) == 0)
	for _, pull := range effects.GitHub.PullRequests {
		fmt.Fprintf(&out, "  #%d %s author=%s head=%s@%s base=%s labels=%s\n",
			pull.Number, pull.State, pull.Author, pull.Head, symbols.of(pull.HeadSHA), pull.Base, quoted(pull.Labels))
		comments(&out, pull.Comments)
		for _, review := range pull.Reviews {
			fmt.Fprintf(&out, "    review %s %s %s\n", review.Author, review.State, symbols.of(review.CommitID))
		}
	}

	section("check runs", len(effects.GitHub.CheckRuns) == 0)
	for _, run := range effects.GitHub.CheckRuns {
		fmt.Fprintf(&out, "  %s %s %s %s\n", symbols.of(run.HeadSHA), strconv.Quote(run.Name), run.Status, run.Conclusion)
	}
	return out.Bytes()
}

func comments(out *bytes.Buffer, posted []fakegithub.ProjectedComment) {
	for _, comment := range posted {
		fmt.Fprintf(out, "    comment %s %s\n", comment.Author, comment.Class)
	}
}

func quoted(values []string) string {
	parts := make([]string, len(values))
	for index, value := range values {
		parts[index] = strconv.Quote(value)
	}
	return "[" + strings.Join(parts, " ") + "]"
}
