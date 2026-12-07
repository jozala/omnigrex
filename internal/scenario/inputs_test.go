package scenario_test

// The admission input digest (F0b, settling the F0a review finding before
// the baseline goldens freeze). A target no longer computes an input digest
// itself. Its coordinator adapter describes each admitted Turn's inputs as a
// list of scenario.Input references built with IssueInput(number),
// PullRequestInput(number, head commit SHA), ReviewInput(GitHub review id),
// and AnswerInput(GitHub comment id of an admitted human answer), and the
// driver defines the digest over them:
//
//   - References are symbolized: commits share the transcript's commit-N
//     symbols with the mutation log, and review and answer ids get their own
//     symbols in order of first appearance in the transcript, so a digest
//     never depends on raw SHAs or allocated ids, only on which references
//     are equal.
//   - The symbolized list is canonical: the order a coordinator lists its
//     inputs in does not matter.
//   - The transcript renders each admission's digest as input=<64 lowercase
//     hex digits>, the SHA-256 of the canonical symbolized list; the digest
//     is never a hash of rendered prompt text.
//
// So the legacy coordinator and the configurable coordinator produce equal
// digests exactly when their Turns name the same Issue, Pull Request heads,
// reviews, and answers.

import (
	"encoding/json"
	"net/http"
	"regexp"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

var inputDigestPattern = regexp.MustCompile(`input=(\S*)`)

// inputDigests returns the input digest of every admission line in
// transcript, failing unless each is 64 lowercase hex digits.
func inputDigests(t *testing.T, transcript []byte) []string {
	t.Helper()
	var digests []string
	for _, match := range inputDigestPattern.FindAllSubmatch(transcript, -1) {
		digest := string(match[1])
		if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(digest) {
			t.Fatalf("input digest %q is not 64 lowercase hex digits:\n%s", digest, transcript)
		}
		digests = append(digests, digest)
	}
	return digests
}

// admittingTarget accepts every webhook and admits the Turns its admissions
// function describes from the Run's fake GitHub.
type admittingTarget struct {
	environment scenario.Environment
	admissions  func(*fakegithub.Server) []scenario.Admission
}

func (target *admittingTarget) Webhooks() http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) { response.WriteHeader(http.StatusAccepted) })
}
func (target *admittingTarget) Workers() []scenario.Worker { return nil }
func (target *admittingTarget) Admissions() []scenario.Admission {
	return target.admissions(target.environment.GitHub)
}
func (target *admittingTarget) AdvanceClock(time.Duration) error { return nil }
func (target *admittingTarget) Close() error                     { return nil }

// admittingRun starts a Run with readme as the initial README.md, lets
// prepare act on it, and returns the input digests of its transcript, whose
// admissions are inputs(fake GitHub) each.
func admittingRun(t *testing.T, readme string, prepare func(*scenario.Run), inputs ...func(*fakegithub.Server) []scenario.Input) []string {
	t.Helper()
	run := scenario.New(t, scenario.Config{
		Files: map[string]string{"README.md": readme},
		Target: func(environment scenario.Environment) (scenario.Target, error) {
			return &admittingTarget{environment: environment, admissions: func(github *fakegithub.Server) []scenario.Admission {
				admissions := make([]scenario.Admission, 0, len(inputs))
				for _, describe := range inputs {
					admissions = append(admissions, scenario.Admission{Profile: "developer", Role: "DEVELOPER", Stage: "development", Inputs: describe(github)})
				}
				return admissions
			}}, nil
		},
	})
	if prepare != nil {
		prepare(run)
	}
	run.Step()
	transcript := run.Transcript()
	digests := inputDigests(t, transcript)
	if len(digests) != len(inputs) {
		t.Fatalf("transcript has %d input digests, want one per admission (%d):\n%s", len(digests), len(inputs), transcript)
	}
	return digests
}

// pushedHead is the commit a push delivery moved its branch to, or "" when
// the payload has none.
func pushedHead(delivery fakegithub.Delivery) string {
	var payload struct {
		After string `json:"after"`
	}
	_ = json.Unmarshal(delivery.Payload, &payload)
	return payload.After
}

func fixed(inputs ...scenario.Input) func(*fakegithub.Server) []scenario.Input {
	return func(*fakegithub.Server) []scenario.Input { return inputs }
}

func atDefaultHead(build func(head string) []scenario.Input) func(*fakegithub.Server) []scenario.Input {
	return func(github *fakegithub.Server) []scenario.Input { return build(github.DefaultBranchHead()) }
}

func TestInputDigestIgnoresRawShasAndInputOrder(t *testing.T) {
	first := admittingRun(t, "first repository\n", nil, atDefaultHead(func(head string) []scenario.Input {
		return []scenario.Input{scenario.IssueInput(1), scenario.PullRequestInput(2, head)}
	}))
	second := admittingRun(t, "second repository\n", nil, atDefaultHead(func(head string) []scenario.Input {
		return []scenario.Input{scenario.PullRequestInput(2, head), scenario.IssueInput(1)}
	}))
	if first[0] != second[0] {
		t.Fatalf("digests differ for the same references at different raw SHAs and in another order: %s and %s", first[0], second[0])
	}
}

func TestInputDigestNeverRendersRawShas(t *testing.T) {
	var head string
	run := scenario.New(t, scenario.Config{
		Files: map[string]string{"README.md": "repository\n"},
		Target: func(environment scenario.Environment) (scenario.Target, error) {
			return &admittingTarget{environment: environment, admissions: func(github *fakegithub.Server) []scenario.Admission {
				head = github.DefaultBranchHead()
				return []scenario.Admission{{Profile: "developer", Role: "DEVELOPER", Stage: "development", Inputs: []scenario.Input{scenario.PullRequestInput(2, head)}}}
			}}, nil
		},
	})
	transcript := run.Transcript()
	if head == "" || regexp.MustCompile(head).Match(transcript) {
		t.Fatalf("transcript names the raw head SHA %q:\n%s", head, transcript)
	}
}

func TestInputDigestDistinguishesReferences(t *testing.T) {
	alice := func(run *scenario.Run) fakegithub.User { return run.User("alice", fakegithub.Write) }
	pushTwice := func(run *scenario.Run) {
		user := alice(run)
		run.PushBranch(user, "feature", map[string]string{"a.txt": "one\n"})
		run.PushBranch(user, "feature", map[string]string{"a.txt": "two\n"})
	}
	// pushed returns the input of Pull Request 2 at the nth commit pushed to
	// the feature branch, read from the fake's push deliveries.
	pushed := func(nth int) func(*fakegithub.Server) []scenario.Input {
		return func(github *fakegithub.Server) []scenario.Input {
			seen := 0
			for _, delivery := range github.Deliveries() {
				if delivery.Event != "push" {
					continue
				}
				seen++
				if seen == nth {
					return []scenario.Input{scenario.PullRequestInput(2, pushedHead(delivery))}
				}
			}
			return nil
		}
	}

	for name, tc := range map[string]struct {
		prepare     func(*scenario.Run)
		left, right func(*fakegithub.Server) []scenario.Input
	}{
		"other Issue":           {nil, fixed(scenario.IssueInput(1)), fixed(scenario.IssueInput(2))},
		"other Pull Request":    {nil, atDefaultHead(func(h string) []scenario.Input { return []scenario.Input{scenario.PullRequestInput(2, h)} }), atDefaultHead(func(h string) []scenario.Input { return []scenario.Input{scenario.PullRequestInput(3, h)} })},
		"other head commit":     {pushTwice, pushed(1), pushed(2)},
		"review versus answer":  {nil, fixed(scenario.ReviewInput(7)), fixed(scenario.AnswerInput(7))},
		"another reference":     {nil, fixed(scenario.IssueInput(1)), fixed(scenario.IssueInput(1), scenario.ReviewInput(7))},
		"one review versus two": {nil, fixed(scenario.ReviewInput(7), scenario.ReviewInput(7)), fixed(scenario.ReviewInput(7), scenario.ReviewInput(8))},
	} {
		t.Run(name, func(t *testing.T) {
			digests := admittingRun(t, "repository\n", tc.prepare, tc.left, tc.right)
			if digests[0] == digests[1] {
				t.Fatalf("admissions with different references share digest %s", digests[0])
			}
		})
	}
}

func TestInputDigestSymbolizesCommitsWithTheMutationLog(t *testing.T) {
	// One push each, of different content: the pushed commits differ in raw
	// SHA but are both the transcript's first commit, so an admission at the
	// pushed head digests equally.
	digestAtPush := func(content string) string {
		prepare := func(run *scenario.Run) {
			run.PushBranch(run.User("alice", fakegithub.Write), "feature", map[string]string{"a.txt": content})
		}
		return admittingRun(t, "repository\n", prepare, func(github *fakegithub.Server) []scenario.Input {
			for _, delivery := range github.Deliveries() {
				if delivery.Event == "push" {
					return []scenario.Input{scenario.PullRequestInput(2, pushedHead(delivery))}
				}
			}
			return nil
		})[0]
	}
	if first, second := digestAtPush("one\n"), digestAtPush("two\n"); first != second {
		t.Fatalf("admissions at the first pushed commit digest differently across runs: %s and %s", first, second)
	}
}

func TestInputDigestSymbolizesReviewAndAnswerIdentities(t *testing.T) {
	// Raw ids do not matter, only which references are equal within one
	// transcript.
	low := admittingRun(t, "repository\n", nil, fixed(scenario.ReviewInput(4_000_001), scenario.AnswerInput(3_000_002)))
	high := admittingRun(t, "repository\n", nil, fixed(scenario.ReviewInput(9), scenario.AnswerInput(11)))
	if low[0] != high[0] {
		t.Fatalf("digests depend on raw review and answer ids: %s and %s", low[0], high[0])
	}

	// Within one transcript, one id keeps one symbol across admissions, and
	// a new id gets a new symbol.
	same := admittingRun(t, "repository\n", nil, fixed(scenario.ReviewInput(7)), fixed(scenario.ReviewInput(7)))
	if same[0] != same[1] {
		t.Fatalf("two admissions of the same review digest differently: %v", same)
	}
	other := admittingRun(t, "repository\n", nil, fixed(scenario.ReviewInput(7)), fixed(scenario.ReviewInput(8)))
	if other[0] == other[1] {
		t.Fatalf("admissions of different reviews share digest %s", other[0])
	}
}
