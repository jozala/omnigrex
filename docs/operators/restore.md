# Restore an installation

[Operator guide](README.md) · [Backup](backup.md)

## Before replacing data

Restore only a PostgreSQL dump, runtime-state archive, and applicable native journal from the same stopped-orchestrator [backup window](backup.md).
The procedure below replaces current operational and Session state.
**What people did in the UI after the backup is lost for good**: new Work Items, answers, comments, instructions, edits, and Reviews.
Only Omnigrex has a complete record of them, so no webhook brings them back.
What Omnigrex mirrored to a Linked Issue or a pull request can still be read there.
If the current installation still runs, first copy what matters from its pages.
Use the original deployment `COMPOSE_FILE` with matching storage overrides and logical namespaces.

Restore matching `.env`, secrets, revision, compatibility artifacts, and every exact Runtime Profile image first.
The password secret must match the restored PostgreSQL role; `POSTGRES_PASSWORD_FILE` does not change an existing role password.
The replacement host must support the same guest platform, backend family/contract, namespace, and protected image/resource contracts.
For Microsandbox, provision all protected exact images into its native cache and restore the journal.
Keep the original host fenced off and both hosts closed to admission until replacement readiness and preflight pass.
Never run two writers against a recovery set.

## Restore

Select the backup directory below and export `BACKEND=docker` or `BACKEND=microsandbox` in the current shell.
Replace default volume names with the actual installation names in both backup and restore commands.
This fail-fast operation validates checksums and native absence before replacing protected state:

```sh
(
  set -eu
  BACKUP_DIR='/absolute/path/to/backups/20260907T120000Z'
  HELPER='alpine:3.24@sha256:28bd5fe8b56d1bd048e5babf5b10710ebe0bae67db86916198a6eec434943f8b'
  case "${BACKEND:?set docker or microsandbox as in the backup shell}" in
    docker|microsandbox) ;;
    *) exit 1 ;;
  esac
  if [ "$BACKEND" = microsandbox ]; then
    test -f "$BACKUP_DIR/microsandbox-journal.tar.gz"
  fi

  (
    cd "$BACKUP_DIR"
    shasum -a 256 -c SHA256SUMS
  )
  docker compose stop -t 60 orchestrator

  RUNTIME_PROCESS_IDS="$(docker ps --quiet --filter label=io.omnigrex.runtime-process=true)"
  if [ -n "$RUNTIME_PROCESS_IDS" ]; then
    printf 'Managed Runtime Processes remain after shutdown:\n%s\n' "$RUNTIME_PROCESS_IDS" >&2
    exit 1
  fi

  if [ "$BACKEND" = microsandbox ]; then
    NATIVE_RESOURCES="$(docker compose run --rm --no-deps -T --entrypoint /usr/local/bin/msb orchestrator list --quiet)"
    if [ -n "$NATIVE_RESOURCES" ]; then
      printf 'Native resources remain after shutdown; resolve recovery before replacing state.\n' >&2
      exit 1
    fi
  fi
  docker compose down

  docker volume create omnigrex-runtime-state
  docker run --rm --network none --read-only \
    --mount type=volume,src=omnigrex-runtime-state,dst=/target \
    --mount "type=bind,src=$BACKUP_DIR,dst=/backup,readonly" \
    "$HELPER" sh -ec \
    'find /target -mindepth 1 -maxdepth 1 -exec rm -rf -- {} +; tar -xzf /backup/runtime-state.tar.gz -C /target'

  if [ "$BACKEND" = microsandbox ]; then
    docker volume create omnigrex-microsandbox
    docker run --rm --network none --read-only \
      --mount type=volume,src=omnigrex-microsandbox,dst=/target \
      --mount "type=bind,src=$BACKUP_DIR,dst=/backup,readonly" \
      "$HELPER" sh -ec 'rm -rf /target/omnigrex-operations; tar -xzf /backup/microsandbox-journal.tar.gz -C /target'
  fi

  docker compose up -d --wait postgres
  docker compose exec -T postgres dropdb --username=omnigrex --if-exists omnigrex
  docker compose exec -T postgres createdb --username=omnigrex --owner=omnigrex omnigrex
  docker compose exec -T postgres \
    pg_restore --username=omnigrex --dbname=omnigrex \
    --exit-on-error --no-owner --no-acl \
    < "$BACKUP_DIR/omnigrex.dump"
)
```

An unavailable native inventory aborts just like a nonempty one.
It is not evidence of absence.
Preserve the current journal and resolve remaining native resources through unchanged-configuration recovery before retrying.
Never use `docker compose down --volumes` for ordinary deployment, backup, or restore; it permanently removes declared named volumes.

## Remove leftover branches

Work Items created after the backup are lost, and new ones get their numbers again.
So a link on GitHub to a lost one, such as `W-12`, can later lead to another Work Item.
Only PostgreSQL runs now; before you start the orchestrator, read the highest number of the restored Work Items:

```sh
docker compose exec -T postgres psql --username=omnigrex --dbname=omnigrex -Atc 'SELECT COALESCE(max(number), 0) FROM coordinator_work_items'
```

Then close the pull requests of and delete the [leftover branches](upgrades.md#leftover-branches), those of Work Items with a higher number, in every managed repository.
Leave the pull requests and branches of all other Work Items as they are.
Skip this step when you roll back to a release whose database has no `coordinator_work_items.number`: its Work Items have no such reference, and the query above fails there.

## Verify the replacement

After matching configuration and protected images are in place, start the stack and run preflight for every repository:

```sh
docker compose up --wait
docker compose exec orchestrator \
  /usr/local/bin/omnigrex doctor --repository OWNER/REPOSITORY
```

Require readiness, all-pass repository diagnostics, and real webhook delivery verification before reopening admission.
Retained Sessions cannot continue when their exact digests are missing.
Preserve the original logical namespace instead of remapping state to new names.

Omnigrex learns of comments, of edits of an Issue, and of the reviews of people and bots only from webhooks, so what they wrote after the backup or while ingress was closed is missing from the [conversations](../reference/repository-configuration.md#the-conversation-of-a-work-item) and stays missing.
Redeliver those webhooks, `issue_comment`, `issues`, and `pull_request_review`, from the Developer App's **Recent deliveries** while GitHub still lists them, or ask people to repeat what matters in a new comment.
Nothing can be redelivered of what people did in the UI after the backup, so ask them to do it again there.

### Actions that people repeat

A person can use a button again whose first use the restore undid, such as **Resume** on the same Work Item.
When that Work Item has a Linked Issue that already shows the first one, Omnigrex takes the two for the same, so the Issue keeps the comment from before the restore.
The page of the Work Item shows the new action with its note, and the action itself works.
If the note matters on the Issue, too, write it there; [decision 0106](../decisions/0106-own-work-items-in-omnigrex.md) has the reason.

## Restore a supplemental Session export

After restoring the matching PostgreSQL ledger and backend namespace, restore a supplemental archive only into an absent Participant state resource.
Keep the orchestrator and all writers stopped under the same offline barrier as [export](backup.md#supplemental-session-exports).

```sh
PARTICIPANT='<canonical-Agent-Participant-UUID>'
docker compose run --rm --no-deps -T --entrypoint /usr/local/bin/omnigrex \
  orchestrator state restore --participant "$PARTICIPANT" < "session-${PARTICIPANT}.tar"
```

The complete archive is validated in private staging before atomic publication.
A different Participant, backend, namespace, state format, Runtime Profile, or image binding is rejected.
Retrying the same completed restore succeeds; other existing state is not overwritten or merged.
This does not convert conversations, remap namespaces, or enable cross-backend migration.
Restart the unchanged deployment and run preflight as above.

## Rehearse recovery

Perform drills in a non-production environment.
A complete drill continues a retained test Participant and observes the same Session/runtime identity and image binding in a fresh Execution Environment, for example by resuming a test Work Item in Human Handoff.
Confirm History Replay without a new model prompt using the [state recovery and upgrade gates](../contributors/runtime-qualification.md#pi-upgrade-and-state-recovery-qualification).
There is currently no operator-facing History Replay UI.
Fixture archive round-trips alone do not establish production Session Continuation.
