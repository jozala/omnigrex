# Start an installation over

[Operator guide](README.md) · [Installation](installation.md) · [Backup](backup.md)

This page replaces an installation with an empty one: to reset a trial, to change the [backend](backends.md), or because a [Release](upgrades.md#before-you-update) needs an empty database.

## What you lose

The new installation knows nothing of the old one: no Work Items, conversations, plans, or Agent Sessions.
There is no import.
What is on GitHub stays, such as the Issues with their comments and the plans that were published into the repositories, except for the [branches of the Work Items](#leftover-branches), which you delete.
Commits on such a branch that were never merged are then gone.

So let running work finish, and copy what you still need.

## 1. Prepare the new deployment

Skip this step if you keep the Release and the backend.

Otherwise prepare the new deployment in a directory of its own before you stop anything, with the four preparing steps of [Update](upgrades.md#update).
For another backend, select its overlay in `COMPOSE_FILE` and take its orchestrator image and its settings.
Do not skip the check of the effective images: with the old ones, the old version would start on the empty database, and the new version would need another empty one.

If the Pi image changes, the owners also prepare the [images of their repositories](upgrades.md#runtime-profile-image-change).
If the backend changes, they check that it supports the [`requirements`](../reference/repository-configuration.md#environment) in their `.omnigrex/environment.yaml`.

## 2. Stop and back up

In the directory of the old deployment, in a shell with its own `COMPOSE_FILE`:

1. Stop the installation as [Stop writers](backup.md#stop-writers) describes.
2. If you may want to go back, [create the coordinated recovery set](backup.md#create-the-coordinated-recovery-set), and do not restart afterwards.
   If the Microsandbox version changes, also [archive the native home](upgrades.md#microsandbox-version-change).
   To return later, follow [Go back](upgrades.md#go-back); the branches that you delete below do not come back.
3. Run `docker compose down`, which keeps the volumes.

## 3. Provide empty storage

Delete the volumes, here with their default names.
This cannot be undone:

```sh
docker volume rm omnigrex-postgres omnigrex-runtime-state omnigrex-workspaces omnigrex-mise
```

For Microsandbox, also delete `omnigrex-microsandbox`.
To keep the old volumes instead, give the new installation other storage and network names, as [parallel installations](installation.md#2-stage-deployment-files) need them.

Do not use `docker compose down -v`, because it also deletes `omnigrex-provider-auth`, the volume with the [ChatGPT sign-in](provider-authentication.md#renewal-and-storage), which the new installation can go on using.

## 4. Remove leftover branches

<a id="leftover-branches"></a>

An empty database counts its Work Items from `W-1` again, and a Work Item continues a branch `omnigrex/w-<n>` that already exists, even when an unrelated one left it.
So do this in every managed repository before you start the orchestrator:

1. Find the branches `omnigrex/w-<n>` and `omnigrex/publish/w-<n>/<stage>`.
2. Close their open pull requests.
3. Rename each branch whose commits you still want, and delete the others.

After a [restore](restore.md#remove-leftover-branches), do this only for the numbers above the highest restored one.

For the same reason, connect a repository to one installation only.

## 5. Start again

1. In the directory of the new deployment, or of the old one if you only reset, start as [step 6 of the installation](installation.md#6-start-the-selected-bundle) describes, with ingress still closed and without its `doctor` command, which comes in the next step.
   For Microsandbox, the new native home holds no image, so first pull the Pi image and every image that a managed repository names in `.omnigrex/environment.yaml`.
   The GitHub Apps, their keys, and the secrets stay the same.
2. Let the owners merge the pull requests that they prepared, and require [readiness and preflight](health-and-diagnostics.md) for every managed repository.
3. Open the ingress for GitHub and for the UI again.
4. Write a comment on an Issue of a managed repository, and require that the Developer App's Advanced page shows its delivery with HTTP `202 Accepted`.
   Do not redeliver a webhook from before the change instead, because an old one of a label could start work.
5. A label that somebody added while ingress was closed started nothing, so remove it and add it again.

To continue unfinished work, close its pull request and create a new Work Item that says what is left.
For an Issue, you can also remove its label `omnigrex:workflow:<name>` and add it again.
