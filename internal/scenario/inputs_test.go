package scenario_test

// Admission inputs (F0b, settling the F0a review finding before the
// baseline goldens freeze). A target never digests or renders inputs itself.
// Its coordinator adapter describes each admitted Turn's inputs as a list of
// scenario.Input references built with IssueInput(number),
// PullRequestInput(number, head commit SHA), ReviewInput(GitHub review id),
// and AnswerInput(GitHub comment id of an admitted human answer), and the
// driver renders them as the canonical symbolized list:
//
//   - References are symbolized: "issue #N", "pull_request #N at commit-K",
//     where commits share the transcript's commit-N symbols with the mutation
//     log, and "review-K" and "answer-K", numbered per kind in order of first
//     appearance in the transcript. A rendering never depends on raw SHAs or
//     allocated ids, only on which references are equal.
//   - The list is canonical: Issues by number, then Pull Requests by number
//     and commit symbol, then reviews, then answers, each by symbol number,
//     so the order a coordinator lists its inputs in does not matter.
//   - The transcript renders each admission's list readably, as
//     inputs=[issue #1, pull_request #2 at commit-1, answer-1], and
//     inputs=[] for a Turn without inputs; it is never a hash.
//
// So the legacy coordinator and the configurable coordinator render equal
// admissions exactly when their Turns name the same Issue, Pull Request
// heads, reviews, and answers, and a parity failure shows which input
// differs.

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

var (
	admissionLine   = regexp.MustCompile(`(?m)^  \d+\. profile=\S+ role=\S+ stage=\S+ (.*)$`)
	inputListSyntax = regexp.MustCompile(`^inputs=\[(.*)\]$`)
)

// admissionInputs returns the rendered input list of every admission line in
// transcript, such as "issue #1, pull_request #2 at commit-1", failing unless
// each line ends in inputs=[...].
func admissionInputs(t *testing.T, transcript []byte) []string {
	t.Helper()
	var lists []string
	for _, match := range admissionLine.FindAllSubmatch(transcript, -1) {
		list := inputListSyntax.FindSubmatch(match[1])
		if list == nil {
			t.Fatalf("admission line ends in %q, want inputs=[...]:\n%s", match[1], transcript)
		}
		lists = append(lists, string(list[1]))
	}
	return lists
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
func (target *admittingTarget) Receipts() []scenario.Receipt     { return nil }

// admittingRun starts a Run with readme as the initial README.md, lets
// prepare act on it, and returns the rendered input lists of its transcript,
// whose admissions are inputs(fake GitHub) each.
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
	lists := admissionInputs(t, transcript)
	if len(lists) != len(inputs) {
		t.Fatalf("transcript has %d admission input lists, want one per admission (%d):\n%s", len(lists), len(inputs), transcript)
	}
	return lists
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

func TestAdmissionInputsRenderTheCanonicalSymbolizedList(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(*scenario.Run)
		inputs  []func(*fakegithub.Server) []scenario.Input
		want    []string
	}{
		"Issue alone": {nil, []func(*fakegithub.Server) []scenario.Input{fixed(scenario.IssueInput(1))}, []string{"issue #1"}},
		"no inputs":   {nil, []func(*fakegithub.Server) []scenario.Input{fixed()}, []string{""}},
		"Issue, Pull Request, and answer listed in another order": {nil, []func(*fakegithub.Server) []scenario.Input{
			atDefaultHead(func(head string) []scenario.Input {
				return []scenario.Input{scenario.AnswerInput(9_001), scenario.PullRequestInput(2, head), scenario.IssueInput(1)}
			}),
		}, []string{"issue #1, pull_request #2 at commit-1, answer-1"}},
		"every kind": {nil, []func(*fakegithub.Server) []scenario.Input{
			atDefaultHead(func(head string) []scenario.Input {
				return []scenario.Input{
					scenario.AnswerInput(40), scenario.ReviewInput(31), scenario.PullRequestInput(2, head),
					scenario.ReviewInput(30), scenario.IssueInput(3), scenario.IssueInput(1),
				}
			}),
		}, []string{"issue #1, issue #3, pull_request #2 at commit-1, review-1, review-2, answer-1"}},
		"symbols across admissions": {nil, []func(*fakegithub.Server) []scenario.Input{
			fixed(scenario.IssueInput(1), scenario.ReviewInput(700)),
			fixed(scenario.IssueInput(1), scenario.ReviewInput(5), scenario.ReviewInput(700), scenario.AnswerInput(700)),
		}, []string{"issue #1, review-1", "issue #1, review-1, review-2, answer-1"}},
		"commits shared with the mutation log": {
			func(run *scenario.Run) {
				user := run.User("alice", fakegithub.Write)
				run.PushBranch(user, "feature", map[string]string{"a.txt": "one\n"})
				run.PushBranch(user, "feature", map[string]string{"a.txt": "two\n"})
			},
			[]func(*fakegithub.Server) []scenario.Input{pushedInput(2), pushedInput(1)},
			[]string{"pull_request #2 at commit-2", "pull_request #2 at commit-1"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := admittingRun(t, "repository\n", tc.prepare, tc.inputs...); !slices.Equal(got, tc.want) {
				t.Fatalf("admission inputs = %q, want %q", got, tc.want)
			}
		})
	}
}

// pushedInput returns the input of Pull Request 2 at the nth commit pushed
// to any branch, read from the fake's push deliveries.
func pushedInput(nth int) func(*fakegithub.Server) []scenario.Input {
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

// Phase-two V2 (Q17, Q18): a Stage triggered by an omnigrex_event may take
// the triggering event as an input. A coordinator adapter describes it with
// EventInput(event name, source Stage, revision commit SHA or ""), and the
// driver renders it after every other kind as "event <name> from <Stage>",
// with " at commit-K" for its revision reference, so the provenance of the
// event is visible in the admission and its revision shares the
// transcript's commit symbols.
func TestAdmissionInputsRenderTriggeringEvents(t *testing.T) {
	for name, tc := range map[string]struct {
		inputs []func(*fakegithub.Server) []scenario.Input
		want   []string
	}{
		"an event with its revision after the other kinds": {[]func(*fakegithub.Server) []scenario.Input{
			atDefaultHead(func(head string) []scenario.Input {
				return []scenario.Input{scenario.EventInput("proposal.published", "development", head), scenario.PullRequestInput(2, head), scenario.IssueInput(1)}
			}),
		}, []string{"issue #1, pull_request #2 at commit-1, event proposal.published from development at commit-1"}},
		"an event without a revision": {[]func(*fakegithub.Server) []scenario.Input{
			fixed(scenario.EventInput("build.done", "build", ""), scenario.IssueInput(1)),
		}, []string{"issue #1, event build.done from build"}},
		"events in canonical order": {[]func(*fakegithub.Server) []scenario.Input{
			fixed(scenario.EventInput("b.done", "build", ""), scenario.EventInput("a.done", "check", ""), scenario.EventInput("a.done", "build", "")),
		}, []string{"event a.done from build, event a.done from check, event b.done from build"}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := admittingRun(t, "repository\n", nil, tc.inputs...); !slices.Equal(got, tc.want) {
				t.Fatalf("admission inputs = %q, want %q", got, tc.want)
			}
		})
	}
}

// Phase-two V5 (decision 8): a Turn resumed on a new Participant identity,
// after its Participants' retention was collected, receives the Human
// Handoff record of the interrupted Attempt. A coordinator adapter
// describes it with HandoffInput(Attempt number), and the driver renders it
// after every other kind as "handoff of attempt <number>".
func TestAdmissionInputsRenderHandoffRecords(t *testing.T) {
	got := admittingRun(t, "repository\n", nil, atDefaultHead(func(head string) []scenario.Input {
		return []scenario.Input{scenario.HandoffInput(1), scenario.PullRequestInput(2, head), scenario.IssueInput(1)}
	}))
	if want := []string{"issue #1, pull_request #2 at commit-1, handoff of attempt 1"}; !slices.Equal(got, want) {
		t.Fatalf("admission inputs = %q, want %q", got, want)
	}
}

func TestAdmissionInputsIgnoreRawShasAndInputOrder(t *testing.T) {
	first := admittingRun(t, "first repository\n", nil, atDefaultHead(func(head string) []scenario.Input {
		return []scenario.Input{scenario.IssueInput(1), scenario.PullRequestInput(2, head)}
	}))
	second := admittingRun(t, "second repository\n", nil, atDefaultHead(func(head string) []scenario.Input {
		return []scenario.Input{scenario.PullRequestInput(2, head), scenario.IssueInput(1)}
	}))
	if first[0] != second[0] {
		t.Fatalf("inputs differ for the same references at different raw SHAs and in another order: %q and %q", first[0], second[0])
	}
}

func TestAdmissionInputsNeverRenderRawShas(t *testing.T) {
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

func TestAdmissionInputsDistinguishReferences(t *testing.T) {
	alice := func(run *scenario.Run) fakegithub.User { return run.User("alice", fakegithub.Write) }
	pushTwice := func(run *scenario.Run) {
		user := alice(run)
		run.PushBranch(user, "feature", map[string]string{"a.txt": "one\n"})
		run.PushBranch(user, "feature", map[string]string{"a.txt": "two\n"})
	}

	for name, tc := range map[string]struct {
		prepare     func(*scenario.Run)
		left, right func(*fakegithub.Server) []scenario.Input
	}{
		"other Issue":           {nil, fixed(scenario.IssueInput(1)), fixed(scenario.IssueInput(2))},
		"other Pull Request":    {nil, atDefaultHead(func(h string) []scenario.Input { return []scenario.Input{scenario.PullRequestInput(2, h)} }), atDefaultHead(func(h string) []scenario.Input { return []scenario.Input{scenario.PullRequestInput(3, h)} })},
		"other head commit":     {pushTwice, pushedInput(1), pushedInput(2)},
		"review versus answer":  {nil, fixed(scenario.ReviewInput(7)), fixed(scenario.AnswerInput(7))},
		"another reference":     {nil, fixed(scenario.IssueInput(1)), fixed(scenario.IssueInput(1), scenario.ReviewInput(7))},
		"one review versus two": {nil, fixed(scenario.ReviewInput(7), scenario.ReviewInput(7)), fixed(scenario.ReviewInput(7), scenario.ReviewInput(8))},
	} {
		t.Run(name, func(t *testing.T) {
			lists := admittingRun(t, "repository\n", tc.prepare, tc.left, tc.right)
			if lists[0] == lists[1] {
				t.Fatalf("admissions with different references render alike: %q", lists[0])
			}
		})
	}
}

func TestAdmissionInputsSymbolizeCommitsWithTheMutationLog(t *testing.T) {
	// One push each, of different content: the pushed commits differ in raw
	// SHA but are both the transcript's first commit, so an admission at the
	// pushed head renders equally.
	inputsAtPush := func(content string) string {
		prepare := func(run *scenario.Run) {
			run.PushBranch(run.User("alice", fakegithub.Write), "feature", map[string]string{"a.txt": content})
		}
		return admittingRun(t, "repository\n", prepare, pushedInput(1))[0]
	}
	first, second := inputsAtPush("one\n"), inputsAtPush("two\n")
	if first != second || first != "pull_request #2 at commit-1" {
		t.Fatalf("admissions at the first pushed commit render %q and %q, want pull_request #2 at commit-1 both", first, second)
	}
}

func TestAdmissionInputsSymbolizeReviewAndAnswerIdentities(t *testing.T) {
	// Raw ids do not matter, only which references are equal within one
	// transcript.
	low := admittingRun(t, "repository\n", nil, fixed(scenario.ReviewInput(4_000_001), scenario.AnswerInput(3_000_002)))
	high := admittingRun(t, "repository\n", nil, fixed(scenario.ReviewInput(9), scenario.AnswerInput(11)))
	if low[0] != high[0] || low[0] != "review-1, answer-1" {
		t.Fatalf("inputs render %q and %q, want review-1, answer-1 regardless of raw ids", low[0], high[0])
	}

	// Within one transcript, one id keeps one symbol across admissions, and
	// a new id gets a new symbol.
	same := admittingRun(t, "repository\n", nil, fixed(scenario.ReviewInput(7)), fixed(scenario.ReviewInput(7)))
	if same[0] != same[1] {
		t.Fatalf("two admissions of the same review render differently: %q", same)
	}
	other := admittingRun(t, "repository\n", nil, fixed(scenario.ReviewInput(7)), fixed(scenario.ReviewInput(8)))
	if want := []string{"review-1", "review-2"}; !slices.Equal(other, want) {
		t.Fatalf("admissions of different reviews render %q, want %q", other, want)
	}
}
