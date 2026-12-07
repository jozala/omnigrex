package scenario

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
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

// identitySymbols names the review and answer ids of a transcript in order
// of first appearance, one sequence per kind: review-1, answer-1, and so on.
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

// inputDigest is the SHA-256, in lowercase hex, of the canonical symbolized
// list of inputs. Each reference is symbolized: commits by the transcript's
// commit symbols and review and answer ids by identity symbols. The list is
// canonical: references are symbolized in a fixed order and sorted, so the
// order a coordinator lists them in never matters and the digest never
// depends on raw SHAs or allocated ids, only on which references are equal.
func inputDigest(inputs []Input, commits commitSymbols, identities identitySymbols) string {
	ordered := slices.SortedFunc(slices.Values(inputs), func(left, right Input) int {
		return cmp.Or(cmp.Compare(left.Kind, right.Kind), cmp.Compare(left.Number, right.Number),
			cmp.Compare(left.ID, right.ID), cmp.Compare(left.Commit, right.Commit))
	})
	references := make([]string, 0, len(ordered))
	for _, input := range ordered {
		var reference string
		switch input.Kind {
		case InputIssue:
			reference = fmt.Sprintf("issue #%d", input.Number)
		case InputPullRequest:
			reference = fmt.Sprintf("pull_request #%d at %s", input.Number, commits.of(input.Commit))
		case InputReview, InputAnswer:
			reference = identities.of(input.Kind, input.ID)
		default:
			reference = fmt.Sprintf("unknown %q", input.Kind)
		}
		references = append(references, reference)
	}
	slices.Sort(references)
	digest := sha256.Sum256([]byte(strings.Join(references, "\n")))
	return hex.EncodeToString(digest[:])
}

// transcript serializes effects canonically: one section per kind of effect
// in a fixed order, one line per effect with mutation details in key order,
// labels, check names, and detail values quoted, and commits named by
// commitSymbols. Each admission renders the digest of its inputs, see
// inputDigest. Equal effects always serialize to equal bytes.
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
		fmt.Fprintf(&out, "  %d. profile=%s role=%s stage=%s input=%s\n", index+1,
			admission.Profile, admission.Role, admission.Stage, inputDigest(admission.Inputs, symbols, identities))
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
