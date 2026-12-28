# Merge Stage (`github_merge` Stages)

[Reference](README.md) · [Repository-owner guide](../repository-owners/README.md)

A Stage of `kind: github_merge` merges the Work Item's Change Proposal into its base branch with the Developer App.
Like a [CI gate](ci-gate.md), it runs no Turn and holds no Participant: while it waits, it is the Attempt's one active activation, shows its optional `status` indicator, and admits no Turn.

```yaml
merge:
  kind: github_merge
  method: squash
  deadline: 2h
  status: {github_label: omnigrex:merging}
  triggers:
    - omnigrex_event: review.approved
  outcomes:
    merged:
      ends_attempt: true
    conflicted:
      actions:
        - omnigrex_event: merge.conflicted
```

| Member | Contract |
| --- | --- |
| `method` | How the Change Proposal merges: `merge`, `squash`, or `rebase` |
| `deadline` | How long after its activation starts the Stage waits for GitHub to compute whether the Change Proposal can merge, a duration of whole seconds from `1s` to `2h`, such as `2h` |
| `outcomes` | `merged` and `conflicted`, each with optional `actions` and `ends_attempt` and no `kind` |

A `github_merge` Stage also takes `on_start`, but no `profile`, `instructions`, `inputs`, `max_activations_per_attempt`, or `on_limit_exhausted`.
The Stage has no activation budget, so, as for a CI gate, only the events of agent Stages and human triggers may activate it.

The coordinator decides the outcome from its own read of GitHub, never from an agent.
The Stage merges only the head that the Work Item's latest `review_approved` declaration verified, in the current Attempt or an earlier one, unless a later `review_changes_requested` declaration superseded it, and passes that head to GitHub as the expected head, so GitHub refuses the merge if the head moved.
It polls the Pull Request every 15 seconds until GitHub has computed whether it can merge.
A Pull Request that conflicts with its base branch ends the Stage with `conflicted` and merges nothing.
Before it merges, the Stage compares the base branch with the approved head itself, whatever `mergeable_state` GitHub reports, since GitHub may report `blocked` rather than `behind`, or merge a behind head past a requirement that a bypass covers.
A head that is behind a base branch that requires branches to be up to date before merging, through branch protection or a ruleset, ends the Stage with `conflicted` and merges nothing; a read of either that finds the requirement decides, whatever the other read failed with.
Behind a base branch whose policy is readable and has no such requirement, the Stage merges.
A comparison, or a read of the policy, that fails for now, such as for a server error, a rate limit, or a timeout, waits for the next poll; one that GitHub refuses for good hands off with `MERGE_REFUSED`, as below, unless another policy read may still pass, when the Stage waits and a `MERGE_TIMED_OUT` at the deadline names the refusal.
A base branch that moves between the comparison and the merge can still let a bypass in mode `always` merge a behind head, a narrow residual.
On a base branch that requires up-to-date branches and moves often, the Stage can decide `conflicted` again after each resolution; the activation budgets of the Developer and Reviewer Stages that resolve and review bound that loop.
Otherwise it merges with `method` and deletes the head branch, and ends with `merged`.
A deletion that fails for now, such as for a server error, is retried by the next polls until the deadline.
When GitHub refuses to delete the head branch, or the deletion still fails at the deadline, the branch stays and `merged` still follows, and its summary says the branch could not be deleted.
The events of the outcome carry the head, so a Stage they activate may take the `change_proposal` and `event` inputs, and the summary of `conflicted` names the base branch to merge in.
A `conflicted` event that activates a Developer Stage of the same Agent Profile as the Stage that implemented the Change Proposal continues that Stage's Agent Session, which merges the base branch in, resolves the conflicts, and publishes the resolution for CI and review again.

Every other failure merges nothing and moves the Work Item to Human Handoff with its cause:

- `MERGE_REFUSED` when the Work Item has no `review_approved` declaration, or a later `review_changes_requested` declaration superseded it, when GitHub refuses the merge, such as for a required check or review that branch protection still misses, or denies the Developer App permission, with GitHub's message, when GitHub refuses for good, such as for a denied permission or a missing resource, the comparison of the base branch with the approved head, or the read of the branch policy of a base that a head is behind, with GitHub's refusal, and when the merge can never be tried, because the Work Item's Issue or Change Proposal reference cannot be decoded or the Change Proposal records no head or base branch;
- `CHANGE_PROPOSAL_CHANGED` when the Work Item has no Change Proposal, or a poll finds the Pull Request closed without being merged, merged at another head than the approved one while the Workflow has `close_on_merge: false`, replaced, moved to another repository, retargeted, with another head branch, or with a head that moved since the approval;
- `MERGE_TIMED_OUT` when the deadline passes while GitHub still computes whether the Pull Request can merge, while a read, the comparison, or the merge call fails for now, or while GitHub keeps refusing the merge for a reason that a later read may explain.

A Stage missing from the Attempt's Definition snapshot hands off with `CHECKS_UNREADABLE`, as for a CI gate.
A GitHub read or merge that fails for now, such as a server error or a request timeout, only delays the decision to a later poll.
So does a merge that GitHub refuses because the Pull Request became unmergeable after the poll read it, its base branch moved during the merge, or another merge of it is already in progress and may land: the next poll reads it again and merges, ends with `merged` or `conflicted`, or tries again.
A refusal that persists, such as "not mergeable" while GitHub keeps reporting the Pull Request mergeable, is tried again on every poll until the deadline hands off with `MERGE_TIMED_OUT`.
A merge that GitHub refuses because the head branch is out of date ends with `conflicted` at once, a second line of defence behind the comparison.
A Pull Request that a human, or a merge whose response was lost, merged at the approved head is found merged by the next poll, which then deletes the head branch and ends with `merged`; its summary then says that the Pull Request was merged, not by which method.

## Closing after a merge

Omnigrex closes the Work Item once its Change Proposal was merged, and then its Linked Issue, if it has one.
The optional top-level member `close_on_merge: false` of the Definition turns that off:

```yaml
version: 1
close_on_merge: false
```

The Definition that decides is the one the Attempt runs with, or the latest Attempt ran with when nothing is active any more.

- When a `github_merge` Stage ends with `merged`, the Attempt ends at once: it is COMPLETED with `ends_attempt: true`, and otherwise CANCELLED, which runs the Workflow's `on_cancel` actions.
  The actions of `merged` run first, then the ones of `on_cancel`, and then the Work Item is closed, also when an action failed for good, which is only logged.
  No Stage starts after `merged`, so a Workflow that goes on after its merge, such as with a `github_checks` Stage on the default branch, needs `close_on_merge: false`.
- When somebody else merges the Pull Request that the Work Item has recorded as its Change Proposal, GitHub's webhook tells Omnigrex, which closes the Work Item and cancels an active Attempt.
  While a `github_merge` Stage polls, its next poll, due at once, finds the merge: at the approved head it ends with `merged`, and at another head the Attempt is cancelled, as it is when a `github_checks` Stage's poll finds the merge first.
  When that webhook is lost, the Work Item stays open until a person closes it, unless a poll of a `github_merge` Stage, or of a `github_checks` Stage on the Change Proposal, finds the merge, or GitHub closes the Issue.

A Pull Request that is closed without a merge closes nothing.
With `close_on_merge: false` the Work Item and its Issue stay open, but no Workflow starts on it any more.
While its Attempt is active, an action, a Review, a label, or a push still starts a Stage that runs no agent and needs no open Change Proposal: a `repository_publish` Stage publishes the plan, and a `github_merge` Stage takes the merge in and runs the actions of `merged`.
It starts no agent, whose Turn would only move the work to Human Handoff, and no `github_checks` Stage on the Change Proposal; the reason says that the Change Proposal was merged, on the Issue once per Attempt for the pushes and once for the reviews.
For an agent Stage that used up its budget, the Stage that [starts in its place](workflow-triggers.md#routing-an-exhausted-budget) decides.
A question that is still open then needs no answer, although the Attempt still counts as waiting for one, and the Work Item stays in the [inbox](omnigrex-ui.md#needs-you-the-inbox) until a person closes it.
An outcome of the active Attempt still starts the Stages that its events trigger.

The Change Proposal's body names its Work Item as `W-<n>`.
It references the Linked Issue with `Closes #<number>` when the Work Item has one and the Workflow closes after a merge, so a merge into the default branch also makes GitHub close that Issue, perhaps before Omnigrex does; GitHub closes no Issue for a merge into another branch.
With `close_on_merge: false`, an Attempt that continues an open Pull Request which an earlier Attempt opened with that line takes the line out before it does anything else, and leaves the rest of the text as it is.
When GitHub fails, Omnigrex tries that again for about two hours and then goes on.
That time counts towards the `deadline` of a Stage that waits for it.
`open_pr` refuses a title or a body that closes the Linked Issue then, and tells the agent to name the Issue without a closing keyword.
Omnigrex does not check commit messages, a text that a person edited, or what an agent wrote while an earlier Workflow closed the Issue: a closing keyword for the Issue there, such as `Fixes #12`, makes GitHub close it with the merge, which ends the Work Item.
A closure of the Issue that arrives while the Stage polls makes it poll at once, and the poll, which finds the Pull Request merged at the approved head, ends with `merged`, merging nothing again; the Work Item is closed after the actions of `merged`.
Whether GitHub's closure of the Issue or Omnigrex's closing of the Work Item comes first, `merged` is recorded once, its actions run before the Work Item is closed, and with `ends_attempt: true` the Attempt is COMPLETED.
While those actions run, only a person who closes the Work Item [in Omnigrex itself](acting-in-omnigrex.md) closes it earlier; an Issue that somebody reopens meanwhile is closed again with the Work Item.
With `close_on_merge: false`, a person who closes the Issue while the actions of `merged` run completes an Attempt that `merged` ends, and an action that then fails for good is only logged.
Otherwise that closure cancels the Attempt after `merged`: the actions of `merged` still run, the Workflow's `on_cancel` actions run, and no further Stage starts, as for any other closure.
The Stage reads the Issue on every poll and again right before it merges, so when a human closes the Issue while the Stage polls a Pull Request that is not merged, nothing is merged and the closure cancels the Attempt.
A human who closes the Issue between that last read and the merge cannot stop the merge, which ends with `merged`.
A human who closes the Issue and reopens it before the deferred poll runs leaves nothing to end: that poll reads the Issue open and merges.
When a Human Handoff ends the Stage before the deferred poll runs, such as for an earlier action that failed for good, Omnigrex reads the Issue again after the Handoff, and the closure ends the Work Item, which stays in Human Handoff.
When that read fails for good, because the Issue was deleted or transferred or the read kept failing through its retries, the Work Item stays open in Human Handoff on the closed Issue, and only the coordinator log `an effect of a Work Item failed for good` with `attempt_state` `HUMAN_HANDOFF` shows it; reopen the Issue and close it again, as after a `MERGE_TIMED_OUT` below.
When a read that the poll needs before it can tell the Issue closed, of the Developer App's credential, of the Definition snapshot, of the approved head, or of the Issue, fails until the deadline, the Stage hands off with `MERGE_TIMED_OUT` instead, and a closure that arrived meanwhile ends nothing: the Work Item stays in Human Handoff on the closed Issue until the Issue is reopened and closed again.
When the poll reads the Issue closed but the read of the Pull Request then fails until the deadline, the closure cancels the Attempt without `merged` and nothing hands off, even when the Pull Request was merged.
A poll whose merge landed but whose result was discarded, because the closure took over its claim, relies on that same read of the Pull Request.

On a base branch that requires approving reviews, GitHub refuses the Developer App's merge unless the Developer App may bypass that requirement; with the bypass, GitHub enforces no review for the merge, and the approved head that the Stage pins is the review gate.
Doctor reports, as a notice that does not fail it, each rule of the default branch, classic branch protection or a ruleset, that requires approving reviews the Developer App cannot bypass when a Definition has a `github_merge` Stage or a `repository_publish` Stage with `merge`, and it reports when it cannot read whether the Developer App can.
Any bypass is accepted.
The recommended setup keeps the approval requirement in a ruleset of its own, whose bypass list holds the Developer App with bypass mode pull requests only, so the Developer App can merge past the approvals but never push directly or skip the required checks of another ruleset; [Merge past required approvals](../repository-owners/merge-past-required-approvals.md) shows the GitHub steps.
For classic branch protection, the Developer App goes on the list of apps allowed to bypass required pull requests.
A rule that requires only a code owner's approving review requires an approving review too, so doctor reports it and the Developer App needs the same bypass.
The bypass is an accepted risk: an orchestrator bug, or anyone who holds the Developer App's private key, can merge an unreviewed Pull Request into that branch, as they already can on a branch that requires no approving review.
