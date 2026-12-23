package coordinator_test

// F2e-2 r2 correctness finding 1 (orchestrator decision): the provider
// boundary costs no GitHub read the base did not make. Every human
// occurrence below makes exactly the requests and Developer App credential
// resolutions it made at the base of the slice (c5f1827): the same
// installation lookups, Definition loads, role reads, and label calls,
// measured there with the same harness and recorded here. Their order is
// the implementation's, so the requests compare as sorted lists.
//
// The core evaluates whether an occurrence matches once, and asks for the
// actor's permission only after a subscription matched, or for the resume
// label or a binding; a label is consumed with one DELETE.
//
// F2e-3a (F2e-2 r3 integrity nit 2): read parity covers the provider's
// lookups too, which F2e-3a moves with the reads: every occurrence resolves
// the Omnigrex Apps' bot logins, the Developer and Reviewer Apps' logins,
// and the Reviewer App's credential exactly as often as at b06c474, measured
// there with the same harness and recorded here.
//
// V12 (plan section 3.11, Q31, Q32): the Definitions here declare the
// indicators of the base's default labels, so every projection presents,
// and costs, what it did at the base. The one change is sanctioned by the
// plan's V12 row: a binding no longer lists .omnigrex for the removed
// settings file .omnigrex/github.yaml, which is one read fewer.

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario"
)

// baseReadsWorkflow is the walking skeleton whose development Stage a
// write actor's work:notes label also activates, or reactivates.
const baseReadsWorkflow = `version: 1
states:
  completed: {github_label: omnigrex:completed}
  human_handoff: {github_label: omnigrex:human-handoff}
  waiting_for_input: {github_label: omnigrex:waiting-for-input}
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
      - github_label: work:notes
        actor: write
        reactivates: true
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`

// baseReadsPush is the walking skeleton whose development Stage a push to
// the Change Proposal also activates.
const baseReadsPush = `version: 1
states:
  completed: {github_label: omnigrex:completed}
  human_handoff: {github_label: omnigrex:human-handoff}
  waiting_for_input: {github_label: omnigrex:waiting-for-input}
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
      - github_push: change_proposal
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`

// definitionLoad is the reads of one Definition load at the base: the
// default branch, its head, the Definitions, and the Agent Profiles.
var definitionLoad = []string{
	"GET /repos/acme/widgets",
	"GET /repos/acme/widgets/commits/main",
	"GET /repos/acme/widgets/contents/.omnigrex/team",
	"GET /repos/acme/widgets/contents/.omnigrex/team/developer.md",
	"GET /repos/acme/widgets/contents/.omnigrex/team/reviewer.md",
	"GET /repos/acme/widgets/contents/.omnigrex/workflows",
	"GET /repos/acme/widgets/contents/.omnigrex/workflows/x.yaml",
}

func reads(groups ...[]string) []string {
	var all []string
	for _, group := range groups {
		all = append(all, group...)
	}
	slices.Sort(all)
	return all
}

func TestEveryOccurrenceCostsTheBaseReads(t *testing.T) {
	const credential = "credential acme/widgets"
	label := func(name string) func(h *harness, issue int) (string, string) {
		return func(h *harness, issue int) (string, string) {
			if err := h.github.AddLabel(h.maintainer, issue, name); err != nil {
				h.t.Fatal(err)
			}
			return "issues", "labeled"
		}
	}
	open := func(h *harness) int { return h.openIssue() }
	bound := func(h *harness) int {
		issue := h.openIssue()
		h.bind(issue)
		return issue
	}
	dormant := func(h *harness) int {
		issue := bound(h)
		if err := h.github.CloseIssue(h.maintainer, issue); err != nil {
			h.t.Fatal(err)
		}
		closed := h.lastDelivery("issues", "closed")
		if err := h.complete(h.claim(closed), h.normalized(closed), 1); err != nil {
			h.t.Fatalf("Complete() of the closure error = %v", err)
		}
		return issue
	}
	push := func(h *harness, _ int) (string, string) {
		if _, err := h.github.PushBranch(h.maintainer, "omnigrex/w-1", map[string]string{"greeting.txt": "Hello!\n"}); err != nil {
			h.t.Fatal(err)
		}
		return "push", ""
	}
	for name, tc := range map[string]struct {
		workflow string
		setup    func(h *harness) int
		occur    func(h *harness, issue int) (string, string)
		want     []string
		lookups  []string
	}{
		"an Issue without a Work Item": {setup: open, occur: label("work:notes")},
		"a trigger that matches nothing": {
			workflow: baseReadsWorkflow, setup: bound, occur: label("work:unsubscribed"),
			want:    []string{credential},
			lookups: []string{"apps"},
		},
		"an active Work Item and a matching label": {
			workflow: baseReadsWorkflow, setup: bound, occur: label("work:notes"),
			want: reads([]string{
				credential, "GET /repos/acme/widgets/collaborators/alice/permission", "DELETE /repos/acme/widgets/issues/1/labels/work:notes",
				// The effect of the activation, under its own credential.
				credential, "GET /repos/acme/widgets/issues/1/labels", "POST /repos/acme/widgets/issues/1/labels",
			}),
			lookups: []string{"apps"},
		},
		"a dormant Work Item and a reactivating label": {
			workflow: baseReadsWorkflow, setup: dormant, occur: label("work:notes"),
			want: reads(definitionLoad, []string{
				credential, "GET /repos/acme/widgets/collaborators/alice/permission",
				"GET /repos/acme/widgets/issues/1/comments", "POST /repos/acme/widgets/issues/1/comments",
				"DELETE /repos/acme/widgets/issues/1/labels/work:notes",
			}),
			lookups: []string{"apps", "developer login"},
		},
		"a binding that binds": {
			// The first Turn submission binds the developer Participant,
			// which reads the repository environment at the Attempt's
			// commit (slice V11, LL1, decision 0012): one listing of
			// .omnigrex, and without an environment.yaml no further read
			// (v11_read_parity_test.go).
			setup: open, occur: label("omnigrex:workflow:x"),
			want: reads(definitionLoad, []string{
				"GET /repos/acme/widgets/contents/.omnigrex",
				"GET /repos/acme/widgets/contents/.omnigrex/team",
				"GET /repos/acme/widgets/contents/.omnigrex/team/developer.md",
				"GET /repos/acme/widgets/contents/.omnigrex/team/reviewer.md",
				"GET /repos/acme/widgets/issues/1",
				// The comments that the Issue already has start the Work
				// Item's conversation (UI-Q16).
				"GET /repos/acme/widgets/issues/1/comments",
				"GET /repos/acme/widgets/issues/1/labels",
				"GET /repos/acme/widgets/pulls",
				"GET /repos/acme/widgets/collaborators/alice/permission",
				credential, credential, credential,
			}),
			lookups: []string{"apps", "developer login"},
		},
		"a rejected binding": {
			setup: open, occur: label("omnigrex:workflow:missing"),
			want: reads(definitionLoad, []string{
				credential, "GET /repos/acme/widgets/collaborators/alice/permission", "GET /repos/acme/widgets/issues/1",
				"GET /repos/acme/widgets/issues/1/comments", "POST /repos/acme/widgets/issues/1/comments",
				"DELETE /repos/acme/widgets/issues/1/labels/omnigrex:workflow:missing",
			}),
			lookups: []string{"apps", "developer login"},
		},
		"a push without a Change Proposal": {
			workflow: baseReadsPush, setup: bound, occur: push,
			want:    reads([]string{credential, "GET /repos/acme/widgets/pulls"}),
			lookups: []string{"apps", "developer login"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			// The Reviewer App's credential is configured, so a lookup of it
			// is counted.
			h.config.Provider.ReviewerCredential = func(ctx context.Context, _, _ string, _ int64) (string, error) {
				return appCredentials{harness: h}.token(ctx, scenario.ReviewerApp)
			}
			if tc.workflow != "" {
				h.commitWorkflow(tc.workflow)
			}
			// V13 r1: the coordinator is composed with a telemetry port, as
			// cmd/omnigrex composes it, and its reads stay the base's.
			h.config.Core.Telemetry = &recordingTelemetry{}
			counted := h.counting()
			issue := tc.setup(h)
			event, action := tc.occur(h, issue)
			delivery := h.lastDelivery(event, action)
			counted.reset()
			if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
				t.Fatalf("Complete() error = %v", err)
			}
			got := counted.all()
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Errorf("GitHub requests and credential resolutions:\n  %s\nwant exactly the base's:\n  %s", strings.Join(got, "\n  "), strings.Join(tc.want, "\n  "))
			}
			lookups := counted.allLookups()
			slices.Sort(lookups)
			if !slices.Equal(lookups, tc.lookups) {
				t.Errorf("App login and Reviewer credential lookups:\n  %s\nwant exactly the base's:\n  %s", strings.Join(lookups, "\n  "), strings.Join(tc.lookups, "\n  "))
			}
		})
	}
}
