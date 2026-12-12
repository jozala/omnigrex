package scenario

import (
	"bytes"
	"cmp"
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

// identitySymbols names the review, comment, and answer ids of a transcript
// in order of first appearance, one sequence per kind: review-1, comment-1,
// answer-1, and so on.
type identitySymbols map[InputKind]map[int64]string

func (symbols identitySymbols) of(kind InputKind, id int64) string {
	byID := symbols[kind]
	if byID == nil {
		byID = map[int64]string{}
		symbols[kind] = byID
	}
	symbol, found := byID[id]
	if !found {
		symbol = fmt.Sprintf("%s-%d", kind, len(byID)+1)
		byID[id] = symbol
	}
	return symbol
}

// symbolNumber is the sequence number of a symbol such as commit-3 or
// review-2, or 0 for a symbol without one, such as none.
func symbolNumber(symbol string) int {
	number, _ := strconv.Atoi(symbol[strings.LastIndex(symbol, "-")+1:])
	return number
}

// inputKindOrder is the order of kinds in a canonical input list.
var inputKindOrder = map[InputKind]int{InputIssue: 1, InputPullRequest: 2, InputReview: 3, InputComment: 4, InputAnswer: 5, InputEvent: 6, InputHandoff: 7}

// renderInputs renders the canonical symbolized list of inputs, such as
// [issue #1, pull_request #2 at commit-1, answer-1]. Each reference is
// symbolized: commits by the transcript's commit symbols and review and
// answer ids by identity symbols, which new references receive in the order
// of their raw values. An event renders as "event <name> from <Stage>", with
// " at commit-K" for its revision. The list is canonical: Issues by number,
// then Pull Requests by number and commit symbol, then reviews, then
// command comments, then answers, each by symbol number, then events by name, source Stage, and
// revision, so the order a coordinator lists its inputs in never
// matters and the rendering never depends on raw SHAs or allocated ids,
// only on which references are equal.
func renderInputs(inputs []Input, commits commitSymbols, identities identitySymbols) string {
	type reference struct {
		kind           int
		number, symbol int
		text           string
	}
	ordered := slices.SortedFunc(slices.Values(inputs), func(left, right Input) int {
		return cmp.Or(cmp.Compare(inputKindOrder[left.Kind], inputKindOrder[right.Kind]), cmp.Compare(left.Number, right.Number),
			cmp.Compare(left.ID, right.ID), cmp.Compare(left.Event, right.Event), cmp.Compare(left.Source, right.Source), cmp.Compare(left.Commit, right.Commit))
	})
	references := make([]reference, 0, len(ordered))
	for _, input := range ordered {
		current := reference{kind: inputKindOrder[input.Kind], number: input.Number}
		switch input.Kind {
		case InputIssue:
			current.text = fmt.Sprintf("issue #%d", input.Number)
		case InputPullRequest:
			commit := commits.of(input.Commit)
			current.symbol, current.text = symbolNumber(commit), fmt.Sprintf("pull_request #%d at %s", input.Number, commit)
		case InputReview, InputComment, InputAnswer:
			symbol := identities.of(input.Kind, input.ID)
			current.symbol, current.text = symbolNumber(symbol), symbol
		case InputEvent:
			current.text = fmt.Sprintf("event %s from %s", input.Event, input.Source)
			if input.Commit != "" {
				current.text += " at " + commits.of(input.Commit)
			}
		case InputHandoff:
			current.text = fmt.Sprintf("handoff of attempt %d", input.Number)
		default:
			current.text = fmt.Sprintf("unknown %q", input.Kind)
		}
		references = append(references, current)
	}
	slices.SortStableFunc(references, func(left, right reference) int {
		return cmp.Or(cmp.Compare(left.kind, right.kind), cmp.Compare(left.number, right.number),
			cmp.Compare(left.symbol, right.symbol), cmp.Compare(left.text, right.text))
	})
	texts := make([]string, 0, len(references))
	for _, current := range references {
		texts = append(texts, current.text)
	}
	return "[" + strings.Join(texts, ", ") + "]"
}

// transcript serializes effects canonically: one section per kind of effect
// in a fixed order, one line per effect with mutation details in key order,
// labels, check names, and detail values quoted, and commits named by
// commitSymbols. Each admission renders the canonical list of its inputs,
// see renderInputs. Equal effects always serialize to equal bytes.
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
	identities := identitySymbols{}
	for index, admission := range effects.Admissions {
		fmt.Fprintf(&out, "  %d. profile=%s role=%s stage=%s inputs=%s\n", index+1,
			admission.Profile, admission.Role, admission.Stage, renderInputs(admission.Inputs, symbols, identities))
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
