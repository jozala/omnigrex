# Publish Stage (`repository_publish` Stages)

[Reference](README.md) · [Repository-owner guide](../repository-owners/README.md)

A Stage of `kind: repository_publish` writes a plan that Omnigrex holds into the repository through a Side Pull Request, which is never the Work Item's Change Proposal.
Like a [CI gate](ci-gate.md), it runs no Turn and holds no Participant: while it waits, it is the Attempt's one active activation, shows its optional `status` indicator, and admits no Turn.
Where the Definition places the Stage decides when a plan is published, for example after `/omnigrex dispatch` or before the Dispatcher starts Work Items.

```yaml
publish_plan:
  kind: repository_publish
  document: plan
  path: docs/plans/milestone-{work_item}.md
  message: "Add revision {revision} of the plan for {work_item}"
  merge: {method: squash, deadline: 2h}
  triggers:
    - omnigrex_action: publish
      description: Publish the current plan.
  outcomes:
    published:
      actions:
        - omnigrex_event: plan.published
```

| Member | Contract |
| --- | --- |
| `document` | The plan to publish: `plan`, the Work Item's own latest plan revision, or `pinned_plan`, its nearest [Pinned plan](started-work-items.md#pinned-plans-and-get_plan) |
| `path` | The repository file the plan is written to, relative to the repository root, up to 1024 characters, with the placeholders below |
| `message` | The commit message, whose first line is also the Side Pull Request's title, up to 1024 characters, with the placeholders below |
| `merge` | Optional: `method`, `merge`, `squash`, or `rebase`, and `deadline`, how long after its activation starts the Stage waits for the required checks and the mergeability of the Side Pull Request, a duration of whole seconds from `1s` to `2h` |
| `outcomes` | `published` only, with optional `actions` and `ends_attempt` and no `kind` |

`path` and `message` take three fixed placeholders: `{work_item}`, the Work Item's reference in lower case, such as `w-12`, `{source_work_item}`, the reference of its Source Work Item, and `{revision}`, the number of the published revision, such as `2` for P2.
Quote a `message` that contains ` #`, since YAML ends a plain value at ` #`.
A placeholder outside these three, a path that leaves the repository, such as an absolute path, one with an empty, `.`, `..`, or `.git` segment, a backslash, or a control character, and a blank message reject the Definition.
A message with a GitHub closing keyword, such as `Fixes`, `Closes`, or `Resolves`, followed by an Issue reference, `#N`, `owner/repository#N`, or an Issue URL, rejects the Definition too, since that commit would close the Issue once it reaches the default branch; write `Add the plan for {work_item}` instead of `Fix #12`.
A `repository_publish` Stage also takes `on_start`, but no `profile`, `instructions`, `inputs`, `max_activations_per_attempt`, or `on_limit_exhausted`, so, as for a CI gate, only the events of agent Stages and human triggers may activate it.
Its `published` outcome may emit an event within its Work Item or, in a Started Work Item, send one to its Source Work Item with `to: source`, as [Events to the Source Work Item](started-work-items.md#events-to-the-source-work-item) describes.

The Stage writes the plan text exactly as Omnigrex holds it, without the deployment's credentials, as Omnigrex publishes Stage outputs by default.
It writes with the Developer App through GitHub's git data API onto its own branch, `omnigrex/publish/w-<n>/<stage>`, which git can hold beside the Work Item's Change Proposal branch `omnigrex/w-<n>`, and opens the Side Pull Request from it onto the default branch with its own marker, its Work Item named as `W-<n>`, and no closing reference, so merging it never closes the Issue.
A comment on the Issue links each Side Pull Request.
A later activation adds a commit to the Stage's Side Pull Request while it is still open, never force-pushing, and opens a new Side Pull Request when the earlier one was merged or closed.
The branch is then deleted and created again from the default branch's head, which drops any commit pushed to it after the Side Pull Request closed, and also replaces a branch of the same name that someone created without a pull request.
The Stage records each commit before the branch points at it, and builds on and merges only recorded heads.
It writes in two polls: the first creates the commit of the plan on the branch's head, or on the default branch's head for a new branch, without moving any branch, and records it; a later poll moves the branch to that commit without force, or creates the branch at it.
A recorded head is one that an activation of the Stage pushed, or a commit that any activation of the Stage recorded before the branch pointed at it, so a resume builds on a commit whose branch update or Side Pull Request opening GitHub lost on the poll at the deadline.
Any head that no activation of the Stage recorded hands off, whatever it holds, even a commit with exactly the plan and the Stage's message, since the Stage tells its own commits by its records, not by their content.
When someone pushes to the branch between the two polls, GitHub refuses to move it, as the move is no fast-forward, and the Stage hands off too.
After it added a commit, the Stage waits while GitHub, which updates a pull request after a push within seconds, still reports the head it wrote onto, for at most 8 polls, about 2 minutes; a head that stays there longer, as when someone reset the branch to it, hands off as a moved head.
When the file on the default branch already holds the plan and no Side Pull Request is open, the Stage opens none and ends with `published`.
A plan reaches the default branch only through a Pull Request, never through a direct push.

A Side Pull Request is never the Change Proposal: CI gates, `review` and `github_push` triggers, labels and commands on it, `github_merge`, and the rule that a merged Change Proposal stops the Work Item ignore it, and a Turn never adopts it.

Without `merge`, the Stage ends with `published` once a read of the Side Pull Request shows it open at the head the Stage pushed, or already merged at that head; a human merges an open one, and a Side Pull Request that someone merged at another head or closed while the Stage wrote hands off as below.
With `merge`, the Stage polls every 15 seconds until the required checks of the default branch pass on the head it pushed and GitHub reports the Side Pull Request mergeable, then merges only that head with `method`, deletes the branch, and ends with `published`.
A deletion that fails for now is retried by the next polls until the deadline; when GitHub refuses it, or it still fails at the deadline, the branch stays, `published` still follows, its summary says the branch could not be deleted, and the coordinator logs the [warning](log-events.md#checks-merges-and-published-plans) that it left something undone.
A human merge of the Side Pull Request at the head the Stage pushed also ends the Stage with `published` while the activation still waits to merge.
After a handoff, nothing ends until a resume, which ends with `published` only when what was merged holds the plan unchanged, so the default branch holds it at the path.
Otherwise the resume publishes the stored plan anew in a new Side Pull Request, which replaces a change that a human made to the plan's file once it merges; to change the plan, replan instead.
With `document: plan`, the revision that `published` wrote becomes the Work Item's [current plan](workflow-definitions.md#other-definition-rules); its summary names the head it pushed and the revision.
A `document: pinned_plan` publish marks no revision published, neither one of the Work Item's own nor one of the Source Work Item's, so it changes no current plan.

Every failure moves the Work Item to Human Handoff with its cause:

- `PUBLISH_REFUSED` when the Work Item holds no plan to publish, its own revision or a Pinned plan, when a placeholder has no value for the Work Item, such as `{source_work_item}` on a Work Item that no Dispatcher started, or the rendered path is invalid, when GitHub refuses the branch, the commit, the Side Pull Request, the comment that links it on the Issue, such as on a locked or deleted Issue, or the merge, with GitHub's answer, such as for a rendered path under a file of the default branch, which git cannot hold beside that file, when another branch's name blocks the Stage's branch, such as a branch named `omnigrex/publish` or `omnigrex/publish/w-<n>`, which git cannot hold beside it, when another Pull Request uses the Stage's branch, when a required check fails, when the Side Pull Request conflicts with the default branch or is behind one that requires up-to-date branches, when an open Side Pull Request is at a head that no activation of the Stage recorded, when someone pushes to the Stage's branch while the Stage writes the plan, and when someone else closes it, merges it at another head, retargets it, or pushes to it before the Stage publishes the plan through it, with or without `merge`; for a Side Pull Request the Stage cannot build on or merge, the detail says to close it and resume, which publishes the plan anew from the default branch's head, or to merge it yourself and resume, which ends with `published` when what you merged holds the plan unchanged and otherwise publishes the stored plan anew;
- `PUBLISH_TIMED_OUT` when the deadline passes while a required check has not passed, while GitHub still computes whether the Side Pull Request can merge, while GitHub still reports the head the Stage wrote onto, after the Stage created its commit but before it pointed the branch at it, or while a GitHub read or write keeps failing for now; without `merge`, the deadline is 15 minutes.

A GitHub read or write that fails for now, such as a server error, only delays the Stage to a later poll, which finds what an earlier poll whose response was lost did: the branch at the commit the Stage recorded, the open Side Pull Request, a file that already holds the plan, or a merged Side Pull Request.
A lost response to the creation of a commit leaves a commit that no branch reaches, and the next poll creates another; so does a process that stops before it records the commit.
A refusal of a write that is not temporary, such as a ruleset's or push protection's, for example with 403, 404, 409, or 422, hands off at once with GitHub's answer; only two 422 answers do not: a branch update that is no fast-forward, which builds the commit again or hands off as above, and "Reference already exists" on the branch's creation, which waits for the next poll or hands off for a name conflict as above.
When GitHub lost the response that opened a Side Pull Request and its list of pull requests does not show it yet, the next poll recreates the branch, which closes that Side Pull Request, and opens another one.
A list of pull requests that GitHub has not yet updated with the Side Pull Request's latest head makes the Stage create its commit on the earlier head; GitHub then refuses to move the branch, and since the branch is at a head that an activation of the Stage recorded, the Stage creates the commit again on that head and moves the branch to it, within the deadline.
A Stage missing from the Attempt's Definition snapshot hands off with `CHECKS_UNREADABLE`, as for a CI gate.

With `merge`, a default branch that requires approving reviews needs the Developer App's approvals bypass, as for a [merge Stage](merge-stage.md), and doctor reports its absence the same way; a publish Stage without `merge` needs no bypass, since a human merges.
The Developer App needs Contents write to create the commit, its blob and tree, and the branch and to move it, and Pull requests write to open and merge the Side Pull Request.
