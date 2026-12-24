# Cut over to Omnigrex 2.0

[Operator guide](README.md) · [Backup](backup.md) · [Upgrades](upgrades.md)

Omnigrex 2.0 replaces the legacy code-defined Workflow with Workflows that each repository defines under `.omnigrex/workflows/`.
There is no migration path from legacy Workflows or their ledger: the cutover is a fresh installation on an empty database, as [decision 0084](../decisions/0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md) records.
Startup refuses a database that holds the migration history of an earlier schema baseline, with an error that contains `database holds the migration history of an earlier baseline`, and never converts or deletes it.
Follow this procedure once per legacy installation.

## From an earlier configurable release

An installation that already runs the configurable coordinator, but on an earlier schema baseline, follows the same procedure with these differences:

- To quiesce it, ask users to stop adding binding labels `omnigrex:workflow:<name>` and `omnigrex:run`, and let every running Attempt complete or stop in a Human Handoff, or close its Issue.
- The Developer App already has the **Push** subscription; keep it, also when you roll back, because the earlier configurable release needs it too.
  A rollback also needs the Workflow Definitions, Agent Profiles, and repository skills from before the cutover, because that release rejects the input `work_item`, the new placeholders, the [declared actions](upgrades.md#declared-actions-instead-of-commands), the trigger `review`, the actions [`work_item_create` and `work_item_description_update`](upgrades.md#actions-that-create-and-describe-work-items), and [`human` in `started_by` and `close_on_merge`](upgrades.md#starts-by-a-person-and-closing-after-a-merge), has the former tools, and tells of a Human Handoff only through the `github_comment` in `on_handoff`.
- The repositories already have Workflow Definitions and Agent Profiles; change them for the [renamed input and agent tools](upgrades.md#renamed-input-and-agent-tools): the Stage input `issue` is now `work_item`, and the tools `get_issue`, `list_issue_comments`, and `comment_on_issue` are now `get_work_item`, `list_conversation`, and `post_message`.
  Change them for the [review trigger and review tool](upgrades.md#review-trigger-and-review-tool) too: the trigger `github_pull_request_review` is now `review`, and the tool `list_pull_request_reviews` is now `list_reviews`.
  In the Definitions, also replace the [removed placeholders](upgrades.md#placeholders-of-publish-stages) of publish Stages, and every `github_command` trigger with a [declared action](upgrades.md#declared-actions-instead-of-commands).
  Rename the [actions that create and describe Work Items](upgrades.md#actions-that-create-and-describe-work-items): `github_issue_create` is now `work_item_create`, and `github_issue_description_update` is now `work_item_description_update`.
  Change every Stage that names the description as the requirement when Omnigrex wrote it, so that it also does when an agent wrote it: the description of a Started Work Item now has an agent as its author.
  Follow the other steps there too, for your own Dispatcher Profile and Stages and for your own comments.
  Take your copies of the [changed templates](upgrades.md#actions-that-create-and-describe-work-items) again too, as step 4 there says.
  In `started_by`, replace `github_label` with `human`, and add `close_on_merge: false` where a Work Item must stay open [after its pull request was merged](upgrades.md#starts-by-a-person-and-closing-after-a-merge).
  Merge these changes when you deploy the new release, not before, also in a repository without a publish Stage, because the earlier release rejects `work_item`, `omnigrex_action`, `review`, `work_item_create`, `work_item_description_update`, `human`, and `close_on_merge`.
  Then also remove the comment that repeats the [Human Handoff notice](upgrades.md#human-handoff-notices).
- An Issue with unfinished work still carries its binding label, which starts nothing by itself: close its pull request without merging it, then remove the label and add it again.

## Before you start

Read the selected Release notes and the [installation guide](installation.md) for the release you deploy.
Agree on a cutover window with the repository owners and users of every managed repository.
Each repository needs a Workflow Definition before anyone can start work after the cutover, so repository owners prepare the changes in [Prepare the repositories](#prepare-the-repositories) in advance.
Legacy Agent Sessions are not continued: work that is unfinished at the cutover starts again in a fresh Agent Session.

## 1. Quiesce the legacy installation

Ask users to stop adding `omnigrex:run` and `omnigrex:plan`.
Let running work reach `omnigrex:pr-ready` or `omnigrex:needs-human`, or close the Issue of work that should stop now.
Then stop accepting webhooks at ingress, stop the orchestrator, and prove that no managed Runtime Process remains, as [Stop writers](backup.md#stop-writers) describes.

## 2. Back up the legacy installation

Create a coordinated recovery set with [Back up an installation](backup.md), including `.env`, secrets, compatibility artifacts, the deployed commit, and every image digest.
This recovery set is the only way back to the legacy release; keep it until the new installation has run real work.

## 3. Provide fresh storage

Omnigrex 2.0 needs fresh PostgreSQL, runtime-state, workspace, and tool volumes, and for Microsandbox a fresh native home and namespace, as the [supported baseline](requirements.md#supported-release-baseline) requires.
The default volume and network names are fixed, so a new installation in the same Compose project would reuse the legacy volumes.
Either remove the legacy volumes once the recovery set is verified, or keep them and override every storage, network, and native namespace name as for a [parallel installation](installation.md#2-stage-deployment-files).
Deleting the legacy state is your decision; afterwards the recovery set is the only copy.
Never point Omnigrex 2.0 at the legacy database.

## 4. Update the GitHub Apps

Add the **Push** event to the Developer App's subscriptions, as [Configure GitHub Apps](github-apps.md#developer-app) lists; repository doctor requires it in every installation, and a `github_push` Workflow trigger, such as the one in the development Workflow, depends on it.
The permissions of both Apps and their installations are unchanged, and the App identities, private keys, and webhook secret stay the same.

## 5. Update the deployment configuration

Stage the release's deployment files as [installation](installation.md) describes, and carry over the legacy `.env` values that still apply.
Reconcile them with [deployment configuration](../reference/deployment-configuration.md):

- `OMNIGREX_ASSIGNMENT_RETENTION_DURATION` is removed; set `OMNIGREX_PARTICIPANT_RETENTION_DURATION` instead if you had changed the 30-day default.
- `OMNIGREX_TERMINAL_CORROBORATION_DURATION` is removed with the legacy terminal verification.
- `OMNIGREX_INFRASTRUCTURE_RETRY_LIMIT` is new; its default of 1 retries a Turn that failed for an infrastructure cause once, as the legacy Workflow did.

A removed setting that is still present in `.env` is ignored.

## 6. Start and verify

If an earlier installation left `omnigrex/w-*` or `omnigrex/publish/w-*` branches in a managed repository, first remove its [leftover branches](upgrades.md#leftover-branches).
Start the selected bundle on the fresh storage and verify it as [Verify and hand over](installation.md#7-verify-and-hand-over) describes: readiness, repository doctor with every line `PASS` for each managed repository, and a real webhook delivery answered with HTTP `202 Accepted`.
Then reopen ingress and ask each repository's users to start one small Work Item with its binding label, as [Your first Work Item](../users/first-work-item.md) describes.

## Prepare the repositories

Each repository owner adds at least one Workflow Definition `.omnigrex/workflows/<name>.yaml` to the default branch.
The [development Workflow](../repository-owners/development-workflow.md) reproduces the legacy Workflow; copy its Definition, which declares the legacy labels, such as `omnigrex:pr-ready` and `omnigrex:needs-human`, as its state indicators.
Every agent Stage names an Agent Profile of `.omnigrex/team/`, and several Profiles may share a Role.
Repository doctor and binding share the validation of the repository configuration at one default-branch commit: every Workflow Definition, with the rules of its labels and state indicators, and every Agent Profile.
Binding also rejects labels for reasons doctor cannot see (no Definitions, an unknown Workflow name, a closed Issue, a `started_by` without `human`, an active Attempt of another Workflow, a merged Change Proposal), and doctor also qualifies runtimes and environments.
Every Definition needs a Stage on `workflow.started`: one without it makes the whole set invalid, so doctor fails, the binding of every Workflow of the repository is rejected, and resumes and reactivations of its Work Items are refused.
A publish Stage names its Work Item with `{work_item}` and `{source_work_item}`; a Definition that still uses the [removed placeholders](upgrades.md#placeholders-of-publish-stages) `{issue}` or `{source_issue}` makes the whole set invalid too.
So does a Stage that takes the former input `issue` instead of `work_item`, and no agent has the former tools `get_issue`, `list_issue_comments`, `comment_on_issue`, and `list_pull_request_reviews`; see the [renamed input and agent tools](upgrades.md#renamed-input-and-agent-tools) and the [review tool](upgrades.md#review-trigger-and-review-tool).
A `github_command` or `github_pull_request_review` trigger makes it invalid as well: use a [declared action](upgrades.md#declared-actions-instead-of-commands) or the trigger [`review`](upgrades.md#review-trigger-and-review-tool) instead.
So does `github_label` in `started_by`, which is now [`human`](upgrades.md#starts-by-a-person-and-closing-after-a-merge), and so do the former [actions](upgrades.md#actions-that-create-and-describe-work-items) `github_issue_create` and `github_issue_description_update`.
`.omnigrex/review-policy.yaml` no longer controls review scheduling and nothing reads it: a `github_checks` Stage of the Workflow gates review on CI instead, so the file can be deleted.
The [planned-development Workflow](../repository-owners/planning-workflow.md) adds a planning Stage before the development Stages, and the [new-Issue planning](../repository-owners/new-issue-planning.md) template plans in a separate Workflow that publishes the plan as a new Work Item; see the [planning guide](../users/planning.md).

## Legacy Issues and Pull Requests

The new installation has no record of legacy Workflows.
Labels, commands, reviews, and pushes on a legacy Issue or Pull Request start nothing, and the legacy labels stay until a person removes them.
Users now start work by adding the binding label `omnigrex:workflow:<name>`; `omnigrex:run` resumes a Work Item in Human Handoff or restarts a dormant one.
To continue unfinished legacy work, close its legacy Pull Request without merging it, because the new Work Item never adopts it, then add the binding label to the Issue.
The new Work Item starts on a new branch `omnigrex/w-<n>` from the default branch, opens a new Pull Request from it, and does not use the legacy branch; to keep commits of the legacy branch, name it in the Issue.
For further work on a legacy change that was already merged, open a new Issue instead of binding the old one.

## Roll back

To return to the legacy release, stop Omnigrex 2.0, then [restore](restore.md) the legacy recovery set with the previous release and its configuration.
Remove the **Push** subscription from the Developer App, because the legacy release's repository doctor requires the exact legacy event set.
