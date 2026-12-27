# Maintain the host

[Operator guide](README.md) · [Backup](backup.md) · [Update Omnigrex](upgrades.md)

Restarts, updates of the system and of Docker, and disk space on the host of a running installation.
Run the commands in the `deploy` directory of the installation.

## Before you stop anything

A stop interrupts the agents that work at this moment.
Omnigrex runs an interrupted Turn again once, or as often as [`OMNIGREX_INFRASTRUCTURE_RETRY_LIMIT`](../reference/deployment-configuration.md#runtime-and-maintenance-budgets) says; otherwise its Work Item moves to [Human Handoff](../users/human-handoffs.md), and a person resumes it.
So choose a time when the overview of the UI shows no Work Item as **Running**.
Work that waits for an answer, is idle, or is in Human Handoff is not affected.

## Restart the host

1. Stop the orchestrator, so that it ends its work in order:

   ```sh
   docker compose stop -t 60 orchestrator
   ```

2. Restart the host.
3. Start Omnigrex again, because Docker does not start a container that you stopped yourself:

   ```sh
   docker compose up -d --no-build --wait
   ```

4. Check [readiness](health-and-diagnostics.md#liveness-and-readiness), and [redeliver](upgrades.md#reopen-ingress) the webhooks that GitHub could not deliver meanwhile.

After an unplanned restart, the orchestrator and PostgreSQL come back by themselves when Docker starts with the host, which you can check with `systemctl is-enabled docker`.
The orchestrator may then restart a few times, until PostgreSQL answers.
It first settles what the interrupted agents left behind, and then goes on.

## Update the system and Docker

Update them as on any other host, with the steps above around everything that restarts Docker.
Keep at least the [versions that Omnigrex needs](requirements.md#host-prerequisites), and run [doctor](health-and-diagnostics.md#repository-preflight) afterwards.

With Docker, check that the group of `/var/run/docker.sock` is still the one in `OMNIGREX_DOCKER_GID`, and with Microsandbox that the group of `/dev/kvm` is still the one in `OMNIGREX_MICROSANDBOX_KVM_GID`.
When it changed, correct `.env` and recreate the orchestrator.

Do not update the images of PostgreSQL, the orchestrator, or Pi on their own: they belong to the [release](upgrades.md).

## Disk space

```sh
docker system df -v
```

| What grows | What to do |
| --- | --- |
| Agent Sessions, workspaces, and caches of closed Work Items | Omnigrex removes them after the [retention](retention.md), 30 days by default, which you can shorten |
| Tools and caches of open Work Items | Close what is done; the log [warns of large caches](retention.md#tool-cache-monitoring) |
| The database | It keeps the history forever, so plan for its growth |
| Agent Images | Remove only what the [image inventory](storage-maintenance.md#native-image-maintenance-inventory) and your environments no longer need |
| Logs of the containers | [Limit them](#logs-of-the-containers) |
| Your backups | Delete old sets |

**Never run `docker system prune -a`, `docker image prune -a`, or `docker volume prune -a` on this host.**
They remove images that retained Agent Sessions still need, and the last one removes the data of an installation whose containers are gone, such as after `docker compose down`.

## Logs of the containers

Docker keeps the logs of a container without a limit by default.
To limit them, set this in `/etc/docker/daemon.json`, together with what the file already holds:

```json
{
  "log-driver": "json-file",
  "log-opts": { "max-size": "50m", "max-file": "5" }
}
```

Restart Docker with the steps above.
The limit counts only for new containers, so recreate those of Omnigrex:

```sh
docker compose up -d --no-build --force-recreate --wait
```

Older entries are then gone, so [send the logs elsewhere](observability.md) if you need them for longer.

## Clock

Keep the clock synchronized with NTP: a Workflow that waits for the checks of the default branch [compares it with GitHub's times](requirements.md#host-prerequisites).

Next: [Backup](backup.md).
