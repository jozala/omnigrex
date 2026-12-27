# Start an installation over

[Operator guide](README.md) · [Installation](installation.md) · [Backup](backup.md)

This page replaces an installation with an empty one, for example to reset a trial or because a [Release](upgrades.md#before-you-update) needs an empty database.

## What you lose

The new installation knows nothing of the old one: no Work Items, conversations, plans, or Agent Sessions.
There is no import.
What is on GitHub stays: the Issues with their comments, the pull requests, and the plans that were published into the repositories.

So let running work finish, and copy what you still need.

## 1. Stop and back up

1. Stop the installation as [Stop writers](backup.md#stop-writers) describes.
2. If you may want to go back, [create the coordinated recovery set](backup.md#create-the-coordinated-recovery-set), and do not restart afterwards.
3. Run `docker compose down` in the deployment directory, with its `COMPOSE_FILE`.
   It keeps the volumes.

## 2. Provide empty storage

Delete the volumes, here with their default names.
This cannot be undone:

```sh
docker volume rm omnigrex-postgres omnigrex-runtime-state omnigrex-workspaces omnigrex-mise
```

For Microsandbox, also delete `omnigrex-microsandbox`.
To keep the old volumes instead, give the new installation other storage and network names, as [parallel installations](installation.md#2-stage-deployment-files) need them.

Do not use `docker compose down -v`, because it also deletes `omnigrex-provider-auth`, the volume with the [ChatGPT sign-in](provider-authentication.md#renewal-and-storage), which the new installation can go on using.

## 3. Remove leftover branches

<a id="leftover-branches"></a>

An empty database counts its Work Items from `W-1` again, and a Work Item continues a branch `omnigrex/w-<n>` that already exists, even when an unrelated one left it.
So do this in every managed repository before you start the orchestrator:

1. Find the branches `omnigrex/w-<n>` and `omnigrex/publish/w-<n>/<stage>`.
2. Close their open pull requests.
3. Delete the branches.

After a [restore](restore.md#remove-leftover-branches), do this only for the numbers above the highest restored one.

For the same reason, connect a repository to one installation only.

## 4. Start again

Follow the [installation](installation.md#6-start-the-selected-bundle) from its step 6, with ingress still closed.
For Microsandbox, the new native home holds no image, so pull the Pi image and every image that a managed repository names in `.omnigrex/environment.yaml`.
The GitHub Apps, their keys, and the secrets stay the same.

Do not redeliver a webhook from before the change, because an old one of a label could start work.

To continue unfinished work, close its pull request and create a new Work Item that says what is left.
For an Issue, you can also remove its label `omnigrex:workflow:<name>` and add it again.
