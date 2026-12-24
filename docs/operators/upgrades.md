# Upgrade an installation

[Operator guide](README.md) · [Backup](backup.md) · [Restore](restore.md)

Read the selected Release notes, breaking changes, and explicit upgrade requirements before every upgrade.
A fresh-install smoke does not prove historical upgrade compatibility; follow a fresh-install requirement when declared, and treat unknown paths as unqualified.
Create a coordinated backup before every application, PostgreSQL, or Runtime Profile upgrade.
Use the same backend, logical namespace, protected images, and selected Compose file set throughout.

## Omnigrex 2.0 clean-baseline cutover

<a id="publication-association-upgrade-precondition"></a>
<a id="execution-platform-cutover-precondition"></a>

The Omnigrex 2.0 configurable-coordinator cutover replaces every earlier PostgreSQL migration with one clean schema baseline.
There is no migration path from legacy Workflows or their ledger: the cutover is a fresh installation on an empty database.
Startup and migration refuse a database that holds the migration history of any earlier baseline, without converting or deleting it.
The same holds for the release that gives Work Items their own identity: its schema is a new clean baseline, so it refuses the database of every earlier release and needs a fresh installation on an empty one.
The earlier publication-association and execution-platform upgrade preconditions applied only to databases on that legacy history.
Follow [Cut over to Omnigrex 2.0](omnigrex-2-cutover.md), and never point this release at a legacy installation's database.

### Placeholders of publish Stages

The release that gives Work Items their own identity also changes the `path` and `message` of a [publish Stage](../reference/repository-configuration.md#publish-stage-repository_publish-stages).
The placeholders `{issue}` and `{source_issue}` are gone; use `{work_item}` and `{source_work_item}` instead.
Their value is the Work Item's reference, such as `w-12`, and no longer an Issue number, such as `12`, so write `#{issue}` as `{work_item}`, without the `#`.
A plan is therefore published to another path than before, such as `docs/plans/milestone-w-12.md` instead of `docs/plans/milestone-34.md`; files that an earlier release published stay where they are.
One Definition that still uses a removed placeholder is invalid, which makes every Workflow of its repository unusable: doctor fails, and every binding is rejected.
The earlier release rejects the new placeholders in the same way, so merge the changed Definitions when you deploy the new release, not before.

### Renamed input and agent tools

The release that gives Work Items their own identity also reads the Work Item from its own [conversation](../reference/repository-configuration.md#the-conversation-of-a-work-item) instead of the Issue.
The Stage input `issue` is now `work_item`, and the agent tools `get_issue`, `list_issue_comments`, and `comment_on_issue` are now `get_work_item`, `list_conversation`, and `post_message`.
A Definition that still takes `issue` is invalid, with the same effect as a removed placeholder, and an instruction that names a former tool sends its agent to a tool that does not exist.
Search the Stage instructions, the Agent Profiles, and the [repository skills](../repository-owners/repository-skills.md) for the former tool names too: nothing rejects them there.
In your own copies, also change an instruction that sends an agent to a comment of Omnigrex's for an agent's output or a plan, because the conversation no longer holds that text in the comment's entry: `list_conversation` returns the Stage output, and `get_plan` the plan.
Merge the changed Definitions and Agent Profiles when you deploy the new release, not before, because the earlier release rejects `work_item`.
This applies to every managed repository, also to one without a publish Stage.

### Human Handoff notices

Omnigrex posts a notice of every Human Handoff on the Linked Issue itself, with the cause, the agent's reason or output, and how to resume.
The shipped templates therefore no longer have a `github_comment` in `on_handoff`.
Remove yours from the Definitions of every managed repository, or the Issue says the same twice; keep one only when it says something else.
Keep an `omnigrex_event` in `on_handoff`, such as the `slice.stopped` of `slice.yaml`.
When the comment was the only action, delete `on_handoff` itself: an empty `on_handoff` makes the Definition invalid, which makes every Workflow of its repository unusable.
Remove the comment when you deploy the new release or later, not before, because the earlier release posts no notice of its own.
A Definition that still has the comment stays valid.
The notice always leaves the deployment's credentials out; a comment with `redact: false` did not.

### Declared actions instead of commands

The same release replaces the trigger `github_command` with [`omnigrex_action`](../reference/repository-configuration.md#declared-actions).
A Definition that still has a `github_command` trigger is invalid, with the same effect as a removed placeholder.
Change every such trigger in the Workflow Definitions of every managed repository:

1. Rename `github_command` to `omnigrex_action`, and add the required `description`, one line that says what the action does.
2. Remove `on`: the command now works on the Issue and on the Work Item's Change Proposal alike.
   Where one Stage took the command in both places, with two triggers, keep one action, because two of the same name are invalid.
   Where one Stage took a command on the Issue and another took the same command on the Change Proposal, give the two actions different names.
3. Remove `actor`: every person with repository write permission can run the command.
   Where only a maintainer may start the Stage, use a `github_label` trigger with `actor` instead of the action.
   A label carries no text, so make the `comment` input of that Stage optional or remove it.
4. Add `input: required` or `input: none` where the action needs a text or takes none; without `input` the text is optional, as before.

For example, change this trigger:

```yaml
  - github_command: polish
    reactivates: true
```

to this one:

```yaml
  - omnigrex_action: polish
    description: Polish the wording of the greeting.
    reactivates: true
```

People keep writing `/omnigrex <name>` as before.
Merge the changed Definitions when you deploy the new release, not before, because the earlier release rejects `omnigrex_action`.
The shipped templates `planned-development.yaml` and `milestone.yaml` already declare their actions, so copy them again or change your own copies.

### Starts by a person and closing after a merge

In [`started_by`](../reference/repository-configuration.md#started-work-items), the entry `human` replaces `github_label`, because it admits a start by a person whatever the way: today by the binding label, and in Omnigrex itself once a later release has its UI.
A Definition that still lists `github_label` there is invalid, with the same effect as a removed placeholder.
Change it in every Definition that has a `started_by`, and leave every `github_label` trigger, action, and indicator as it is:

```yaml
started_by:
  - human
```

The same release closes a Work Item and its Issue [after its pull request was merged](../reference/repository-configuration.md#closing-after-a-merge), also when a person merges it.
Add the top-level member `close_on_merge: false` to a Definition whose Work Items must stay open then.
A Definition whose `merged` outcome starts a further Stage needs it: without it, nothing starts after the merge.
Merge both changes when you deploy the new release, not before, because the earlier release rejects `human` and `close_on_merge`.
The shipped template `slice.yaml` already lists `human`.

### Review trigger and review tool

The same release keeps the [Reviews](../reference/repository-configuration.md#reviews) of a Change Proposal in the conversation of its Work Item.
Change these in every managed repository when you deploy it, not before, because the earlier release rejects the new trigger:

1. Rename the trigger `github_pull_request_review` to `review` in the Workflow Definitions; its values `approved` and `changes_requested`, `actor`, and `reactivates` stay.
   A Definition that still has the former trigger is invalid, with the same effect as a removed placeholder.
2. Rename the agent tool `list_pull_request_reviews` to `list_reviews` in the Stage instructions, the Agent Profiles, and the repository skills; nothing rejects the former name there.
   The new tool returns the Reviews as Omnigrex recorded them, as `entries` with a verdict and the judged commit, the newest page first, and reads older ones with `before`.
   It returns no `head_sha`; `get_pull_request` tells the current head.

The shipped templates use neither, so they need no change for this.
A review outcome now needs a review that the Reviewer submitted with `submit_review` in the same activation of its Stage.
A review that somebody submits by hand as the Reviewer App no longer counts.
An approval that somebody dismissed on GitHub before the Reviewer declared its outcome still counts; [Changed Pull Request heads](../users/workflow-and-labels.md#changed-pull-request-heads) says how to stop a merge instead.

### Actions that create and describe Work Items

The same release replaces two actions of Workflow Definitions.
Change them in every managed repository when you deploy it, not before, because the earlier release rejects the new names:

1. Rename `github_issue_create` to [`work_item_create`](../reference/repository-configuration.md#outcome-guidance-and-published-output), and `github_issue_description_update` to `work_item_description_update`; their members stay.
   One of them means less than before: with `redact: false`, only the Work Item holds the agent's text as written, and the Issue never gets the deployment's credentials.
   A Definition that still has a former name is invalid, with the same effect as a removed placeholder; the error calls the former name an `unknown member`.
2. Change the instructions of your own Dispatcher Profile and Stages: agents read Work Items by names such as `W-12` instead of an Issue number.
   `list_work_items` returns `state` instead of `issue_state` and names in `depends_on` instead of keys, and the plans of `get_plan` have the member `work_item` instead of `issue`.
3. Change the instructions of your own Stages that name the description as the requirement when Omnigrex wrote it: the description of a Started Work Item now has the agent that started it as its author, so name it as the requirement also when an agent or Omnigrex wrote it, as `slice.yaml` does.
   Nothing reports a Stage that you miss: its agent reads such a description as context.
4. Copy `planning.yaml`, `planned-development.yaml`, `milestone.yaml`, `slice.yaml`, and `team/dispatcher.md` again or change your own copies, because all of them changed.
5. Change a comment of your own that points to the linking comment of a created Issue: Omnigrex posts none any more, and the created Issue is a sub-issue instead.

The Issue of a Started Work Item no longer has the binding label of its Workflow, so change a search or an automation of yours that reads it there.
Both actions change the Work Item in Omnigrex, and its Issue follows a moment later; a failure of GitHub no longer moves the Work Item to Human Handoff.

### Leftover branches

The references `W-<n>` of an empty database start at `W-1` again, and those of a restored database continue after its last Work Item, so new Work Items get numbers that earlier ones already used.
A new Work Item continues a branch `omnigrex/w-<n>` that already exists, even when an unrelated Work Item left it.
Before you start the orchestrator on an empty database or on a restored older backup, do this in every managed repository:

1. Find the leftover branches: on an empty database, all `omnigrex/w-<n>` and `omnigrex/publish/w-<n>/<stage>` branches; after a restore, only those whose `<n>` is higher than the [highest restored number](restore.md#remove-leftover-branches).
2. Close the open pull requests from the leftover branches.
3. Delete the leftover branches.

For the same reason, connect a repository to one installation only: two installations would give the same branch to different Work Items.

## Orchestrator-only upgrade

An ordinary orchestrator-only upgrade leaves the checked-in Pi bundle selection, installation Pi digest/platform, and repository development-image pins unchanged.
For copyable image/platform settings, use the [qualified source-run guidance](installation.md#3-resolve-and-provision-images) for your selected Release, not the early publication table or the latest built Pi candidate.
These snippets do not replace installation credentials or authorize repository environment adoption.

The authoritative selection is `agent/pi/selected-bundle.json`, also captured in schema-2 release `build.json` as `pi_bundle`; it is independent of the orchestrator commit and unselected checkout runtime candidates.
Compare the selected bundle and all other immutable process-contract changes before treating an upgrade as orchestrator-only.
Retained Participants resolve their exact original canonical contracts from the ledger; do not reconstruct them from the selection.
Record the current commit and images, download and checksum the target Release assets, then stage its common bundle, selected overlay, and environment example, then update the orchestrator digest.
Reconcile configuration changes against [deployment settings](../reference/deployment-configuration.md).

Preserve historical compatibility artifacts as recovery evidence.
Configure `OMNIGREX_RUNTIME_PROFILE_COMPATIBILITY_RESULTS_FILE` only when its results target the exact contract constructed by the new orchestrator.
For the 128-to-512 PID-default change within `pi-rpc/v2`, an artifact targeting the earlier contract is stale even if image/platform are unchanged.
Clear the optional import setting or replace it with separately qualified results targeting the exact new contract before deploying.
Clearing import does not delete ledger results, rebind Participants, or authorize migration.
Never edit an artifact's target hash to force a match.

```sh
docker compose config --quiet
docker compose up --wait
```

Startup applies forward-only embedded PostgreSQL migrations under an advisory lock.
There are no down migrations; do not downgrade the database in place.
Rollback after migration requires the coordinated pre-upgrade database/state recovery set and previous application/configuration.

For a PostgreSQL major version change, logically dump and restore into a new volume using the target version.
Do not reuse the physical data volume across major versions.

### Role Policy changes hand off in-flight activations

An activation freezes its Role's MCP tool grant at its first Turn submission, and every later Turn request of the same activation, such as a queued, retried, or continued Turn, must still match the current Role Policy at launch.
An upgrade that changes a Role Policy, as the release that adds `get_plan` to every Role does, therefore fails such a Turn of an activation started before the upgrade as a prerequisite conflict, which is never retried, and moves its Work Item to a `TURN_FAILED` [Human Handoff](../users/human-handoffs.md).
Only a Work Item without an active Stage, such as one idle between Stages, one in a Human Handoff, or one that ended, is safe across such an upgrade.
A Work Item waiting for input is not: the answer continues its activation with the grant frozen before the upgrade, so it hands off when answered.
Before such an upgrade, let running Work Items reach one of the safe states, or expect every Work Item with an activation in flight, including one waiting for input, to hand off, and have a user resume each with `omnigrex:run`, which starts a new Attempt with the new Role Policy.
Check the Release notes for a Role Policy change.

## Runtime Profile image change

### Pi 1.10.0 selection

This revision selects the qualified Pi 1.10.0 bundle instead of Pi 1.4.0; it is not an orchestrator-only upgrade.
Before using it, require normal main-push product packaging, release-readiness receipt validation, and both Docker/Microsandbox deployment smokes for the exact published orchestrator/selected-Pi pair.
The [selection evidence](../contributors/pi-1.10.0-selection.md) records pre-merge qualification, not completion of those post-merge gates or any installation rollout.
Provision the selected exact Pi digest and qualify/provision matching repository development images, then follow the coordinated cutover below.
Retained Participants must keep their original images and full ledger contracts available, including Pi 1.4.0; do not rebuild them from this checkout or replace their inventories with the new selection.

### Normal rollout without Session migration

Establishing the initial explicit baseline is itself a coordinated cutover if existing repository images contain a different formerly checkout-selected runner.
Do not assume the latest published development image or this repository's existing pin satisfies the initial selection.
Qualify and explicitly adopt selected-bundle-derived images before resuming fresh admission; no deployment reset or Session disposal is involved.

New Participants select the newly configured image and start independent Agent Sessions; existing Participants retain their exact original image, platform, and versioned contract.
A normal supported Pi image rollout does not require source-to-candidate Session qualification or generating/importing a Pi compatibility artifact.
This does not waive release qualification, exact image/resource validation, or repository preflight.
See [decisions 0009](../decisions/0009-pin-participant-images-and-use-working-revision-tools.md) and [0012](../decisions/0012-qualify-repository-environments-without-rebinding-sessions.md).

1. Build and qualify the deliberate R2 bundle and all required derived repository images on the selected backends before changing selection.
   Initial fresh production admission is Linux/amd64 only; local arm64 candidates are not qualified production selections.
2. Create the coordinated pre-upgrade [backup](backup.md) and record exact images, contracts, configuration and revision.
   Provision R2 images in the backend before the switch and retain every protected R1 image and its ledger contract.
3. Pause admission of new work using existing operational controls while deploying the reviewed bundle selection and updating installation `OMNIGREX_PI_IMAGE`/`OMNIGREX_PI_PLATFORM` and trusted-default-branch repository image pins.
   Coordinate [repository-owner promotion](../repository-owners/development-environments.md#qualify-and-promote); changing the installation golden image does not update repository pins.
   There is no overlap admitting R1 and R2 for new Participants, no automatic pin repair, and no runtime installation into an old image.
4. Preserve optional compatibility artifacts as historical evidence; clear an obsolete import setting or replace it with separately qualified evidence targeting the new exact contract/backend.
   Clearing import does not delete ledger evidence or rebind Participants; never edit target hashes to force a match.
5. Validate Compose, deploy, require readiness, and run [repository preflight](health-and-diagnostics.md#repository-preflight) for every managed repository before resuming new work.
   A resource mismatch means provision/qualify the correct self-contained image and explicitly promote its pin, not bypass the bounded checks.

Existing R1 Participants continue Sessions and receive new Agent Turns in their original images with unchanged binding hashes, platform, inventory and Agent Session identity.
This includes retained arm64 Participants without a current arm64 production selection.
A Reviewer first created after the cutover requires R2 even when its existing Developer remains on R1.
Do not wait for all R1 Participants to finish merely because an image changed; protect their images until collection.
Actual protocol, Session, API or configuration incompatibilities can impose separate release prerequisites and must be assessed explicitly.
A runtime/repository-image migration belongs in upgrade prerequisites and does not automatically make a release breaking or authorize deleting state.

### Optional copied-state compatibility qualification

Use [Pi upgrade qualification](../contributors/runtime-qualification.md#pi-upgrade-and-state-recovery-qualification) in CI or a separate source checkout when source-to-candidate compatibility evidence is wanted.
Provision actual exact source/candidate registry images and supply the trusted canonical source contract when immutable fields differ, including historical PID budgets.
The gate tests Session Continuation and History Replay on isolated copies, not protected live Sessions.
Results are direction-sensitive and scoped to exact images, platforms, Runtime Profile contracts, state format, and backend family/contract version; they do not prove reverse rollback compatibility.

To import successful evidence, transfer the private JSON artifact to an absolute host path outside the downloaded deployment directory and set `OMNIGREX_RUNTIME_PROFILE_COMPATIBILITY_RESULTS_FILE` to that path.
Startup and doctor validate supplied results against the exact configured target contract and backend version; an obsolete optional setting can block deployment even though no artifact is required for the normal rollout.
Importing records compatibility only: it does not authorize or implement live Session migration, Participant rebinding, in-place state conversion, or restoring source state into a candidate-bound Participant.
There is no supported command to perform those operations.
See [decision 0017](../decisions/0017-bind-pi-qualification-to-backend-contracts.md).

### Rollback limits

Do not treat optional qualification, even in the reverse direction, as a supported in-place rollback or Session migration procedure.
The supported safe rollback is coordinated pre-upgrade restore with the previous deployment configuration.
New orchestrators may understand contracts older orchestrators cannot read; preserve a compatible orchestrator for recovery.
See [decision 0029](../decisions/0029-preserve-historical-pid-budgets-and-size-new-participants.md).

## Verify the upgrade

Require [readiness and repository preflight](health-and-diagnostics.md), verify ingress if changed, and run controlled work appropriate to the upgrade.
Check retained image/state availability rather than assuming a healthy new Participant proves old Sessions can continue.
Record the deployed revision, digests, configured contract, qualification artifact if used, and observed outcome privately.


## Conversation contract cutover

> **Legacy Workflow.** This cutover applied to the legacy code-defined Workflow, which this revision does not provide.
> See the [current status](../README.md#current-status).

The short-reference and explicit-assessment contract in [decision 0062](../decisions/0062-use-short-conversation-references-and-explicit-assessments.md) is a clean compatibility boundary.
Before upgrading to this contract, finish or explicitly stop all active Workflows using existing lifecycle controls.
Do not upgrade while an old-format question, checkpoint or acknowledgment publication is interrupted or uncertain: reconcile it under the old deployment first or explicitly stop the affected Workflow.
Retain historical records, but do not expect UUID commands, reference backfill, old-renderer reconciliation or continuation of old-format publications across the upgrade.
Do not delete history or automatically reactivate completed Workflows.
Evaluate the new contract on fresh Work Items, including a separately authorized post-deployment real-provider conversation assessment; deterministic fixtures alone do not establish tone or semantic interpretation quality.
Within the new contract, publication freezes exact rendered payloads before external effects and retains exact-operation recovery after restart.
An acknowledgment reservation whose POST outcome is uncertain is reconciled against its frozen artifact; absence is not permission to repost, and admission deduplication does not prove visible receipt delivery.
A proven client rejection (for example a rate-limit response) durably releases only that POST attempt, allowing a delivery retry to reserve the same frozen receipt again.
Timeouts, server failures, transport failures and lost responses do not release ownership; stale rejection reports cannot release a later attempt.
