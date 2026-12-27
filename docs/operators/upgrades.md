# Update to a newer release

[Operator guide](README.md) · [Backup](backup.md) · [Restore](restore.md)

This page updates a running installation to a newer Release and says how to go back.
To replace an installation with an empty one, [start over](start-over.md) instead.

## Before you update

Read the Release notes of every release between yours and the new one.
They say whether the release:

- needs an empty database, in which case you [start over](start-over.md),
- brings another Pi image, in which case you also follow [Runtime Profile image change](#runtime-profile-image-change),
- brings another Microsandbox version, in which case you also [archive the native home](#microsandbox-version-change), or
- changes a Role Policy, in which case running work [hands off](#role-policy-changes-hand-off-running-work).

The Pi image belongs to its Release too, so do not change it on its own.
Treat an update path that the notes do not mention as untested.
Keep the backend, the storage names, the namespace, and the set of Compose files as they are.

## Update

Use a separate shell for each version, in its own directory and with its own `COMPOSE_FILE`.

Prepare everything first, so that the installation is not down for a configuration that cannot start:

1. Stage the files of the new Release in a directory of its own, and pull its images, as steps [2](installation.md#2-stage-deployment-files) and [3](installation.md#3-resolve-and-provision-images) of the installation describe.
2. Carry over your `.env` values and your own Compose files with what they mount.
   Copy the secrets with their [group and mode](secrets.md#secret-file-group), here from the directory of the new version:

   ```sh
   sudo cp -Rp /path/to/old/deploy/secrets/. secrets/
   sudo ls -ln secrets/
   ```

   Compare the list with the old directory, because `docker compose config` does not notice a missing secret file.
   Take `OMNIGREX_ORCHESTRATOR_IMAGE`, `OMNIGREX_PI_IMAGE`, and `OMNIGREX_PI_PLATFORM` from the new Release, and leave `OMNIGREX_RUNTIME_PROFILE_COMPATIBILITY_RESULTS_FILE` empty.
3. Compare the rest of `.env` with the [deployment settings](../reference/deployment-configuration.md), and read your [agent guidance](agent-policy.md) again.
4. In the new directory, run the [check of the effective images](installation.md#4-configure-apps-secrets-and-ingress), because an exported variable overrides `.env`.

Then replace the running version, and never run two versions on the same volumes:

1. Let running Work Items finish or stop, as far as the Release notes ask for it.
2. In the directory of the old version, [stop the writers](backup.md#stop-writers) and [create the backup](backup.md#create-the-coordinated-recovery-set), and do not restart afterwards.
   The backup is the only way back, so it must hold everything up to this moment.
   If the Microsandbox version changes, also [archive the native home](#microsandbox-version-change) now.
3. For Microsandbox, pull the new images into the native cache from the directory of the new version, as [Provision exact images](backends.md#provision-exact-images) describes.
4. In the directory of the new version, start it:

   ```sh
   docker compose up -d --no-build --wait
   ```

   Startup applies the database migrations.
   It refuses a database whose migration history it does not know, and changes nothing in it.
5. Let the owners merge what they prepared for this update, and require [readiness and repository preflight](health-and-diagnostics.md) for every managed repository.
6. [Reopen ingress](#reopen-ingress), and let one small Work Item run.

### Reopen ingress

1. Open the ingress for GitHub and for the UI again.
2. Write a comment on an Issue of a managed repository, and require that the Developer App's Advanced page shows its delivery with HTTP `202 Accepted`.
3. GitHub does not repeat by itself what it could not deliver meanwhile.
   Redeliver these webhooks from the Developer App's **Recent deliveries**, while GitHub still lists them.
   Otherwise ask people to repeat what matters: to remove a label and add it again, or to write a new comment.

### Another PostgreSQL major version

Dump the database and restore it into a new volume with the new version.
Do not use the data volume of one major version with another.

### Role Policy changes hand off running work

A Stage that runs keeps the tools that its Role had when the Stage started.
When a release changes the tools of a Role, the next Turn of such a Stage fails, also when the Stage waits for an answer, and its Work Item moves to a `TURN_FAILED` [Human Handoff](../users/human-handoffs.md).
Work Items that are idle, in Human Handoff, or completed are not affected.
Let running work reach one of these states before the update, or ask people to **Resume** it afterwards.

## Runtime Profile image change

An orchestrator accepts only an image with exactly the Pi resources that it was built with.
So a new Pi image comes with a new Release, and you change both together in the [update](#update).

An Agent Participant keeps the exact image that it started with, and new Participants use the image that you configure now.
So no Session has to be migrated, but the old images must stay available until their Participants are [collected](retention.md).

In addition to the steps of the update:

1. Before it, let the owner of each repository with a [development environment](../repository-owners/development-environments.md) of its own build an image from the new Pi image, and prepare a pull request with its digest in `.omnigrex/environment.yaml`.
   Such an image does not follow the installation's image by itself, and preflight fails while it is built from another one.
2. Keep every old image.
3. Pull these repository images together with the new Pi image.
4. Merge the prepared pull requests when the new version has started, and require [preflight](health-and-diagnostics.md#repository-preflight) for every repository before you reopen ingress.

A Role that joins a running Work Item for the first time after the change uses the new image, while the others keep theirs.
In a repository with an image of its own, however, a running Attempt still reads the old digest, so a Role that joins it then fails and the Work Item moves to Human Handoff.
Let such Work Items complete before the update, or ask people to **Resume** them after the merge, which starts a new Attempt with the new digest.
[Decisions 0009](../decisions/0009-pin-participant-images-and-use-working-revision-tools.md) and [0012](../decisions/0012-qualify-repository-environments-without-rebinding-sessions.md) have the reasons.

### Imported compatibility results

`OMNIGREX_RUNTIME_PROFILE_COMPATIBILITY_RESULTS_FILE` is optional, and an update does not need it.
It imports the results of a [copied-state qualification](../contributors/runtime-qualification.md#pi-upgrade-and-state-recovery-qualification), and startup and doctor reject results for another image, Runtime Profile contract, or backend.
A Release can change the contract even with the same image, so leave the setting empty when you update.
Importing results moves no Session to another image, and nothing else does.

## Microsandbox version change

A new Microsandbox version can change its catalog in the native home, and the older version then refuses it.
The normal backup holds only the journal of that home, so archive the whole home as well.

Do it in the directory of the old version, right after the backup and before the new version starts, with `BACKUP_DIR` set to the directory of the backup:

```sh
(
set -eu
umask 077
test -d "$BACKUP_DIR"
test ! -e "$BACKUP_DIR/microsandbox-home.tar.gz"
docker compose run --rm --no-deps -T --entrypoint tar orchestrator \
  -C /var/lib/omnigrex/msb -czf - . > "$BACKUP_DIR/microsandbox-home.tar.gz.tmp"
tar -tzf "$BACKUP_DIR/microsandbox-home.tar.gz.tmp" > /dev/null
mv "$BACKUP_DIR/microsandbox-home.tar.gz.tmp" "$BACKUP_DIR/microsandbox-home.tar.gz"
(cd "$BACKUP_DIR"; shasum -a 256 microsandbox-home.tar.gz >> SHA256SUMS)
)
```

Protect the archive like a credential.
Never open the home with two versions, and never delete migration records or SQLite, WAL, or SHM files in it.

## Go back

There are no down migrations, so an older version cannot use the database of a newer one.

1. Close ingress, [stop the writers](backup.md#stop-writers) of the new version, and take it down with `docker compose down`.
2. Change to the directory of the old version, with its `COMPOSE_FILE`, configuration, and images.
3. After a Microsandbox version change, first [restore the native home](#restore-the-native-home), because every `msb` command of the old version, also the one in the restore, refuses the changed one.
4. Let the owners revert the pull requests that they merged for the update, such as a new digest in `.omnigrex/environment.yaml`, because the old version fails preflight with it.
5. [Restore](restore.md) the backup, with all steps of that page.
   They also remove leftover branches, verify the installation, and tell what is missing since the backup.

A restore does not undo what happened on GitHub since the backup, so compare it before people resume their work.

### Restore the native home

Extract the archive into a new volume, and keep the changed one until the old version works again.
Set `BACKUP_DIR` to the absolute path of the backup:

```sh
(
set -eu
test -f "$BACKUP_DIR/microsandbox-home.tar.gz"
(cd "$BACKUP_DIR"; shasum -a 256 -c SHA256SUMS)
docker volume create omnigrex-microsandbox-restored
docker run --rm --network none --read-only \
  --mount type=volume,src=omnigrex-microsandbox-restored,dst=/target \
  --mount "type=bind,src=$BACKUP_DIR,dst=/backup,readonly" \
  'alpine:3.24@sha256:28bd5fe8b56d1bd048e5babf5b10710ebe0bae67db86916198a6eec434943f8b' \
  tar -xzf /backup/microsandbox-home.tar.gz -C /target
)
```

Then give the old version this volume with a Compose file of your own, `compose.native-home.yaml`:

```yaml
volumes:
  microsandbox-home:
    name: omnigrex-microsandbox-restored
```

Append it to `COMPOSE_FILE`, and keep it there from now on.
In the commands of [Backup](backup.md) and [Restore](restore.md), replace the volume name `omnigrex-microsandbox` with the new one.
