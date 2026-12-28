package configurabletarget_test

// Phase-two V7: the transcripts of closure-mid-activity,
// blocked-outcome-handoff, and infra-retry-limit.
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

import (
	"strings"
)

// v7ClosureMidActivity is the transcript V7 specifies for
// closure-mid-activity after baseline.Normalize.
const v7ClosureMidActivity = `mutations:
  1. alice POST /repos/acme/widgets/issues
  2. alice POST /repos/acme/widgets/issues/1/labels labels="omnigrex:workflow:x"
  3. omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:developing"
  4. omnigrex-developer[bot] PUSH /repos/acme/widgets/git/refs/heads/omnigrex/w-1 after="commit-1" before="none" branch="omnigrex/w-1"
  5. omnigrex-developer[bot] POST /repos/acme/widgets/pulls base="main" head="omnigrex/w-1"
  6. alice PATCH /repos/acme/widgets/issues/1 state="closed"
  7. omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing labels="omnigrex:developing"
admissions:
  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]
issues:
  #1 closed labels=["omnigrex:workflow:x"]
pull requests:
  #2 open author=omnigrex-developer[bot] head=omnigrex/w-1@commit-1 base=main labels=[]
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

// v7InfraRetryLimit is the transcript V7 specifies for infra-retry-limit
// after baseline.Normalize: blocked-outcome-handoff's, with the retry's
// admission of the same inputs.
var v7InfraRetryLimit = strings.Replace(v7BlockedOutcomeHandoff,
	"  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]\n",
	"  1. profile=developer role=DEVELOPER stage=development inputs=[issue #1]\n  2. profile=developer role=DEVELOPER stage=development inputs=[issue #1]\n", 1)

// v7Baselines are the transcripts V7 specifies, by baseline scenario;
// infra-retry-limit is in v7_deployment_test.go.
var v7Baselines = map[string]string{
	"closure-mid-activity":    v7ClosureMidActivity,
	"blocked-outcome-handoff": v7BlockedOutcomeHandoff,
}
