# Upgrade an installation

[Operator guide](README.md) · [Backup](backup.md) · [Restore](restore.md)

Read the selected Release notes, breaking changes, and explicit upgrade requirements before every upgrade.
A fresh-install smoke does not prove historical upgrade compatibility; follow a fresh-install requirement when declared, and treat unknown paths as unqualified.
Create a coordinated backup before every application, PostgreSQL, or Runtime Profile upgrade.
Use the same backend, logical namespace, protected images, and selected Compose file set throughout.

## Installations that need a fresh database

<a id="publication-association-upgrade-precondition"></a>
<a id="execution-platform-cutover-precondition"></a>

Some releases start from a new clean schema baseline, for which there is no migration path: they need a fresh installation on an empty database.
Startup refuses a database that holds the migration history of an earlier baseline, without converting or deleting it, so never point such a release at the database of an earlier installation.

- An installation with the legacy code-defined Workflow follows [Replace a legacy installation](omnigrex-2-cutover.md).
- An installation whose repositories have Workflow Definitions already follows [Upgrade to the release that brings the UI](#upgrade-to-the-release-that-brings-the-ui).

The earlier publication-association and execution-platform upgrade preconditions applied only to databases with the legacy migration history.

## Upgrade to the release that brings the UI

From this release on, Omnigrex owns the Work Items with their conversations, and a GitHub Issue only mirrors one ([decision 0106](../decisions/0106-own-work-items-in-omnigrex.md)).
So it needs an empty database, and it changes the names that Workflow Definitions, Agent Profiles, and skills use.
Deploy the new version and merge the changed files in one step: each version rejects the Definitions of the other one, and a single invalid Definition makes every Workflow of its repository unusable.

**What you lose.**
The new version starts without any of your Work Items: it knows nothing of their state, questions and answers, plans, and Agent Sessions, and shows none of them in the UI.
There is no import.
What is on GitHub stays: the Issues with their comments, the pull requests, and the plans that were published into the repository.
So finish what you can before the upgrade, and publish or copy a plan that you still need.
The backup of step 4 can bring the earlier version back, but not its Work Items into the new one.

1. **Prepare the host and the repositories.**
   The Compose files of this release need Docker Engine 28 and Docker Compose 2.33.1 or newer, as [the requirements](requirements.md#host-prerequisites) say.
   Compare yours with `docker version` and `docker compose version`, and update them before step 2: an update of Docker Engine can restart the running installation.
   For every managed repository, prepare a pull request with the [changes to its Definitions, Profiles, and skills](#what-to-change-in-your-definitions-profiles-and-skills), and do not merge it yet.
   When the new Release has another Pi image than your installation, a repository with a [development environment](../repository-owners/development-environments.md) of its own needs an image that is built from the new one: qualify and publish it, and put its new digest into the same pull request, as [Runtime Profile image change](#runtime-profile-image-change) describes.
   Do not provision it yet: steps 2 and 7 do, and a Microsandbox home that you use now is replaced in step 5.
2. **Prepare the deployment** in a directory of its own, from the files of the new Release, as steps [2](installation.md#2-stage-deployment-files) and [3](installation.md#3-resolve-and-provision-images) of the installation describe.
   Work in a shell of its own, because `COMPOSE_FILE` and other exported variables differ.
   Nothing of this step touches the running installation.
   - Take `OMNIGREX_ORCHESTRATOR_IMAGE`, `OMNIGREX_PI_IMAGE`, and `OMNIGREX_PI_PLATFORM` from the new Release, never from your earlier `.env`: with the earlier images the earlier version starts on the empty database, and the new version then needs another empty one.
   - Leave `OMNIGREX_RUNTIME_PROFILE_COMPATIBILITY_RESULTS_FILE` empty, because the results of the earlier images can keep the new version from starting.
   - Carry over your other values, the directory `secrets/`, the Compose files of your own, such as those for storage or agent guidance, which `COMPOSE_FILE` must name again, and what these files mount, such as the directory `agent-instructions/` with your [agent guidance](agent-policy.md).
     The files in `secrets/` must keep their [group and mode](secrets.md#secret-file-group), and the new directory exists already, so copy its content with `sudo cp -Rp /path/to/earlier/secrets/. secrets/`.
     Compare the files with `sudo ls -ln secrets/`, because `docker compose config` does not notice a missing one.
     The GitHub Apps stay as they are, with their permissions, subscriptions, and keys.
   - Leave [`OMNIGREX_GITHUB_COLLABORATION`](github-collaboration.md) at `on`, so that people can go on working through GitHub and unfinished Issues can start again in step 10.
     [Turn the UI on](omnigrex-ui.md) as well, which is off without its settings, and prepare the proxy before it; the proxy starts in step 9, because it joins a network that the new version creates.
   - Search the copied agent guidance, `common.md` and the files in `roles/`, for the renamed tools and the other points of [the list that nothing reports](#what-nothing-reports), and change it there.
     Every agent gets this text from the first start on, and preflight passes whatever it says.
   - Pull with `docker pull --platform=linux/amd64` also every image that the `.omnigrex/environment.yaml` of a managed repository names, as it will be after step 8.
     For Docker that provisions it.
     For Microsandbox it only shows that the registry serves the exact image; step 7 provisions it, because step 5 replaces the native home.
   - [Check the prepared Definitions](#check-the-prepared-definitions) with the new image.
   - Compare the effective images and platform with those of the new Release, with the command under [Configure Apps, secrets, and ingress](installation.md#4-configure-apps-secrets-and-ingress): an exported variable overrides `.env`.
     After step 5, a wrong image costs another empty database or a start that fails.
3. **Finish the running work.**
   Ask people to stop adding binding labels and `omnigrex:run`.
   Let every running Attempt complete or stop in a Human Handoff, or close its Issue.
   The new installation knows nothing of the earlier Work Items, their plans, and their Agent Sessions, so finish a milestone with its slices if you can.
4. **Stop, back up, and take down the earlier version.**
   Stop it as [Stop writers](backup.md#stop-writers) describes, which closes ingress first, and create a coordinated [recovery set](backup.md#create-the-coordinated-recovery-set) with the configuration, the secrets, the deployed commit, and every image digest.
   It is the only way back.
   Do not restart the deployment, with which that section ends.
   Run `docker compose down` in the earlier deployment directory with its `COMPOSE_FILE` instead: it stops PostgreSQL too and keeps the volumes.
5. **Provide fresh storage**, as [Replace a legacy installation](omnigrex-2-cutover.md#3-provide-fresh-storage) describes, and never use the earlier database again with the new version.
6. **Remove leftover branches** of an earlier fresh installation of this version, as [Leftover branches](#leftover-branches) describes.
   The release before this one names its branches `omnigrex/issue-<number>`, which no new Work Item uses.
7. **Start the new version** from its directory, with ingress still closed.
   First repeat the comparison of the effective images from step 2, in the shell in which you start it.
   For Microsandbox, next pull into the fresh native home the Pi image and every repository image of step 2, as [Provision exact images](backends.md#provision-exact-images) describes.
   Then start it as [Start the selected bundle](installation.md#6-start-the-selected-bundle) describes, but leave out the `doctor` command, which cannot pass before step 8.
   With a ChatGPT subscription, [sign in](provider-authentication.md#sign-in) again if the volume with the sign-in is new.
8. **Merge the prepared pull requests** right after it, and run [repository preflight](health-and-diagnostics.md#repository-preflight) for every managed repository: every line must be `PASS`.
   Check [liveness and readiness](health-and-diagnostics.md#liveness-and-readiness) too.
9. **Reopen ingress and verify it.**
   Start the proxy of the UI, too, and [check that nobody gets around it](omnigrex-ui.md#check-it).
   Write a comment on any Issue of a managed repository, and require that the Developer App's Advanced page shows its delivery with HTTP `202 Accepted`.
   Do not redeliver a webhook from before the upgrade, because an old one of a binding label starts work.
   GitHub does not repeat what it could not deliver while ingress was closed, so a label that somebody added meanwhile started nothing: remove it and add it again.
10. **Start unfinished work again.**
    An Issue still has its binding label, which starts nothing by itself.
    Reopen the Issue if you closed it in step 3, close its pull request without merging it, then remove the label and add it again.
    The new Work Item takes over the title, the description, and the comments of the Issue, and works on a new branch.
    In the UI you can instead describe what is left in a new Work Item, which needs no Issue.

To roll back, close ingress and take the new version down with `docker compose down`.
Close the pull requests from its branches `omnigrex/w-<n>` and `omnigrex/publish/w-<n>/<stage>`, and delete those branches, because the restored version does not know them.
Then [restore](restore.md) the recovery set with the previous release and its configuration, and revert the merged pull requests of step 8 in the same step.
Reopen the earlier pull requests that you closed in step 10 before people resume their Work Items.
An Issue that you reopened in step 10, or on which somebody first started work with the new version, needs its binding label removed and added again, because the restored version holds it as closed or does not know it.

### What to change in your Definitions, Profiles, and skills

Copy the shipped files that you use again: all five Workflow Definitions of this repository's [`.omnigrex/workflows/`](../../.omnigrex/workflows/) changed, and in [`.omnigrex/team/`](../../.omnigrex/team/) the Profiles `dispatcher.md`, `planner.md`, and `integrity-reviewer.md`.
With the shipped `development.yaml` and `planned-development.yaml`, a person's Review that requests changes [starts the Developer](../repository-owners/development-workflow.md#when-a-person-requests-changes), and each such Review starts agents, which costs tokens.
If your repository took over the skills `omnigrex-code-review` or `omnigrex-implementation` of [`.agents/skills/`](../../.agents/skills/), copy them again too.
In files of your own, make the following changes.

A Definition with one of these former names is invalid, so doctor fails and every binding of the repository is rejected:

| Former | Now | What else to change |
| --- | --- | --- |
| Stage input `issue` | [`work_item`](../reference/repository-configuration.md#stage-inputs) | |
| Trigger `github_command` | [`omnigrex_action`](../reference/repository-configuration.md#declared-actions) | The members, as [below](#from-github_command-to-omnigrex_action) |
| Trigger `github_pull_request_review` | [`review`](../reference/repository-configuration.md#reviews) | Nothing: its values, `actor`, and `reactivates` stay |
| Action `github_issue_create` | [`work_item_create`](../reference/repository-configuration.md#outcome-guidance-and-published-output) | Nothing: its members stay; with `redact: false`, only the Work Item holds the agent's text as written, and its Issue never gets the deployment's credentials |
| Action `github_issue_description_update` | [`work_item_description_update`](../reference/repository-configuration.md#outcome-guidance-and-published-output) | As for `work_item_create` |
| `github_label` in `started_by` | [`human`](../reference/repository-configuration.md#started-work-items) | Only there: `github_label` triggers and indicators stay as they are |
| Placeholders `{issue}` and `{source_issue}` of a [publish Stage](../reference/repository-configuration.md#publish-stage-repository_publish-stages) | `{work_item}` and `{source_work_item}` | Their value is `w-12` instead of `12`, so write `#{issue}` as `{work_item}`, without the `#`; a plan goes to another path than before, such as `docs/plans/milestone-w-12.md`, and files that are published already stay where they are |

#### Check the prepared Definitions

No command checks prepared Definitions completely: only [repository preflight](health-and-diagnostics.md#repository-preflight) does, on the default branch and with the new version running.
So find as much as you can before you take the earlier version down.

1. Write the schema of the new version, and validate every Definition against it with a JSON Schema validator, here [check-jsonschema](https://check-jsonschema.readthedocs.io/) in the checkout of the repository:

   ```sh
   docker run --rm --platform linux/amd64 'REGISTRY/ORCHESTRATOR@sha256:DIGEST' workflow-schema > workflow-definition.schema.json
   check-jsonschema --schemafile workflow-definition.schema.json .omnigrex/workflows/*.yaml
   ```

   Another validator must read YAML 1.2: one that reads YAML 1.1 takes the key `on` for `true` and rejects valid files.

   The schema finds the former names of the table above, except the placeholders.
2. Search the publish Stages for `{issue}` and `{source_issue}`, which the schema accepts in `path` and `message`, and for `#{work_item}`, which gives `#w-12`.
3. Check by hand what the schema does not see:
   - Every Definition has a Stage on `workflow.started`, and something sends every event that a Stage subscribes to.
   - Every [`omnigrex_action`](#from-github_command-to-omnigrex_action) has a `description`, no `on` or `actor`, and a name that no other action of its Definition has.
   - `.omnigrex/team/` has every Agent Profile that a Stage names, with a Role that may declare the Stage's outcomes.
   - `.omnigrex/workflows/` has every Workflow that a `started_by` names, and [nothing but Definitions](../reference/repository-configuration.md#workflow-definition-files).

The schema and this list do not cover every rule, so preflight can still fail; then correct the files on the default branch and run it again.

#### What nothing reports

Search the Definitions, the Agent Profiles, the [repository skills](../repository-owners/repository-skills.md), and the operator's own [agent guidance](agent-policy.md) for the following:

1. Add the top-level member [`close_on_merge: false`](../reference/repository-configuration.md#closing-after-a-merge) to a Definition whose Work Items must stay open after their pull request was merged, whoever merges it.
   A Definition whose `merged` outcome starts a further Stage needs it, because nothing starts after the merge without it.
2. Remove a `github_comment` in `on_handoff` that only tells of the Human Handoff, because Omnigrex posts a [notice of its own](../reference/repository-configuration.md#mirroring-to-the-linked-issue).
   Keep an `omnigrex_event` there, such as the `slice.stopped` of `slice.yaml`, and delete `on_handoff` when nothing is left in it: an empty one is invalid.
   The notice always leaves the deployment's credentials out; a comment with `redact: false` did not.
3. Rename the agent tools: `get_issue` is now `get_work_item`, `list_issue_comments` is `list_conversation`, `comment_on_issue` is `post_message`, and `list_pull_request_reviews` is `list_reviews`.
   `list_reviews` returns the [Reviews](../reference/repository-configuration.md#reviews) that Omnigrex recorded as `entries`, the newest page first and older ones with `before`, and no `head_sha`; `get_pull_request` tells the current head.
4. Let instructions name the description of the Work Item and its [conversation](../reference/repository-configuration.md#the-conversation-of-a-work-item) instead of the Issue and its comments, because a Work Item may have no Issue.
   Where the description is the requirement also when Omnigrex wrote it, such as a published plan, say the same of one that an agent wrote: the description of a Started Work Item has the agent that started it as its author.
   An agent reads such a description as context otherwise.
5. Send agents to the Stage output, which `list_conversation` returns, or to the plan, which `get_plan` returns, instead of the comment that shows it: the entry of such a comment holds only its own text.
6. In the instructions of a Dispatcher, name Work Items by `W-12` instead of an Issue number.
   `list_work_items` returns `state` instead of `issue_state` and names in `depends_on` instead of keys, and the plans of `get_plan` have the member `work_item` instead of `issue`.
7. Change a comment that points to the linking comment of a created Issue, because the created Issue is a [sub-issue](../reference/repository-configuration.md#the-issue-of-a-created-work-item) instead.
   It has no binding label either, so change a search or an automation that looks for one.
8. Change names in free text and outside Omnigrex, such as in instructions, the filters of CI workflows, and rulesets:

   | Former | Now |
   | --- | --- |
   | Published milestone plan `docs/plans/milestone-<issue>.md` | `docs/plans/milestone-w-<n>.md` |
   | Work Item branch `omnigrex/issue-<number>` | `omnigrex/w-<n>` |
   | Publish Stage branch `omnigrex/publish/issue-<number>/<stage>` | `omnigrex/publish/w-<n>/<stage>` |

The operator's alerts and dashboards may need a change too: the metrics keep their names, but the `tool` attribute of `omnigrex.tool.calls` and `omnigrex.tool.duration` has the new tool names, and log messages about Started Work Items and about the end of a Work Item were removed or reworded, as were tables and columns of the coordinator, so compare what you match with [Observability](../observability/application.md).

The evidence of a review changes too: a review outcome needs a review that the Reviewer submitted with `submit_review` in the same activation of its Stage, so one that somebody submits by hand as the Reviewer App no longer counts.
An approval that somebody dismissed on GitHub before the Reviewer declared its outcome still counts; [New commits and Reviews](../users/workflow-and-labels.md#new-commits-and-reviews) says how to stop a merge instead.

### From `github_command` to `omnigrex_action`

1. Rename the member, and add the required `description`, one line that says what the action does.
2. Remove `on`: the command works on the Issue and on the Work Item's Change Proposal alike.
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

## Leftover branches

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
Before such an upgrade, let running Work Items reach one of the safe states, or expect every Work Item with an activation in flight, including one waiting for input, to hand off, and have a user resume each, which starts a new Attempt with the new Role Policy.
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
After an upgrade from a version without the UI, the usage and cost figures [stay empty](omnigrex-ui.md#usage-and-cost) until the Agent Image reports them.
Check retained image/state availability rather than assuming a healthy new Participant proves old Sessions can continue.
Record the deployed revision, digests, configured contract, qualification artifact if used, and observed outcome privately.
