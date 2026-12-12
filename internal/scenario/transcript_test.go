package scenario_test

// The canonical transcript names commits symbolically, never by their hex
// SHAs, and keeps their meaning: one commit has one symbol wherever it
// appears (Pull Request heads, review commits, check runs, check-run
// mutation details, and push before and after), different commits have
// different symbols, and an unrelated earlier commit does not blur these
// relations.

import (
	"bufio"
	"bytes"
	"context"
	"regexp"
	"strconv"
	"strings"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

var (
	hexSHA          = regexp.MustCompile(`[0-9a-f]{40}`)
	mutationLine    = regexp.MustCompile(`^\s+\d+\. (\S+) (\S+) (\S+)(.*)$`)
	detailPair      = regexp.MustCompile(` (\w+)=("(?:[^"\\]|\\.)*")`)
	pullRequestLine = regexp.MustCompile(`^\s+#\d+ \S+ author=\S+ head=([^@\s]+)@(\S+) base=`)
	reviewLine      = regexp.MustCompile(`^\s+review (\S+) (\S+) (\S+)$`)
	checkRunLine    = regexp.MustCompile(`^\s+(\S+) ("(?:[^"\\]|\\.)*") (\S+)`)
)

// renderedCommits are the commit references a transcript renders.
type renderedCommits struct {
	pushes       []map[string]string // Details of PUSH lines in order
	pullHeads    map[string]string   // head ref -> rendered commit
	reviews      []string            // rendered review commits in order
	checkRuns    map[string]string   // check name -> rendered head commit
	checkDetails map[string]string   // check name -> rendered head_sha detail of its last mutation
	pullRequests int
}

func parseCommits(t *testing.T, transcript []byte) renderedCommits {
	t.Helper()
	parsed := renderedCommits{pullHeads: map[string]string{}, checkRuns: map[string]string{}, checkDetails: map[string]string{}}
	section := ""
	scanner := bufio.NewScanner(bytes.NewReader(transcript))
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, " ") {
			section = strings.TrimSuffix(line, ":")
			continue
		}
		switch section {
		case "mutations":
			match := mutationLine.FindStringSubmatch(line)
			if match == nil {
				continue
			}
			details := map[string]string{}
			for _, pair := range detailPair.FindAllStringSubmatch(match[4], -1) {
				value, err := strconv.Unquote(pair[2])
				if err != nil {
					t.Fatalf("unquote detail %s in %q: %v", pair[1], line, err)
				}
				details[pair[1]] = value
			}
			switch {
			case match[2] == "PUSH":
				parsed.pushes = append(parsed.pushes, details)
			case strings.HasSuffix(match[3], "/check-runs"):
				parsed.checkDetails[details["name"]] = details["head_sha"]
			}
		case "pull requests":
			if match := pullRequestLine.FindStringSubmatch(line); match != nil {
				parsed.pullHeads[match[1]] = match[2]
				parsed.pullRequests++
			} else if match := reviewLine.FindStringSubmatch(line); match != nil {
				parsed.reviews = append(parsed.reviews, match[3])
			}
		case "check runs":
			if match := checkRunLine.FindStringSubmatch(line); match != nil {
				name, err := strconv.Unquote(match[2])
				if err != nil {
					t.Fatal(err)
				}
				parsed.checkRuns[name] = match[1]
			}
		}
	}
	return parsed
}

// commitScenario pushes a feature branch twice around a Pull Request, its
// review, and a check run of each head. With unrelated it first pushes an
// unrelated branch. It returns the Run and the raw SHAs of the default-branch
// head and both feature heads.
func commitScenario(t *testing.T, unrelated bool) (*scenario.Run, []string) {
	t.Helper()
	var stub *stubTarget
	run := scenario.New(t, scenario.Config{Target: recordingStub(&stub), Files: map[string]string{"README.md": "widgets\n"}})
	alice := run.User("alice", fakegithub.Write)
	bob := run.User("bob", fakegithub.Write)
	issue := run.OpenIssue(alice, "Widgets", "Please add widgets.")
	base := run.GitHub().DefaultBranchHead()
	if unrelated {
		run.PushBranch(alice, "scratch", map[string]string{"scratch.txt": "unrelated\n"})
	}
	first := run.PushBranch(alice, "feature/widgets", map[string]string{"widgets.go": "package widgets // v1\n"})
	client, token := developerClient(t, run)
	opened, err := client.OpenPullRequest(context.Background(), token, scenario.Owner, scenario.Repository, githubapi.OpenPullRequestRequest{
		Title: "Widgets", Body: "Adds widgets.", Head: "feature/widgets", Base: "main", IssueNumber: issue,
	})
	if err != nil {
		t.Fatalf("OpenPullRequest() error = %v", err)
	}
	run.SubmitReview(bob, opened.Number, githubapi.ReviewApprove, "Looks good.")
	run.SetCheckRun(first, "ci/first", "completed", "success")
	second := run.PushBranch(alice, "feature/widgets", map[string]string{"widgets.go": "package widgets // v2\n"})
	run.SetCheckRun(second, "ci/second", "completed", "success")
	run.Step()
	return run, []string{base, first, second}
}

func TestTranscriptRendersCommitsSymbolicallyAndKeepsTheirMeaning(t *testing.T) {
	for _, unrelated := range []bool{false, true} {
		run, raw := commitScenario(t, unrelated)
		transcript := run.Transcript()
		if found := hexSHA.Find(transcript); found != nil {
			t.Fatalf("unrelated=%t: transcript renders the hex SHA %s:\n%s", unrelated, found, transcript)
		}
		for _, sha := range raw {
			if bytes.Contains(transcript, []byte(sha[:7])) {
				t.Fatalf("unrelated=%t: transcript renders an abbreviation of %s:\n%s", unrelated, sha, transcript)
			}
		}

		parsed := parseCommits(t, transcript)
		var feature []map[string]string
		for _, push := range parsed.pushes {
			if push["branch"] == "feature/widgets" {
				feature = append(feature, push)
			}
		}
		if len(feature) != 2 {
			t.Fatalf("unrelated=%t: PUSH lines of feature/widgets = %+v, want two with branch details:\n%s", unrelated, parsed.pushes, transcript)
		}
		created, synchronized := feature[0], feature[1]
		first, second := created["after"], synchronized["after"]
		switch {
		case first == "" || second == "" || created["before"] == "" || synchronized["before"] == "":
			t.Fatalf("unrelated=%t: feature pushes %+v lack before or after:\n%s", unrelated, feature, transcript)
		case first == second:
			t.Fatalf("unrelated=%t: different heads share the symbol %q:\n%s", unrelated, first, transcript)
		case synchronized["before"] != first:
			t.Fatalf("unrelated=%t: second push before = %q, want the first head %q:\n%s", unrelated, synchronized["before"], first, transcript)
		case created["before"] == first || created["before"] == second:
			t.Fatalf("unrelated=%t: the branch creation's before %q names a pushed head:\n%s", unrelated, created["before"], transcript)
		}

		if parsed.pullRequests != 1 || parsed.pullHeads["feature/widgets"] != second {
			t.Fatalf("unrelated=%t: Pull Request heads = %v, want feature/widgets at %q:\n%s", unrelated, parsed.pullHeads, second, transcript)
		}
		if len(parsed.reviews) != 1 || parsed.reviews[0] != first {
			t.Fatalf("unrelated=%t: review commits = %v, want the first head %q:\n%s", unrelated, parsed.reviews, first, transcript)
		}
		if parsed.checkRuns["ci/first"] != first || parsed.checkRuns["ci/second"] != second {
			t.Fatalf("unrelated=%t: check runs = %v, want ci/first at %q and ci/second at %q:\n%s", unrelated, parsed.checkRuns, first, second, transcript)
		}
		if parsed.checkDetails["ci/first"] != first || parsed.checkDetails["ci/second"] != second {
			t.Fatalf("unrelated=%t: check-run mutation head_sha details = %v, want %q and %q:\n%s", unrelated, parsed.checkDetails, first, second, transcript)
		}
		if unrelated {
			if len(parsed.pushes) != 3 || parsed.pushes[0]["branch"] != "scratch" || parsed.pushes[0]["after"] == first || parsed.pushes[0]["after"] == second {
				t.Fatalf("the unrelated push %+v is not told apart from the feature heads:\n%s", parsed.pushes, transcript)
			}
		}
	}
}

func TestPushMutationsCarryTheirBranchAndHeads(t *testing.T) {
	run, raw := commitScenario(t, false)
	var pushes []fakegithub.Mutation
	for _, mutation := range run.Effects().Mutations {
		if mutation.Method == "PUSH" {
			pushes = append(pushes, mutation)
		}
	}
	if len(pushes) != 2 {
		t.Fatalf("PUSH mutations = %+v, want the two feature pushes", pushes)
	}
	for index, push := range pushes {
		if push.Actor != "alice" || push.Path != repositoryPath("/git/refs/heads/feature/widgets") || push.Details["branch"] != "feature/widgets" {
			t.Fatalf("PUSH mutation %d = %+v, want alice's push with branch feature/widgets", index+1, push)
		}
		if push.Details["before"] == "" || push.Details["after"] == "" || push.Details["before"] == push.Details["after"] {
			t.Fatalf("PUSH mutation %d = %+v, want distinct before and after", index+1, push)
		}
	}
	if pushes[1].Details["before"] != pushes[0].Details["after"] {
		t.Fatalf("PUSH mutations = %+v, want the second to start at the first's head", pushes)
	}
	if pushes[0].Details["after"] == raw[0] {
		t.Fatalf("PUSH mutation %+v names the default-branch head as the first feature head", pushes[0])
	}
}
