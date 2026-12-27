# Operate Omnigrex

You deploy and maintain the control plane, credentials, execution resources, and retained data.
Repository owners configure their projects, and users work in the [Omnigrex UI](omnigrex-ui.md), through GitHub, or both.
For a personal installation you may have all three responsibilities.

## Install

1. Read [requirements and the trust model](requirements.md).
2. Follow [installation](installation.md), including release selection, Apps, secrets, ingress, and backend provisioning.
3. Coordinate [repository onboarding](../repository-owners/connect-a-repository.md), run preflight, and verify a real webhook delivery.
4. [Turn the Omnigrex UI on](omnigrex-ui.md), behind a proxy that signs people in, or for yourself alone.
5. Hand the ready repository to its users for a [first Work Item](../users/first-work-item.md).

## Maintain

| Task | Guide |
| --- | --- |
| Configure App permissions and installations | [GitHub Apps](github-apps.md) |
| Turn the UI on, put a proxy before it, and check that nobody gets around it | [The Omnigrex UI](omnigrex-ui.md) |
| Let people into the UI, or keep them out | [Add and remove people](omnigrex-ui.md#add-and-remove-people) |
| Turn Linked Issues, labels, and commands off or on | [GitHub collaboration](github-collaboration.md) |
| Place or rotate credentials | [Secrets](secrets.md) |
| Sign in with ChatGPT or select OpenAI API-key authentication | [Provider authentication](provider-authentication.md) |
| Understand execution and native storage constraints | [Backends](backends.md) |
| Supply deployment-owned agent instructions and approved tool paths | [Agent policy](agent-policy.md) |
| Understand how agents compact a long context | [Context compaction](context-compaction.md) |
| Verify readiness and diagnose onboarding | [Health and diagnostics](health-and-diagnostics.md) |
| Collect logs, traces, and application metrics | [Observability](observability.md) |
| Manage retained Sessions, images, and cache storage | [Retention](retention.md) |
| Check what a collection removed, and list the images that are still needed | [Storage and images](storage-maintenance.md) |
| Restart or update the host, and keep its disk from filling up | [Host maintenance](host-maintenance.md) |
| Plan and create backups | [Backup](backup.md) |
| Recover a compatible installation | [Restore](restore.md) |
| Update to a newer release, with its Pi image, or go back | [Updates](upgrades.md) |
| Replace an installation with an empty one | [Start over](start-over.md) |
| Investigate a failed or stuck deployment | [Troubleshooting](troubleshooting.md) |
| Read the logs and records of a single Agent Turn | [Agent Turn diagnostics](agent-turn-diagnostics.md) |
| Read the logs of a removed Microsandbox environment | [Native logs](microsandbox-logs.md) |

Use [deployment configuration](../reference/deployment-configuration.md) and [commands](../reference/commands.md) for lookup.
Source-checkout diagnostics and release qualification belong in the [contributor guide](../contributors/runtime-qualification.md).

[Documentation hub](../README.md)
