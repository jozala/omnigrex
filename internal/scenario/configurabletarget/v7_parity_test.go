package configurabletarget_test

// Phase-two V7: closure-mid-activity, blocked-outcome-handoff, and
// infra-retry-limit, compared with their legacy goldens under the reviewed
// scope rules of V7, as V3's baselines are in v3_parity_test.go.
//
// V7 reaches the three with V3's change loop (v3Setup: v3Workflow, whose
// development Stage shows omnigrex:developing and whose on_handoff comment
// is the legacy Human Handoff comment on the Issue, and v3Settings, which
// names Human Handoff omnigrex:needs-human):
//
//   - closure-mid-activity: the maintainer closes the Issue while the
//     Developer's Turn is live, after it opened the Change Proposal. The
//     closure cancels the Attempt and stops the Turn before its hand-off, so
//     no review starts, and the projection removes omnigrex:developing. The
//     Change Proposal stays open (DIVERGENCES entry 10), and v3Workflow has
//     no on_cancel hook, so nothing is posted.
//   - blocked-outcome-handoff: v7BlockedWorkflow adds blocked: { kind:
//     blocked } to the development Stage. The Developer declares it, which
//     moves the Work Item to Human Handoff with cause BLOCKED: the
//     on_handoff comment is posted and omnigrex:needs-human replaces
//     omnigrex:developing.
//   - infra-retry-limit: the deployment configures the legacy limit, one
//     infrastructure retry (DIVERGENCES entry 13). The crashed Turn is
//     retried once in the same activation, so the Stage's status label
//     stays, and the second crash hands off TURN_FAILED.
//
// Golden side: the binding label (DIVERGENCES entry 1) and the Stage names
// (entry 4), as V1's rules. Nothing else differs: the legacy coordinator
// mirrors no state label on the Change Proposal in these three (entry 6
// names them as the exception), and its only comment is the Human Handoff
// comment on the Issue, which entry 11 never waives.
//
// Replay side: the binding label (entry 1), as V1's rule.
//
// Within each run of consecutive Omnigrex label changes and Omnigrex
// comments, their order is canonical on both sides (entry 6). Everything
// else is compared: the human mutations, among them the close, the
// publication, the admissions with the retry's, the Issue's state and
// labels, its Human Handoff comment, and the open Change Proposal.

import (
	"bytes"
	"strings"
	"testing"
)

// v7ClosureMidActivity is the transcript V7 specifies for
// closure-mid-activity after baseline.Normalize.
const v7ClosureMidActivity = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:workflow:x"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-1" before="none" branch="omnigrex/issue-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/issue-1"
  6. alice PATCH /repos/acme/widgets/issues/1 state="closed"
  7. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
issues:
  #1 closed labels=["omnigrex:workflow:x"]
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-1 base=main labels=[]
check runs:
  (none)
`

// scopedClosureMidActivity is what both sides of closure-mid-activity
// compare as.
const scopedClosureMidActivity = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="<binding label>"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/issue-1 after="commit-1" before="none" branch="omnigrex/issue-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/issue-1"
  6. alice PATCH /repos/acme/widgets/issues/1 state="closed"
  7. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
issues:
  #1 closed labels=[]
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/issue-1@commit-1 base=main labels=[]
check runs:
  (none)
`

// v7BlockedOutcomeHandoff is the transcript V7 specifies for
// blocked-outcome-handoff after baseline.Normalize.
const v7BlockedOutcomeHandoff = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:workflow:x"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:needs-human"
  6. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class="omnigrex"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
issues:
  #1 open labels=["omnigrex:needs-human" "omnigrex:workflow:x"]
    comment omnigrex-developer[bot] omnigrex
pull requests:
  (none)
check runs:
  (none)
`

// scopedHandoffWithoutAChangeProposal is what both sides of
// blocked-outcome-handoff compare as.
const scopedHandoffWithoutAChangeProposal = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="<binding label>"
  3. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
  4. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class="omnigrex"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  6. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:needs-human"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
issues:
  #1 open labels=["omnigrex:needs-human"]
    comment omnigrex-developer[bot] omnigrex
pull requests:
  (none)
check runs:
  (none)
`

// v7InfraRetryLimit is the transcript V7 specifies for infra-retry-limit
// after baseline.Normalize: blocked-outcome-handoff's, with the retry's
// admission of the same inputs.
var v7InfraRetryLimit = strings.Replace(v7BlockedOutcomeHandoff,
	"  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]\n",
	"  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]\n  2. profile=developer role=DEVELOPER stage=development inputs=[issue #1]\n", 1)

// scopedInfraRetryLimit is what both sides of infra-retry-limit compare as.
var scopedInfraRetryLimit = strings.Replace(scopedHandoffWithoutAChangeProposal,
	"  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]\n",
	"  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]\n  2. profile=developer role=DEVELOPER stage=development inputs=[issue #1]\n", 1)

func v7GoldenRules() []scopeRule {
	return []scopeRule{
		{"DIVERGENCES 1. Binding label", bindingLabel(legacyStartLabel, true)},
		{"DIVERGENCES 4. Stage names", stageName("implementation", "development")},
	}
}

func v7ReplayRules() []scopeRule {
	return []scopeRule{{"DIVERGENCES 1. Binding label", bindingLabel(bindingLabelX, false)}}
}

func compareV7WithLegacyGolden(t *testing.T, name string, replay []byte) {
	t.Helper()
	want := v3Scoped(t, "golden "+name, readGolden(t, name), v7GoldenRules())
	got := v3Scoped(t, "V7 replay", replay, v7ReplayRules())
	if !bytes.Equal(got, want) {
		t.Errorf("V7 replay of %s differs from its legacy golden under the reviewed scope rules\n--- scoped golden\n%s+++ scoped replay\n%s\nraw replay:\n%s", name, want, got, replay)
	}
}

var v7Baselines = map[string]struct{ specified, scoped string }{
	"closure-mid-activity":    {v7ClosureMidActivity, scopedClosureMidActivity},
	"blocked-outcome-handoff": {v7BlockedOutcomeHandoff, scopedHandoffWithoutAChangeProposal},
	"infra-retry-limit":       {v7InfraRetryLimit, scopedInfraRetryLimit},
}

func TestV7ScopeRulesOnTheGoldens(t *testing.T) {
	t.Parallel()
	for name, baseline := range v7Baselines {
		if got := v3Scoped(t, "golden "+name, readGolden(t, name), v7GoldenRules()); string(got) != baseline.scoped {
			t.Errorf("scoped golden %s:\n%s\nwant:\n%s", name, got, baseline.scoped)
		}
	}
}

func TestV7ScopeRulesAcceptTheSpecifiedV7Transcripts(t *testing.T) {
	t.Parallel()
	for name, baseline := range v7Baselines {
		if got := v3Scoped(t, "V7 transcript "+name, []byte(baseline.specified), v7ReplayRules()); string(got) != baseline.scoped {
			t.Errorf("scoped V7 transcript %s:\n%s\nwant:\n%s", name, got, baseline.scoped)
		}
	}
}

// Every difference outside the reviewed classes still fails the comparison.
func TestV7ScopeRulesDetectEveryOtherDifference(t *testing.T) {
	t.Parallel()
	const firstAdmission = "  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]\n"
	for name, tc := range map[string]struct {
		baseline string
		mutate   func(string) string
	}{
		"the Turn not stopped: a review starts": {"closure-mid-activity", func(transcript string) string {
			return strings.Replace(transcript, firstAdmission, firstAdmission+"  2. profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-1]\n", 1)
		}},
		"the stopped Turn retried": {"closure-mid-activity", func(transcript string) string {
			return strings.Replace(transcript, firstAdmission, firstAdmission+"  2. profile=developer role=DEVELOPER stage=development inputs=[issue #1]\n", 1)
		}},
		"the status label kept": {"closure-mid-activity", func(transcript string) string {
			transcript = dropLines(transcript, "DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing")
			return strings.Replace(transcript, `#1 closed labels=["omnigrex:workflow:x"]`, `#1 closed labels=["omnigrex:developing" "omnigrex:workflow:x"]`, 1)
		}},
		"a Human Handoff on closure": {"closure-mid-activity", func(transcript string) string {
			transcript = strings.Replace(transcript, "  7. omnigrex-developer[bot] DELETE", "  7. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels=\"omnigrex:needs-human\"\n  8. omnigrex-developer[bot] DELETE", 1)
			return strings.Replace(transcript, `#1 closed labels=["omnigrex:workflow:x"]`, `#1 closed labels=["omnigrex:needs-human" "omnigrex:workflow:x"]`, 1)
		}},
		"a comment on closure": {"closure-mid-activity", func(transcript string) string {
			transcript = strings.Replace(transcript, "  7. omnigrex-developer[bot] DELETE", "  7. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/comments class=\"omnigrex\"\n  8. omnigrex-developer[bot] DELETE", 1)
			return strings.Replace(transcript, "#1 closed labels=[\"omnigrex:workflow:x\"]\n", "#1 closed labels=[\"omnigrex:workflow:x\"]\n    comment omnigrex-developer[bot] omnigrex\n", 1)
		}},
		"the COMPLETED projection on closure": {"closure-mid-activity", func(transcript string) string {
			transcript = strings.Replace(transcript, "  7. omnigrex-developer[bot] DELETE", "  7. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels=\"omnigrex:pr-ready\"\n  8. omnigrex-developer[bot] DELETE", 1)
			return strings.Replace(transcript, `#1 closed labels=["omnigrex:workflow:x"]`, `#1 closed labels=["omnigrex:pr-ready" "omnigrex:workflow:x"]`, 1)
		}},
		"the Issue reopened": {"closure-mid-activity", func(transcript string) string {
			return strings.Replace(transcript, "  #1 closed", "  #1 open", 1)
		}},
		"no publication before the closure": {"closure-mid-activity", func(transcript string) string {
			transcript = dropLines(transcript, "PUSH /repos/acme/widgets/git/refs", "POST /repos/acme/widgets/pulls", "  #2 open")
			return strings.Replace(transcript, "pull requests:\n", "pull requests:\n  (none)\n", 1)
		}},
		"the Change Proposal closed": {"closure-mid-activity", func(transcript string) string {
			return strings.Replace(transcript, "  #2 open", "  #2 closed", 1)
		}},
		"no Human Handoff comment": {"blocked-outcome-handoff", func(transcript string) string {
			transcript = dropLines(transcript, "POST /repos/acme/widgets/issues/1/comments")
			return strings.Replace(transcript, "    comment omnigrex-developer[bot] omnigrex\n", "", 1)
		}},
		"no Human Handoff label": {"blocked-outcome-handoff", func(transcript string) string {
			transcript = dropLines(transcript, `labels="omnigrex:needs-human"`)
			return strings.Replace(transcript, `labels=["omnigrex:needs-human" "omnigrex:workflow:x"]`, `labels=["omnigrex:workflow:x"]`, 1)
		}},
		"the Stage label kept": {"blocked-outcome-handoff", func(transcript string) string {
			transcript = dropLines(transcript, "DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing")
			return strings.Replace(transcript, `labels=["omnigrex:needs-human" "omnigrex:workflow:x"]`, `labels=["omnigrex:developing" "omnigrex:needs-human" "omnigrex:workflow:x"]`, 1)
		}},
		"a blocked Turn retried": {"blocked-outcome-handoff", func(transcript string) string {
			return strings.Replace(transcript, firstAdmission, firstAdmission+"  2. profile=developer role=DEVELOPER stage=development inputs=[issue #1]\n", 1)
		}},
		"no retry": {"infra-retry-limit", func(transcript string) string {
			return strings.Replace(transcript, "  2. profile=developer role=DEVELOPER stage=development inputs=[issue #1]\n", "", 1)
		}},
		"two retries": {"infra-retry-limit", func(transcript string) string {
			return strings.Replace(transcript, firstAdmission, firstAdmission+"  3. profile=developer role=DEVELOPER stage=development inputs=[issue #1]\n", 1)
		}},
		"the retry in another Stage": {"infra-retry-limit", func(transcript string) string {
			return strings.Replace(transcript, "  2. profile=developer role=DEVELOPER stage=development", "  2. profile=developer role=DEVELOPER stage=retry", 1)
		}},
		"no Human Handoff after the retry": {"infra-retry-limit", func(transcript string) string {
			transcript = dropLines(transcript, `labels="omnigrex:needs-human"`, "POST /repos/acme/widgets/issues/1/comments")
			transcript = strings.Replace(transcript, "    comment omnigrex-developer[bot] omnigrex\n", "", 1)
			return strings.Replace(transcript, `labels=["omnigrex:needs-human" "omnigrex:workflow:x"]`, `labels=["omnigrex:workflow:x"]`, 1)
		}},
	} {
		specified := v7Baselines[tc.baseline]
		changed := tc.mutate(specified.specified)
		if changed == specified.specified {
			t.Fatalf("%s: the perturbation changes nothing", name)
		}
		if got := v3Scoped(t, "perturbed V7 transcript", []byte(changed), v7ReplayRules()); string(got) == specified.scoped {
			t.Errorf("%s: the scope rules hide the difference", name)
		}
	}
}
