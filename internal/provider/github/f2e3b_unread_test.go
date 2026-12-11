package github_test

// Phase-two slice F2e-3b (delta review of F2e-3a): the core passes a typed
// reason for what a checks poll could not read
// (integration.EvaluationRequest.Unread), and the GitHub provider renders
// it in today's words, so the Handoff detail and the timed_out summary stay
// byte-identical. Every expected text below was measured at 33591d5, when
// the core wrote the reason's text itself ("the checks", "the Definition
// snapshot of the Attempt"). A poll with a reason reads nothing from
// GitHub: the provider of this test has no reachable GitHub.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

// checksGate is a Workflow whose ci Stage is a github_checks Stage with a
// one-hour deadline and no timed_out outcome.
const checksGate = `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [issue]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  ci:
    kind: github_checks
    checks: required
    deadline: 60m
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      passed:
        ends_attempt: true
      failed:
        ends_attempt: false
`

func checksDefinition(t *testing.T, content string) definition.Definition {
	t.Helper()
	parsed, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(content))
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

const unreadHead = "1111111111111111111111111111111111111111"

func TestTheProviderRendersTheUnreadReasonsInTodaysWords(t *testing.T) {
	provider, err := githubprovider.New(completeConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	started := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	deadline := started.Add(time.Hour)
	state := json.RawMessage(`{"base_sha":"b","test_merge":"m"}`)
	withTimedOut := strings.Replace(checksGate, "      failed:\n        ends_attempt: false\n", "      failed:\n        ends_attempt: false\n      timed_out:\n        ends_attempt: false\n", 1)
	for _, tc := range []struct {
		name       string
		unread     integration.Unread
		definition string
		now        time.Time
		want       integration.Evaluation
	}{
		{
			name: "the checks, before the deadline", unread: integration.UnreadChecks, definition: checksGate, now: started.Add(10 * time.Minute),
			want: integration.Evaluation{Head: unreadHead, Started: started, State: state, NextPoll: started.Add(10*time.Minute + 15*time.Second)},
		},
		{
			name: "the checks, at the deadline", unread: integration.UnreadChecks, definition: checksGate, now: deadline,
			want: integration.Evaluation{Head: unreadHead, Started: started, State: state, Verdict: "timed_out", Handoff: &integration.Handoff{
				Cause: repository.HandoffChecksTimedOut, Detail: "The selected checks could not be read within 1h0m0s: the read of the checks was unavailable.",
			}},
		},
		{
			name: "the snapshot, at the deadline", unread: integration.UnreadDefinitionSnapshot, definition: checksGate, now: deadline,
			want: integration.Evaluation{Head: unreadHead, Started: started, State: state, Verdict: "timed_out", Handoff: &integration.Handoff{
				Cause: repository.HandoffChecksTimedOut, Detail: "The selected checks could not be read within 1h0m0s: the read of the Definition snapshot of the Attempt was unavailable.",
			}},
		},
		{
			name: "the snapshot, timed_out decided", unread: integration.UnreadDefinitionSnapshot, definition: withTimedOut, now: deadline.Add(time.Minute),
			want: integration.Evaluation{
				Head: unreadHead, Started: started, State: state, Verdict: "timed_out", Outcome: "timed_out",
				Summary: "The selected checks could not be read within 1h0m0s on " + unreadHead + ": the read of the Definition snapshot of the Attempt was unavailable.",
			},
		},
		{
			name: "the checks, timed_out decided", unread: integration.UnreadChecks, definition: withTimedOut, now: deadline,
			want: integration.Evaluation{
				Head: unreadHead, Started: started, State: state, Verdict: "timed_out", Outcome: "timed_out",
				Summary: "The selected checks could not be read within 1h0m0s on " + unreadHead + ": the read of the checks was unavailable.",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := tc.now
			got := provider.Evaluate(context.Background(), integration.EvaluationRequest{
				WorkItem:   integration.WorkItemReference{ID: "work-item-1", Subject: json.RawMessage(`{"not":"read"}`)},
				Definition: checksDefinition(t, tc.definition), Stage: "ci",
				Head: unreadHead, Started: started, Deadline: deadline, State: state,
				Unread: tc.unread, Now: func() time.Time { return now },
			})
			if got.Head != tc.want.Head || !got.Started.Equal(tc.want.Started) || string(got.State) != string(tc.want.State) || got.HeadRead ||
				got.Verdict != tc.want.Verdict || got.Outcome != tc.want.Outcome || got.Summary != tc.want.Summary ||
				!got.NextPoll.Equal(tc.want.NextPoll) || got.Failure != nil {
				t.Errorf("Evaluate() = %+v, want %+v", got, tc.want)
			}
			switch {
			case tc.want.Handoff == nil && got.Handoff != nil:
				t.Errorf("Evaluate() hands off %+v, want no Handoff", *got.Handoff)
			case tc.want.Handoff != nil && (got.Handoff == nil || *got.Handoff != *tc.want.Handoff):
				t.Errorf("Evaluate() Handoff = %+v, want %+v", got.Handoff, *tc.want.Handoff)
			}
		})
	}
}
