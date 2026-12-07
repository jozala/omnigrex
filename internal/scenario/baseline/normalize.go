package baseline

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// The normalizers of the mechanical waivers of the divergence map, and the
// map entries that F0b's review added after the scenario definitions. The
// declarations of Divergences stay with the scenarios; init completes them
// in map order.
func init() {
	normalizers := map[string]func([]byte) []byte{
		"Wait labels and edited progress comments": dropMutations(commentEdit),
		"Repository label provisioning":            dropMutations(repositoryLabelCreation),
		"Repeated PR-ready label reapplication":    netLabelChanges,
	}
	for index := range Divergences {
		if normalize, found := normalizers[Divergences[index].ID]; found {
			Divergences[index].Normalize = normalize
		}
	}
	Divergences = append(Divergences,
		Divergence{ID: "Review-loop budget", Description: "Legacy hands off on the third change request, after two fixes."},
		Divergence{ID: "Review as a fix Turn input", Description: "Legacy fix Turns do not reference the review that requested the changes."},
	)
}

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

// netLabelChanges reduces each run of consecutive single-label changes by
// one actor to its net changes per target and label: a label added or
// removed and then restored changes nothing and is dropped, and a label
// changed several times in one direction keeps its last change, at the
// position of its first. Mutations outside such runs are kept. Reduction
// repeats until nothing changes, because dropping a run can join two runs
// of another actor.
func netLabelChanges(transcript []byte) []byte {
	for {
		reduced := rewriteMutations(transcript, reduceLabelRuns)
		if bytes.Equal(reduced, transcript) {
			return reduced
		}
		transcript = reduced
	}
}

func reduceLabelRuns(mutations []mutation) []mutation {
	reduced := make([]mutation, 0, len(mutations))
	for start := 0; start < len(mutations); {
		if _, ok := labelChangeOf(mutations[start]); !ok {
			reduced = append(reduced, mutations[start])
			start++
			continue
		}
		end := start + 1
		for end < len(mutations) && mutations[end].actor == mutations[start].actor {
			if _, ok := labelChangeOf(mutations[end]); !ok {
				break
			}
			end++
		}
		reduced = append(reduced, netOf(mutations[start:end])...)
		start = end
	}
	return reduced
}

// netOf reduces one run of label changes by one actor.
func netOf(run []mutation) []mutation {
	type key struct{ target, label string }
	first, last := map[key]int{}, map[key]int{}
	var order []key
	for index, parsed := range run {
		change, _ := labelChangeOf(parsed)
		current := key{change.target, change.label}
		if _, seen := first[current]; !seen {
			first[current] = index
			order = append(order, current)
		}
		last[current] = index
	}
	net := make([]mutation, 0, len(order))
	for _, current := range order {
		opening, _ := labelChangeOf(run[first[current]])
		closing, _ := labelChangeOf(run[last[current]])
		// A first addition means the label was absent before the run, and a
		// first removal that it was present; the last change is its state
		// after the run.
		if opening.added == closing.added {
			net = append(net, run[last[current]])
		}
	}
	return net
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
