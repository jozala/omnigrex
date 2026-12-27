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
| Turn Linked Issues, labels, and commands off or on | [GitHub collaboration](github-collaboration.md) |
| Place or rotate credentials | [Secrets](secrets.md) |
| Sign in with ChatGPT or select OpenAI API-key authentication | [Provider authentication](provider-authentication.md) |
| Understand execution and native storage constraints | [Backends](backends.md) |
| Supply deployment-owned agent instructions and approved tool paths | [Agent policy](agent-policy.md) |
| Look up the removed legacy review scheduling, which a `github_checks` Stage replaces | [Review scheduling](review-scheduling.md) |
| Understand long-running context compaction and runtime compatibility | [Context compaction](context-compaction.md) |
| Verify readiness and diagnose onboarding | [Health and diagnostics](health-and-diagnostics.md) |
| Collect logs, traces, and application metrics | [Observability](observability.md) |
| Manage retained Sessions, images, and cache storage | [Retention](retention.md) |
| Create a coordinated recovery set | [Backup](backup.md) |
| Recover a compatible installation | [Restore](restore.md) |
| Change the orchestrator or Runtime Profile image | [Upgrades](upgrades.md) |
| Upgrade an installation with Workflow Definitions to the release that brings the UI | [Upgrade procedure](upgrades.md#upgrade-to-the-release-that-brings-the-ui) |
| Replace an installation with the legacy code-defined Workflow | [Legacy cutover](omnigrex-2-cutover.md) |
| Investigate a failed or stuck deployment | [Troubleshooting](troubleshooting.md) |

Use [deployment configuration](../reference/deployment-configuration.md) and [commands](../reference/commands.md) for lookup.
Source-checkout diagnostics and release qualification belong in the [contributor guide](../contributors/runtime-qualification.md).

[Documentation hub](../README.md)
