package baseline

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// The normalizers of the mechanical waivers of Divergences.
var (
	dropCommentEdits      = dropMutations(commentEdit)
	dropLabelProvisioning = dropMutations(repositoryLabelCreation)
)

// mutationLine is one line of a transcript's mutations section:
// "  <n>. <actor> <method> <path>[ <key>=<quoted value>...]".
var mutationLine = regexp.MustCompile(`^  \d+\. (\S+) (\S+) (\S+)(.*)$`)

// mutation is one parsed mutation line without its number.
type mutation struct {
	actor, method, path, details string
}

func (parsed mutation) String() string {
	return parsed.actor + " " + parsed.method + " " + parsed.path + parsed.details
}

// commentEdit matches an edit of an Issue or Pull Request comment.
func commentEdit(parsed mutation) bool {
	return parsed.method == "PATCH" && strings.HasSuffix(parsed.path, "/issues/comments")
}

// repositoryLabelCreation matches the creation of a repository label.
var repositoryLabels = regexp.MustCompile(`^/repos/[^/]+/[^/]+/labels$`)

func repositoryLabelCreation(parsed mutation) bool {
	return parsed.method == "POST" && repositoryLabels.MatchString(parsed.path)
}

// dropMutations returns the normalizer that drops every mutation drop
// matches.
func dropMutations(drop func(mutation) bool) func([]byte) []byte {
	return func(transcript []byte) []byte {
		return rewriteMutations(transcript, func(mutations []mutation) []mutation {
			kept := make([]mutation, 0, len(mutations))
			for _, parsed := range mutations {
				if !drop(parsed) {
					kept = append(kept, parsed)
				}
			}
			return kept
		})
	}
}

var (
	labelAddition = regexp.MustCompile(`^/repos/[^/]+/[^/]+/issues/(\d+)/labels$`)
	labelRemoval  = regexp.MustCompile(`^/repos/[^/]+/[^/]+/issues/(\d+)/labels/[^/]+$`)
	labelsDetail  = regexp.MustCompile(`^ labels=("(?:[^"\\]|\\.)*")$`)
)

// labelChange is a mutation that adds or removes one label of one Issue or
// Pull Request.
type labelChange struct {
	target, label string
	added         bool
}

// labelChangeOf parses parsed as a labelChange.
func labelChangeOf(parsed mutation) (labelChange, bool) {
	var target []string
	switch parsed.method {
	case "POST":
		target = labelAddition.FindStringSubmatch(parsed.path)
	case "DELETE":
		target = labelRemoval.FindStringSubmatch(parsed.path)
	}
	detail := labelsDetail.FindStringSubmatch(parsed.details)
	if target == nil || detail == nil {
		return labelChange{}, false
	}
	label, err := strconv.Unquote(detail[1])
	if err != nil || label == "" || strings.Contains(label, ",") {
		return labelChange{}, false
	}
	return labelChange{target: target[1], label: label, added: parsed.method == "POST"}, true
}

// prReadyLabel is the label of the legacy PR-ready state.
const prReadyLabel = "omnigrex:pr-ready"

// dropPRReadyReapplication drops each removal of omnigrex:pr-ready from an
// Issue or Pull Request that the same actor re-adds to it later in the same
// run of its consecutive label mutations, together with that re-addition:
// the removal pairs with the next omnigrex:pr-ready change of the same
// target in the run when that change is an addition. Every other mutation
// stays, including an addition of omnigrex:pr-ready that is later removed,
// a removal by one actor and re-addition by another, and a pair with any
// other mutation between them.
func dropPRReadyReapplication(transcript []byte) []byte {
	return rewriteMutations(transcript, func(mutations []mutation) []mutation {
		dropped := make([]bool, len(mutations))
		for start := 0; start < len(mutations); {
			end := start + 1
			if _, ok := labelChangeOf(mutations[start]); ok {
				for end < len(mutations) && mutations[end].actor == mutations[start].actor {
					if _, ok := labelChangeOf(mutations[end]); !ok {
						break
					}
					end++
				}
				pairReapplications(mutations[start:end], dropped[start:end])
			}
			start = end
		}
		kept := make([]mutation, 0, len(mutations))
		for index, parsed := range mutations {
			if !dropped[index] {
				kept = append(kept, parsed)
			}
		}
		return kept
	})
}

// pairReapplications marks in dropped every omnigrex:pr-ready removal of
// run, one actor's run of label changes, whose target's next
// omnigrex:pr-ready change in the run is an addition, and that addition.
func pairReapplications(run []mutation, dropped []bool) {
	for removal, parsed := range run {
		change, _ := labelChangeOf(parsed)
		if change.added || change.label != prReadyLabel || dropped[removal] {
			continue
		}
		for next := removal + 1; next < len(run); next++ {
			following, _ := labelChangeOf(run[next])
			if following.label != prReadyLabel || following.target != change.target {
				continue
			}
			if following.added {
				dropped[removal], dropped[next] = true, true
			}
			break
		}
	}
}

// rewriteMutations rewrites the mutations section of transcript with
// rewrite and numbers the remaining mutations consecutively from 1. The
// other sections stay unchanged, and a transcript without a mutations
// section is returned unchanged.
func rewriteMutations(transcript []byte, rewrite func([]mutation) []mutation) []byte {
	lines := strings.SplitAfter(string(transcript), "\n")
	begin := -1
	for index, line := range lines {
		if line == "mutations:\n" {
			begin = index + 1
			break
		}
	}
	if begin < 0 {
		return bytes.Clone(transcript)
	}
	end := begin
	var mutations []mutation
	for ; end < len(lines) && strings.HasPrefix(lines[end], "  "); end++ {
		match := mutationLine.FindStringSubmatch(strings.TrimSuffix(lines[end], "\n"))
		if match == nil {
			continue // "  (none)"
		}
		mutations = append(mutations, mutation{actor: match[1], method: match[2], path: match[3], details: match[4]})
	}
	var out strings.Builder
	for _, line := range lines[:begin] {
		out.WriteString(line)
	}
	rewritten := rewrite(mutations)
	if len(rewritten) == 0 {
		out.WriteString("  (none)\n")
	}
	for index, parsed := range rewritten {
		fmt.Fprintf(&out, "  %d. %s\n", index+1, parsed)
	}
	for _, line := range lines[end:] {
		out.WriteString(line)
	}
	return []byte(out.String())
}
