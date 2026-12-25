# Replace a legacy installation

[Operator guide](README.md) · [Backup](backup.md) · [Upgrades](upgrades.md)

The legacy release has one Workflow in its code; now each repository defines its Workflows under `.omnigrex/workflows/`.
There is no migration path from legacy Workflows or their ledger: the cutover is a fresh installation on an empty database, as [decision 0084](../decisions/0084-cut-over-to-the-configurable-coordinator-by-fresh-installation.md) records.
Startup refuses a database that holds the migration history of an earlier schema baseline, with an error that contains `database holds the migration history of an earlier baseline`, and never converts or deletes it.
Follow this procedure once per legacy installation.
An installation whose repositories have Workflow Definitions already follows [Upgrade to the release that brings the UI](upgrades.md#upgrade-to-the-release-that-brings-the-ui) instead.

## Before you start

Read the selected Release notes and the [installation guide](installation.md) for the release you deploy.
Agree on a cutover window with the repository owners and users of every managed repository.
Prepare the [deployment configuration](#5-update-the-deployment-configuration) in advance too, with its check of the images, so nothing is taken down for a configuration that cannot start.
Each repository needs a Workflow Definition before anyone can start work after the cutover, so repository owners prepare the changes in [Prepare the repositories](#prepare-the-repositories) in advance.
Legacy Agent Sessions are not continued: work that is unfinished at the cutover starts again in a fresh Agent Session.

## 1. Quiesce the legacy installation

Ask users to stop adding `omnigrex:run` and `omnigrex:plan`.
Let running work reach `omnigrex:pr-ready` or `omnigrex:needs-human`, or close the Issue of work that should stop now.
Then stop accepting webhooks at ingress, stop the orchestrator, and prove that no managed Runtime Process remains, as [Stop writers](backup.md#stop-writers) describes.

## 2. Back up the legacy installation

Create a coordinated recovery set with [Back up an installation](backup.md), including `.env`, secrets, compatibility artifacts, the deployed commit, and every image digest.
This recovery set is the only way back to the legacy release; keep it until the new installation has run real work.
Do not restart the deployment, with which the backup procedure ends.
Run `docker compose down` in the legacy deployment directory with its `COMPOSE_FILE` instead: it stops PostgreSQL too, whose volume cannot be removed while a container has it, and keeps the volumes.

## 3. Provide fresh storage

The new installation needs fresh PostgreSQL, runtime-state, workspace, and tool volumes, and for Microsandbox a fresh native home and namespace, as the [supported baseline](requirements.md#supported-release-baseline) requires.
The default volume and network names are fixed, so a new installation in the same Compose project would reuse the volumes of the earlier one.
Either remove those volumes once the recovery set is verified, or keep them and override every storage, network, and native namespace name as for a [parallel installation](installation.md#2-stage-deployment-files).
To remove them, name each one, here with the default names, and for Microsandbox also `omnigrex-microsandbox`:

```sh
docker volume rm omnigrex-postgres omnigrex-runtime-state omnigrex-workspaces omnigrex-mise
```

Never use `docker compose down -v` for it, because that also removes `omnigrex-provider-auth`, the volume with the [ChatGPT sign-in](provider-authentication.md#renewal-and-storage), which the new installation can go on using.
Deleting the earlier state is your decision; afterwards the recovery set is the only copy.
Never point the new installation at the earlier database.

## 4. Update the GitHub Apps

Add the **Push** event to the Developer App's subscriptions, as [Configure GitHub Apps](github-apps.md#developer-app) lists; repository doctor requires it in every installation, and a `github_push` Workflow trigger, such as the one in the development Workflow, depends on it.
The permissions of both Apps and their installations are unchanged, and the App identities, private keys, and webhook secret stay the same.

## 5. Update the deployment configuration

Stage the release's deployment files in a directory of its own, as [installation](installation.md#2-stage-deployment-files) describes, and carry over the legacy `.env` values that still apply, the files in `secrets/`, and Compose files of your own.
Take `OMNIGREX_ORCHESTRATOR_IMAGE`, `OMNIGREX_PI_IMAGE`, and `OMNIGREX_PI_PLATFORM` from the [selected Release](installation.md#3-resolve-and-provision-images) instead, and leave `OMNIGREX_RUNTIME_PROFILE_COMPATIBILITY_RESULTS_FILE` empty: the legacy images would start the legacy release on the fresh database.
Compare the effective images and platform with the selected Release, with the command under [Configure Apps, secrets, and ingress](installation.md#4-configure-apps-secrets-and-ingress), because an exported variable overrides `.env`.
Pull with `docker pull --platform=linux/amd64` also every image that the `.omnigrex/environment.yaml` of a managed repository will name.
The files in `secrets/` must keep their [group and mode](secrets.md#secret-file-group), and the new directory exists already, so copy its content with `sudo cp -Rp /path/to/legacy/secrets/. secrets/`.
Compare the files with `sudo ls -ln secrets/`, because `docker compose config` does not notice a missing one.
Reconcile the `.env` values with [deployment configuration](../reference/deployment-configuration.md):

- `OMNIGREX_ASSIGNMENT_RETENTION_DURATION` is removed; set `OMNIGREX_PARTICIPANT_RETENTION_DURATION` instead if you had changed the 30-day default.
- `OMNIGREX_TERMINAL_CORROBORATION_DURATION` is removed with the legacy terminal verification.
- `OMNIGREX_INFRASTRUCTURE_RETRY_LIMIT` is new; its default of 1 retries a Turn that failed for an infrastructure cause once, as the legacy Workflow did.

A removed setting that is still present in `.env` is ignored.

## 6. Start and verify

If an earlier fresh installation left `omnigrex/w-*` or `omnigrex/publish/w-*` branches in a managed repository, first remove its [leftover branches](upgrades.md#leftover-branches).
For Microsandbox, first pull into the fresh native home, which holds no image, the Pi image and every image that the `.omnigrex/environment.yaml` of a managed repository will name, as [Provision exact images](backends.md#provision-exact-images) describes.
Start the selected bundle on the fresh storage, as [installation](installation.md#6-start-the-selected-bundle) describes, with ingress still closed, but leave the `doctor` command until the prepared changes are merged.
With a ChatGPT subscription, [sign in](provider-authentication.md#sign-in) again if the volume with the sign-in is new.
Let the repository owners merge their prepared changes, and require readiness and a repository doctor with every line `PASS` for each managed repository.
Then reopen ingress, write a comment on any Issue of a managed repository, and require that the Developer App's Advanced page shows its delivery with HTTP `202 Accepted`.
Do not redeliver a webhook from before the cutover, because an old one of a label could start work.
Turn [the UI](omnigrex-ui.md) on, if people are to work in it.
Then ask each repository's users to start one small Work Item, in the UI or with the binding label on an Issue, as [Your first Work Item](../users/first-work-item.md) describes.

## Prepare the repositories

Each repository owner adds at least one Workflow Definition `.omnigrex/workflows/<name>.yaml` to the default branch.
When the selected Release has another Pi image than the legacy installation, a repository with a [development environment](../repository-owners/development-environments.md) of its own also needs an image that is built from the new one: qualify and publish it, and put its new digest into the same change, as [Runtime Profile image change](upgrades.md#runtime-profile-image-change) describes.
The [development Workflow](../repository-owners/development-workflow.md) reproduces the legacy Workflow; copy its Definition, which declares the legacy labels, such as `omnigrex:pr-ready` and `omnigrex:needs-human`, as its state indicators.
Every agent Stage names an Agent Profile of `.omnigrex/team/`, and several Profiles may share a Role.
Repository doctor and binding check all Definitions and Profiles together, and one invalid file makes every Workflow of the repository unusable; [Agent Profiles](../reference/repository-configuration.md#agent-profiles) says what each of them checks.
A name of an earlier configurable release in a Definition makes the set invalid too; [What to change in your Definitions, Profiles, and skills](upgrades.md#what-to-change-in-your-definitions-profiles-and-skills) lists them.
[Check the prepared Definitions](upgrades.md#check-the-prepared-definitions) before the cutover window.
`.omnigrex/review-policy.yaml` no longer controls review scheduling and nothing reads it: a `github_checks` Stage of the Workflow gates review on CI instead, so the file can be deleted.
The [planned-development Workflow](../repository-owners/planning-workflow.md) adds a planning Stage before the development Stages, and the [new-Issue planning](../repository-owners/new-issue-planning.md) template plans in a separate Workflow that publishes the plan as a new Work Item; see the [planning guide](../users/planning.md).

## Legacy Issues and Pull Requests

The new installation has no record of legacy Workflows.
Labels, commands, reviews, and pushes on a legacy Issue or Pull Request start nothing, and the legacy labels stay until a person removes them.
Users now start work [in the UI](../users/first-work-item.md), if you turned it on, or by adding the binding label `omnigrex:workflow:<name>` to an Issue.
**Resume** in the UI, or the label `omnigrex:run`, resumes a Work Item in Human Handoff or restarts a dormant one.
To continue unfinished legacy work, close its legacy Pull Request without merging it, because the new Work Item never adopts it, then add the binding label to the Issue, or describe what is left in a new Work Item in the UI.
The new Work Item starts on a new branch `omnigrex/w-<n>` from the default branch, opens a new Pull Request from it, and does not use the legacy branch; to keep commits of the legacy branch, name it in the description.
For further work on a legacy change that was already merged, create a new Work Item or Issue instead of binding the old one.

## Roll back

To return to the legacy release, close ingress and take the new installation down with `docker compose down`.
Close the pull requests from its branches `omnigrex/w-<n>` and `omnigrex/publish/w-<n>/<stage>`, and delete those branches, because the legacy release does not know them.
Then [restore](restore.md) the legacy recovery set with the previous release and its configuration.
Remove the **Push** subscription from the Developer App, because the legacy release's repository doctor requires the exact legacy event set.
