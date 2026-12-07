package baseline

import (
	"bytes"
	"fmt"
	"regexp"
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

var (
	// omnigrexClass matches the omnigrex marker class among a mutation's
	// details.
	omnigrexClass = regexp.MustCompile(`(^| )class="omnigrex"( |$)`)
	// omnigrexApp matches the bot account of an Omnigrex App.
	omnigrexApp = regexp.MustCompile(`^omnigrex-[a-z0-9-]+\[bot\]$`)
)

// commentEdit matches an Omnigrex App's edit of an Omnigrex-class comment on
// an Issue or Pull Request: the editor must be an Omnigrex App and the
// edited comment must keep the omnigrex marker. An edit by a human or by
// another App stays, even of a comment that keeps an Omnigrex marker, and
// so does an Omnigrex App's edit of an unmarked comment.
func commentEdit(parsed mutation) bool {
	return parsed.method == "PATCH" && strings.HasSuffix(parsed.path, "/issues/comments") &&
		omnigrexApp.MatchString(parsed.actor) && omnigrexClass.MatchString(parsed.details)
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
