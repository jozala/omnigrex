# CI gate (`github_checks` Stages)

[Reference](README.md) · [Repository-owner guide](../repository-owners/README.md)

A Stage of `kind: github_checks` gates the Workflow on the checks of the Work Item's Change Proposal, or, with `on: default_branch`, on the checks of the default branch's head, as described in [Checks on the default branch](#checks-on-the-default-branch).
It runs no Turn and holds no Participant: while it waits, it is the Attempt's one active activation, shows its optional `status` indicator, and admits no Turn.

```yaml
ci:
  kind: github_checks
  status: {github_label: omnigrex:waiting-for-ci}
  checks: required
  deadline: 2h
  triggers:
    - omnigrex_event: proposal.published
    - omnigrex_event: fix.published
  outcomes:
    passed:
      actions:
        - omnigrex_event: ci.passed
    failed:
      actions:
        - omnigrex_event: ci.failed
```

| Member | Contract |
| --- | --- |
| `on` | Optional `default_branch`: the Stage evaluates the checks of the default branch's head instead of the Change Proposal's |
| `checks` | Either `required`, the checks that the Change Proposal's base branch requires through branch protection and rulesets, read once per activation at the first poll that reads them all; `all`, only with `on: default_branch`, every check of the default branch's head; or a non-empty list of unique selectors |
| `checks[].name` | A check run name or commit status context of at most 256 characters, on one line and without leading or trailing white space |
| `checks[].source` | Optional `check` or `status`; without it, both a check run and a commit status of the name count |
| `checks[].app_id` | Optional ID, of at least 1, of the GitHub App that must produce the check run; a selector with it matches check runs only, because a commit status has no App, so it cannot have `source: status` |
| `deadline` | How long after its activation starts the Stage waits, a duration of whole seconds from `1s` to `2h`, or to `6h` with `on: default_branch`, such as `60m` or `1h30m` |
| `registration_grace` | Optional, only with `checks: required` or `checks: all`: how long the Stage waits for the required checks of a branch that requires none, or for any check of a head that has none, to appear before it passes, a positive duration of whole seconds shorter than `deadline`, such as `3m`; one minute without it |
| `outcomes` | `passed` and `failed`, and optionally `timed_out`, each with optional `actions` and `ends_attempt` and no `kind` |

A `github_checks` Stage also takes `on_start`, but no `profile`, `instructions`, `inputs`, `max_activations_per_attempt`, or `on_limit_exhausted`.
Without `on`, every trigger of the Stage must carry a Change Proposal head, so `workflow.started` and the events of hooks cannot activate it.
The Stage has no activation budget, and only the events of agent Stages may activate it, so the budgets of the agent Stages that re-trigger it, such as a CI repair Stage, bound the loop.
Budgets are per Attempt: a passing CI run does not reset the budget of a repair Stage.

The coordinator decides the outcome from its own read of GitHub with the Developer App, never from an agent.
It polls every 15 seconds the Pull Request head, the verified test merge of that head, and the check runs and commit statuses of both.
Verification requires the live open, unmerged PR with its recorded repository and branches, and a test merge with exactly two ordered parents: the independently observed current base tip or a proven ancestor of that tip first, and the current head second.
An earlier-base merge needs a validated immutable-SHA ancestry comparison, followed by fresh PR and base-branch observations; unavailable proof, changed mappings, or unrelated/diverged parents cannot authorize evidence.
The shared verifier also governs agents' CI diagnostic reads, freshly verified on each request.
Accepting a retained earlier-base merge verifies provenance, not testing against the newest base or permission to merge.
A complete nonempty green selection can pass without updating the PR branch or rerunning CI; merge-only selected results count too, and selected failures or newer pending reruns on either target retain their effect.
`passed` needs every selected check to conclude `success`, `neutral`, or `skipped`, or a commit status to be `success`.
`failed` follows as soon as one selected check concludes `failure`, `cancelled`, `timed_out`, `action_required`, `stale`, or `startup_failure`, or one selected commit status is `failure` or `error`, even while others are still running.
A newer pending rerun of the same producer supersedes an older result.
Checks that the selection does not name never decide the Stage, and missing results, pending checks, unknown conclusions, and evidence that cannot be read wait.
A selector without `source` waits while either the check runs or the commit statuses of the commit cannot be read.
With `checks: required` and a base branch that requires no check, every observed check is selected, and the Stage passes once its registration grace, one minute unless `registration_grace` sets it, has passed since its evaluation started.
When the Change Proposal head moves while the Stage waits, the evaluation restarts on the new head, and results of the old head no longer count; the deadline is not extended.
A move of the base branch that changes the head's base or test merge commit restarts the registration grace of a base branch that requires no check in the same way.
The required checks of `checks: required` do not change during an activation: a check that branch protection starts or stops requiring later counts only for the next activation.
The Work Item's Change Proposal records the head branch, the base branch, and the repository that the Developer opened the Pull Request with, and they never change afterwards.
When a poll finds the Pull Request closed without being merged, merged while the Workflow has `close_on_merge: false`, replaced, moved to another repository, retargeted to another base branch, or with another head branch, the Stage decides no outcome and moves the Work Item to Human Handoff with cause `CHANGE_PROPOSAL_CHANGED`, even when that happened before the Stage's first poll or during an earlier repair.
When the checks can never be read, because the Stage is missing from the Attempt's Definition snapshot, the Work Item has no Change Proposal, the Work Item's Issue or Change Proposal reference cannot be decoded, or the checks state that Omnigrex recorded for the activation cannot be decoded, the Stage moves the Work Item to Human Handoff at once with cause `CHECKS_UNREADABLE`.
A GitHub read that fails, such as a server error, only delays the decision to a later poll.
When the deadline passes first, the Stage ends with `timed_out` and runs its actions, or, without a `timed_out` outcome, moves the Work Item to Human Handoff with cause `CHECKS_TIMED_OUT`.
When a read was unavailable at the deadline, the summary of `timed_out` or the handoff detail names it instead of reporting checks that did not finish.
When test-merge provenance prevents evaluation, application logs report the initial blocker and changes to it with Work Item, activation, Stage, head, mapping state/reason, and validated commit identifiers.
The same bounded mapping reason appears in the timeout summary or `CHECKS_TIMED_OUT` handoff alongside any unread policy or result sources.
Reasons distinguish mismatched ordered parents, rejected ancestry, unavailable or malformed proof, mapping changes, and pending mergeability/test-merge availability; a provenance rejection alone does not establish a real merge conflict.
A recovered mapping removes the blocker from the current timeout explanation, without extending the absolute deadline.

Without `on`, the events of the outcome carry the evaluated head, so a Stage they activate may take the `change_proposal` and `event` inputs.
Its event input names the source Stage, the head, the outcome, and a summary of at most 4000 characters: for `failed`, at most eight failing selected checks, each counted once even when it failed on the head and on the test merge, with their source, ID, commit, conclusion, and https link, each value bounded and with markup characters replaced, as many whole entries as the bound holds, followed by the number of failing checks the summary omitted; for `passed`, no check names.

## Checks on the default branch

With `on: default_branch`, the Stage evaluates the checks of the default branch's head instead of the Change Proposal's, so a Work Item without a Change Proposal, such as a milestone whose slices have merged, can wait for the CI that runs only on a push to the default branch.

```yaml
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
```

The Stage evaluates the default branch's head as it was when its activation started, and a commit that lands on the default branch afterwards does not count.
Its first poll, due when the activation starts, reads the branch's current head and GitHub's [repository activity](https://docs.github.com/en/rest/repos/repos#list-repository-activities) of the branch since the activation started, and takes the head that the branch had before the oldest change since then, or the current head when nothing changed.
A read that fails is retried at the next poll, which still takes the head as of the activation's start.
The poll that takes the head also resolves which branch is the default branch, so when the repository's default branch is switched or renamed between the activation's start and a delayed first successful read, the Stage takes the head of the new default branch, or, when GitHub's activity of that branch still refers to the old one, retries until its deadline.
Omnigrex compares GitHub's time of a change with its own clock, so the host's clock must be [synchronized](../operators/requirements.md#host-prerequisites), as a clock that is off by some seconds counts the changes within those seconds on the wrong side of the start.
GitHub records the time of a change to the second, so a change in the same second as the activation's start counts as before it, and while the activity does not yet lead to the current head, because GitHub has not recorded a change yet, the read is retried at the next poll.
When the activity records no change of the branch at all, the Stage takes the current head only when GitHub reports that head's commit as committed at or before the activation's start, and otherwise retries, since GitHub may not have recorded a recent change yet; a head committed before the start but pushed after it, while the activity records nothing yet, is the one case this cannot tell.
Its triggers need carry no Change Proposal head, so the event of any agent outcome may activate it, including one of kind `done` that verifies no head, and so may an agent Stage's `on_start` or `on_limit_exhausted` event, but still only the events of agent Stages: a Definition whose Stage on the default branch takes `workflow.started` or a human trigger, such as `github_label`, `omnigrex_action`, or `github_push`, is rejected.
Its outcomes verify no Change Proposal head, so a Stage they activate may take the `event` input, but not a required `change_proposal` input; the summary in the event input names the default branch's head that the Stage evaluated.
A request of the Stage keeps no Change Proposal revision, even when its triggering event carries one, so while it waits in the [activation queue](workflow-triggers.md#the-activation-queue) a moved Change Proposal head never drops it as `STALE_REVISION`.
Its `deadline` may reach `6h`, since the default branch may run deployment checks that take longer than a Pull Request's.
`checks: required` selects the checks that the default branch requires, and a list of selectors works as for a Change Proposal; both read the head's own check runs and commit statuses, as there is no test merge.

`checks: all` waits until every check suite on the head has completed, every latest check run of a name and App has completed, and no latest commit status of a context is pending, and only then decides.
It passes when every latest check run concluded `success`, `neutral`, or `skipped`, as GitHub's branch protection counts them, and every latest commit status is `success`; otherwise it fails, so a failure is never decided while a suite is still running.
A GitHub Actions check suite is one workflow run, and it stays in progress until every job of the run has run, including the jobs that wait on others through `needs:`, whose check runs GitHub creates only once those jobs start, even while every check run the suite has so far succeeded.
A completed check suite whose conclusion is not `success`, `neutral`, or `skipped`, without a failed check run of its own, such as a workflow that never started, also fails the Stage.
The summary of `failed` names the failed check runs, commit statuses, and check suites.
The summary of `timed_out` names the check runs, commit statuses, and check suites that already failed, so the next Stage can report them too, and then the unfinished check runs and pending commit statuses, and each unfinished check suite without an unfinished check run by its App and ID, since GitHub reports no workflow name on a check suite.
Both list as many whole entries as the 4000-character bound holds, followed by the number of entries they omitted.
Without a `timed_out` outcome, the detail of the `CHECKS_TIMED_OUT` handoff of a Stage on the default branch is that summary, so it names the evaluated head, which no Change Proposal shows.
A head without any check suite, check run, or commit status passes only once the registration grace has passed since the activation started, because GitHub creates the check suites of a commit shortly after it is pushed.
Every check suite on the head counts, whichever App it belongs to: GitHub may create an empty suite that stays `queued` for an installed App that never reports a check run on the commit, and such a suite keeps the Stage waiting until its deadline, whose `timed_out` summary names it.
Use `checks: all` on a repository whose default-branch commits receive check suites only from Apps that complete them, such as GitHub Actions, or select the checks explicitly instead.
