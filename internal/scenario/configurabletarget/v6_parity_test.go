package configurabletarget_test

// Phase-two V6: the transcripts of clarification-round-trip and
// non-user-comment-not-an-answer.
//
// V6 reaches the round trip with one development Stage whose Developer asks
// through request_clarification and declares needs_input; the maintainer's
// answer ends the wait, and the same activation continues in the same Agent
// Session with the answer, publishes, and declares published, which ends the
// Attempt. The development Stage's status indicator reproduces the legacy
// omnigrex:developing, the question and the receipt are the clarification
// adapter's Omnigrex comments, and the waiting projection reproduces the
// legacy omnigrex:waiting-for-input (decision 0069).

import (
	"slices"
	"testing"
)

// v6ClarificationRoundTrip is the transcript V6 specifies for
// clarification-round-trip after baseline.Normalize.
const v6ClarificationRoundTrip = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:workflow:x"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class="omnigrex"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-input"
  6. alice POST /repos/acme/widgets/issues/1/comments class="unmarked"
  7. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class="omnigrex"
  8. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:waiting-for-input labels="omnigrex:waiting-for-input"
  9. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/w-1 after="commit-1" before="none" branch="omnigrex/w-1"
  10. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/w-1"
  11. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  12. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:completed"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
  2. profile=developer role=DEVELOPER stage=development inputs=[issue #1, answer-1]
issues:
  #1 open labels=["omnigrex:completed" "omnigrex:workflow:x"]
    comment omnigrex-developer[bot] omnigrex
    comment alice unmarked
    comment omnigrex-developer[bot] omnigrex
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/w-1@commit-1 base=main labels=[]
check runs:
  (none)
`

// v6NonUserCommentNotAnAnswer is the transcript V6 specifies for
// non-user-comment-not-an-answer after baseline.Normalize: the bot's answer
// command is no answer, so nothing responds to it and the activation keeps
// waiting with its Stage status label and its waiting projection.
const v6NonUserCommentNotAnAnswer = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:workflow:x"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class="omnigrex"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:waiting-for-input"
  6. ci-helper[bot] POST /repos/acme/widgets/issues/1/comments class="unmarked"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
issues:
  #1 open labels=["omnigrex:developing" "omnigrex:waiting-for-input" "omnigrex:workflow:x"]
    comment omnigrex-developer[bot] omnigrex
    comment ci-helper[bot] unmarked
pull requests:
  (none)
check runs:
  (none)
`

// v6Scoped is transcript normalized, with the order of Omnigrex label changes relative to
// each other and to Omnigrex comments canonical (DIVERGENCES entry 6).
func v6Scoped(t *testing.T, transcript []byte) []byte {
	t.Helper()
	parts := normalizedParts(t, transcript)
	for start := 0; start < len(parts.mutations); {
		end := start
		for end < len(parts.mutations) && (isOmnigrexLabelChange(parts.mutations[end]) || isOmnigrexComment(parts.mutations[end])) {
			end++
		}
		run := parts.mutations[start:end]
		var comments, labels []string
		for _, entry := range run {
			if isOmnigrexComment(entry) {
				comments = append(comments, entry)
			} else {
				labels = append(labels, entry)
			}
		}
		slices.Sort(labels)
		copy(run, append(comments, labels...))
		start = max(end, start+1)
	}
	return parts.render()
}
