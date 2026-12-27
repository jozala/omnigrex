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

Treat an update path that the notes do not mention as untested.
Keep the backend, the storage names, the namespace, and the set of Compose files as they are.

## Update

1. Let running Work Items finish or stop, as far as the Release notes ask for it.
2. Create a coordinated [backup](backup.md), with the configuration, the secrets, the deployed commit, and every image digest.
   It is the only way back.
3. Stage the files of the new Release in a directory of its own, and pull its images, as steps [2](installation.md#2-stage-deployment-files) and [3](installation.md#3-resolve-and-provision-images) of the installation describe.
4. Carry over your `.env` values, `secrets/`, and your own Compose files with what they mount.
   Take `OMNIGREX_ORCHESTRATOR_IMAGE`, `OMNIGREX_PI_IMAGE`, and `OMNIGREX_PI_PLATFORM` from the new Release.
   The files in `secrets/` must keep their [group and mode](secrets.md#secret-file-group), so copy them with `sudo cp -Rp`.
5. Compare the rest of `.env` with the [deployment settings](../reference/deployment-configuration.md), and read your [agent guidance](agent-policy.md) again.
6. Stop the old orchestrator, and never run two versions on the same volumes.
7. Start the new version from its directory:

   ```sh
   docker compose config --quiet
   docker compose up -d --no-build --wait
   ```

Startup applies the database migrations.
It refuses a database whose migration history it does not know, and changes nothing in it.

Then require [readiness and repository preflight](health-and-diagnostics.md) for every managed repository, and let one small Work Item run.

### Another PostgreSQL major version

Dump the database and restore it into a new volume with the new version.
Do not use the data volume of one major version with another.

### Role Policy changes hand off running work

A Stage that runs keeps the tools that its Role had when the Stage started.
When a release changes the tools of a Role, the next Turn of such a Stage fails, also when the Stage waits for an answer, and its Work Item moves to a `TURN_FAILED` [Human Handoff](../users/human-handoffs.md).
Work Items that are idle, in Human Handoff, or completed are not affected.
Let running work reach one of these states before the update, or ask people to **Resume** it afterwards.

## Runtime Profile image change

An Agent Participant keeps the exact image that it started with, and new Participants use the image that you configure now.
So nothing has to be migrated, but the old images must stay available until their Participants are [collected](retention.md).

1. For each repository with a [development environment](../repository-owners/development-environments.md) of its own, ask its owner to build and qualify an image from the new Pi image.
   Such an image does not follow the installation's image by itself, and preflight fails while it is built from another one.
2. Create a [backup](backup.md), and keep every old image.
3. Pull the new Pi image and the repository images into the backend, for Microsandbox as [Provision exact images](backends.md#provision-exact-images) describes.
4. Pause new work, set `OMNIGREX_PI_IMAGE` and `OMNIGREX_PI_PLATFORM`, and let the owners merge the new digests into `.omnigrex/environment.yaml`.
5. Recreate the orchestrator, require readiness, and run [preflight](health-and-diagnostics.md#repository-preflight) for every repository before new work starts.

A Role that joins a running Work Item for the first time after the change uses the new image, while the others keep theirs.
[Decisions 0009](../decisions/0009-pin-participant-images-and-use-working-revision-tools.md) and [0012](../decisions/0012-qualify-repository-environments-without-rebinding-sessions.md) have the reasons.

### Imported compatibility results

`OMNIGREX_RUNTIME_PROFILE_COMPATIBILITY_RESULTS_FILE` is optional, and an ordinary change of the image does not need it.
It imports the results of a [copied-state qualification](../contributors/runtime-qualification.md#pi-upgrade-and-state-recovery-qualification), and startup and doctor reject results for another image or backend.
So leave it empty, or clear it when the image changes.
Importing results moves no Session to another image, and nothing else does.

## Microsandbox version change

A new Microsandbox version can change its catalog in the native home, and the older version then refuses it.
The normal backup holds only the journal of that home, so archive the whole home as well.

With the old deployment stopped as [Stop writers](backup.md#stop-writers) describes, and `BACKUP_DIR` set to the directory of the backup, run:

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

1. Close ingress, and take the new version down with `docker compose down`.
2. [Restore](restore.md) the backup with the release, the configuration, and the images that belong to it.
   After a Microsandbox version change, also restore the archived native home into a volume of its own before the old version starts.
3. Follow [Remove leftover branches](restore.md#remove-leftover-branches), and compare what happened on GitHub since the backup, because a restore does not undo it.
