package definition_test

// M7 slice S10 (plan docs/plans/m7-dispatcher.md, section 3.14; M7-Q66,
// Q75, Q76): what a Workflow Definition may declare for a github_checks
// Stage that evaluates the checks of the default branch's head instead of
// the Change Proposal's. The tests are written from the plan before the
// implementation.
//
//   - on: default_branch is the one value of on (M7-Q66). Such a Stage
//     needs no Change Proposal, so an event of an agent Stage whose outcome
//     verifies no Change Proposal head, such as a done outcome, may
//     activate it; the rule that only budgeted Stages' events activate it
//     still holds; and its outcomes' events provide the event input but no
//     change_proposal input (plan section 3.14).
//   - Only with on: default_branch may it set checks: all (M7-Q75).
//   - Only with on: default_branch may its deadline reach 6h; without it
//     the deadline stays at most 2h (M7-Q76).

import (
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

// defaultBranchGate is the end of the milestone template (plan section
// 3.11) on a Workflow of its own: delivery's resolved outcome, of kind done
// and so verifying no Change Proposal head, starts main_checks, which
// waits for every check of the default branch's head for at most 4h; its
// passed, failed, and timed_out outcomes all start acceptance, which takes
// the result through its event input.
const defaultBranchGate = `version: 1
stages:
  delivery:
    profile: developer
    instructions: Deliver the Issue and declare resolved once every part of it has merged.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      resolved:
        kind: done
        actions:
          - omnigrex_event: work.resolved
  main_checks:
    kind: github_checks
    on: default_branch
    checks: all
    deadline: 4h
    triggers:
      - omnigrex_event: work.resolved
    outcomes:
      passed:
        actions:
          - omnigrex_event: main.passed
      failed:
        actions:
          - omnigrex_event: main.failed
      timed_out:
        actions:
          - omnigrex_event: main.timed_out
  acceptance:
    profile: reviewer
    instructions: Check the default branch against the plan; report failing or unfinished checks as gaps.
    inputs: [work_item, event]
    triggers:
      - omnigrex_event: main.passed
      - omnigrex_event: main.failed
      - omnigrex_event: main.timed_out
    outcomes:
      accepted:
        kind: done
        ends_attempt: true
`

// wantAllAccepted checks that each Definition parses.
func wantAllAccepted(t *testing.T, contents map[string]string) {
	t.Helper()
	for name, content := range contents {
		wantAccepted(t, name, content)
	}
}

// wantRefused checks that each Definition is invalid with an error that
// names want.
func wantRefused(t *testing.T, cases map[string]struct{ content, want string }) {
	t.Helper()
	for name, refused := range cases {
		_, err := definition.Parse(definitionX, []byte(refused.content))
		wantInvalid(t, name, err)
		if err != nil && !strings.Contains(err.Error(), refused.want) {
			t.Errorf("%s: error = %v, want it to name %q", name, err, refused.want)
		}
	}
}

// default-branch-checks-pass, as a Definition declares it: a github_checks
// Stage with on: default_branch needs no Change Proposal, so delivery's
// done outcome activates it; its passed, failed, and timed_out outcomes
// start acceptance with the event input; and any check selection applies
// to the default branch's head (M7-Q66, plan section 3.14).
func TestDefaultBranchChecksPass(t *testing.T) {
	parsed, err := definition.Parse(definitionX, []byte(defaultBranchGate))
	if err != nil {
		t.Fatalf("Parse() error = %v, want the default-branch gate accepted\n%s", err, defaultBranchGate)
	}
	if activated, found := parsed.Activated("work.resolved"); !found || activated.Name() != "main_checks" {
		t.Errorf("Activated(work.resolved) = %q, %t, want main_checks", activated.Name(), found)
	}
	for _, event := range []string{"main.passed", "main.failed", "main.timed_out"} {
		if activated, found := parsed.Activated(event); !found || activated.Name() != "acceptance" {
			t.Errorf("Activated(%s) = %q, %t, want acceptance", event, activated.Name(), found)
		}
	}
	wantAllAccepted(t, map[string]string{
		"the required checks of the default branch": v3Replace(t, defaultBranchGate, "    checks: all\n", "    checks: required\n"),
		"explicit checks": v3Replace(t, defaultBranchGate, "    checks: all\n",
			"    checks:\n      - name: deploy-smoke\n      - { name: Website check, source: status }\n"),
		"no timed_out outcome": v3Replace(t, v3Replace(t, defaultBranchGate,
			"      timed_out:\n        actions:\n          - omnigrex_event: main.timed_out\n", ""),
			"      - omnigrex_event: main.timed_out\n", ""),
		"an optional change_proposal input": v3Replace(t, defaultBranchGate, "    inputs: [work_item, event]\n", "    inputs: [work_item, event, {change_proposal: {optional: true}}]\n"),
	})
	wantRefused(t, map[string]struct{ content, want string }{
		"an unknown on": {
			content: v3Replace(t, defaultBranchGate, "    on: default_branch\n", "    on: release\n"),
			want:    "release",
		},
		// Its events provide no change_proposal input (plan section 3.14).
		"a change_proposal input after it": {
			content: v3Replace(t, defaultBranchGate, "    inputs: [work_item, event]\n", "    inputs: [work_item, change_proposal, event]\n"),
			want:    "change_proposal",
		},
		// Only a budgeted Stage's event may still activate it.
		"its own outcome re-triggering it": {
			content: v3Replace(t, defaultBranchGate, "          - omnigrex_event: main.failed\n",
				"          - omnigrex_event: main.failed\n          - omnigrex_event: work.resolved\n"),
			want: "budget",
		},
	})
}

// checks-all-waits-for-every-suite, as a Definition declares it: checks:
// all is a selection only a github_checks Stage with on: default_branch may
// set (M7-Q75).
func TestChecksAllWaitsForEverySuite(t *testing.T) {
	wantAllAccepted(t, map[string]string{
		"checks: all on the default branch":                   defaultBranchGate,
		"checks: all on the default branch with a short wait": v3Replace(t, defaultBranchGate, "    deadline: 4h\n", "    deadline: 10m\n"),
	})
	wantRefused(t, map[string]struct{ content, want string }{
		"checks: all on the Change Proposal": {content: withSelection(t, "    checks: all\n"), want: "checks"},
	})
}

// default-branch-deadline-allows-six-hours, as a Definition declares it:
// with on: default_branch a github_checks deadline may reach 6h, and no
// further; without it the deadline stays at most 2h (M7-Q76).
func TestDefaultBranchDeadlineAllowsSixHours(t *testing.T) {
	onDefaultBranch := func(deadline string) string {
		return v3Replace(t, defaultBranchGate, "    deadline: 4h\n", "    deadline: "+deadline+"\n")
	}
	wantAllAccepted(t, map[string]string{
		"the template's 4h":    defaultBranchGate,
		"6h":                   onDefaultBranch("6h"),
		"just under 6h":        onDefaultBranch("5h59m59s"),
		"just over 2h":         onDefaultBranch("2h0m1s"),
		"a compound deadline":  onDefaultBranch("5h30m"),
		"the shortest, 1s":     onDefaultBranch("1s"),
		"6h in minutes":        onDefaultBranch("360m"),
		"the longest required": v3Replace(t, onDefaultBranch("6h"), "    checks: all\n", "    checks: required\n"),
	})
	wantRefused(t, map[string]struct{ content, want string }{
		"over 6h on the default branch":       {content: onDefaultBranch("6h0m1s"), want: "deadline"},
		"7h on the default branch":            {content: onDefaultBranch("7h"), want: "deadline"},
		"a day on the default branch":         {content: onDefaultBranch("24h"), want: "deadline"},
		"4h on the Change Proposal":           {content: withDeadline(t, "    deadline: 4h\n"), want: "deadline"},
		"6h on the Change Proposal":           {content: withDeadline(t, "    deadline: 6h\n"), want: "deadline"},
		"just over 2h on the Change Proposal": {content: withDeadline(t, "    deadline: 2h0m1s\n"), want: "deadline"},
	})
}
