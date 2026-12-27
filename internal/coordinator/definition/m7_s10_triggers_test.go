package definition_test

import "testing"

// A github_checks Stage on the default branch needs no Change Proposal, but
// the rule that only agent Stages' events activate it still holds (plan
// section 3.14): workflow.started and human triggers are refused, while the
// on_start and on_limit_exhausted events of an agent Stage, like its
// outcomes' events, may activate it.
func TestDefaultBranchChecksTakeOnlyAgentStagesEvents(t *testing.T) {
	const anchor = "    triggers:\n      - omnigrex_event: work.resolved\n"
	withTrigger := func(trigger string) string {
		return v3Replace(t, defaultBranchGate, anchor, anchor+trigger)
	}
	wantRefused(t, map[string]struct{ content, want string }{
		"workflow.started":  {content: withTrigger("      - omnigrex_event: workflow.started\n"), want: "built-in trigger workflow.started"},
		"a label trigger":   {content: withTrigger("      - github_label: work:verify\n"), want: "github_label trigger work:verify"},
		"a command trigger": {content: withTrigger("      - omnigrex_action: verify\n        description: Runs it.\n"), want: "omnigrex_action trigger verify"},
		"a push trigger":    {content: withTrigger("      - github_push: change_proposal\n"), want: "github_push trigger"},
	})
	wantAllAccepted(t, map[string]string{
		"an agent Stage's on_start event": v3Replace(t, withTrigger("      - omnigrex_event: delivery.started\n"),
			"    profile: developer\n", "    profile: developer\n    on_start: [{ omnigrex_event: delivery.started }]\n"),
		"an agent Stage's on_limit_exhausted event": v3Replace(t, withTrigger("      - omnigrex_event: delivery.exhausted\n"),
			"    profile: developer\n", "    profile: developer\n    on_limit_exhausted:\n      - omnigrex_event: delivery.exhausted\n"),
	})
}
