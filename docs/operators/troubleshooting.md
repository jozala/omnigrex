# Troubleshoot an installation

[Operator guide](README.md) · [Health and diagnostics](health-and-diagnostics.md)

Read the Human Handoff's cause in the orchestrator log `a Work Item moved to Human Handoff` ([log events](../reference/log-events.md#human-handoffs)) and identify the failed prerequisite or uncertain mutation first.
Omnigrex has no supported administrative command for editing Workflow records, requeueing internal jobs, or taking direct Session control.
Do not manually edit PostgreSQL or retained Session files.

## Look at the deployment

Use the installation's selected Compose files:

```sh
docker compose ps
docker compose logs --since 15m orchestrator
docker ps --filter label=io.omnigrex.runtime-process=true \
  --format '{{.ID}} {{.Names}} {{.Status}}'
```

For Microsandbox also use the native inventory constraints in [backup](backup.md#stop-writers) and [backends](backends.md).
Only exact managed identities authorize adoption or cleanup; do not add labels to unrelated containers to make them look managed.

INFO-level `Pi startup readiness started` and `Pi startup readiness completed` include Turn/Session identity, budget, duration, and safe outcome after RPC and durable Session preparation.
They do not identify a particular tool download or prove an uncertain execution stopped.
Doctor's successful shorter probe does not prove real working-revision bootstrap will complete.

## Find the symptom

### Installation and startup

| Symptom | Next check |
| --- | --- |
| Readiness fails | PostgreSQL, backend access, protected images/state, compatibility results, healthcheck time budget |
| Missing Runtime Profile image | Provision the exact digest in the selected backend; do not substitute a mutable tag |
| Pi startup timeout | Turn/Session startup observations, working-revision tool installation, startup budget, and overall Turn timeout |
| Repository configuration rejected | Repository owner's [configuration checks](../repository-owners/troubleshooting.md) and operator instruction validation |
| `qualify configured Runtime Profile` fails | [Runtime resource qualification failures](agent-turn-diagnostics.md#runtime-resource-qualification-failures) |

### GitHub

| Symptom | Next check |
| --- | --- |
| No Developer webhook deliveries | App event subscriptions, Recent deliveries, DNS/TLS, proxy logs, firewall, exact path |
| Delivery HTTP 401 | Exact match between local and GitHub webhook secrets |
| Agents do not see a comment, an edit of the Issue, or a review by a person or a bot | Whether [GitHub collaboration](github-collaboration.md) is or was off, for what happened on the Issue: Omnigrex missed that, so ask its author to repeat it. Otherwise its webhook, such as `issue_comment`, `issues`, or `pull_request_review`, in the Developer App's Recent deliveries: Omnigrex reads these from webhooks alone, so one it missed stays missing until you redeliver it; when GitHub no longer lists it, ask its author to repeat what matters in a new comment or review |
| A message, a question, a Human Handoff notice, or a published plan is missing on the Issue, a Work Item that a Workflow created has no Issue although the one it comes from had one then, or a person's Review [in Omnigrex itself](../reference/acting-in-omnigrex.md) on the pull request | Whether [GitHub collaboration](github-collaboration.md) was off, for everything but the Review: nothing of that time appears on the Issue later. Otherwise the error `the mirroring of a Work Item gave something up` in the [application log](../reference/log-events.md#mirroring-to-github), which names the cause; a temporary failure is tried again for about two hours and not logged before |

### The UI

| Symptom | Next check |
| --- | --- |
| The UI does not open, or says that Omnigrex did not answer | `OMNIGREX_UI_ADDR` is set and the orchestrator was recreated; the proxy is on the network `omnigrex-ui`; status 401 means that the user header is missing or came twice, and 403 that a write came from another origin or, without a proxy, that the address is neither `localhost`, an IP address, nor the host of `OMNIGREX_UI_URL`; see [The Omnigrex UI](omnigrex-ui.md) |
| Pages of the UI update late or say that they do not update by themselves | Whether the proxy buffers or cuts `GET /api/events`; see [another proxy](omnigrex-ui.md#another-proxy) |
| The UI offers no repository for a new Work Item | Whether the Developer App is [installed](github-apps.md#developer-app) there |
| Usage and cost stay empty | Whether the Agent Image [reports usage](omnigrex-ui.md#usage-and-cost) |

### The model provider

| Symptom | Next check |
| --- | --- |
| `subscription_auth` or `subscription_quota` | [Inspect and restore subscription access](provider-authentication.md#recover-access), then [resume](../users/human-handoffs.md#resume-the-work) affected Work Items |
| `subscription_configuration` | Selected model/account entitlement, supported direct Responses capabilities, and matching qualified orchestrator/Pi images |

### An agent's work

| Symptom | Next check |
| --- | --- |
| A Work Item is in Human Handoff | [The cause](../users/human-handoffs.md#read-the-cause), and [Recover a blocked Workflow](#recover-a-blocked-workflow) |
| The log says that an irreversible Job keeps retrying | [Pending Agent Turn results](agent-turn-diagnostics.md#pending-agent-turn-results) |
| `runtime_oom_killed`, or a Turn that ended with exit code 137 | [Out-of-memory evidence](agent-turn-diagnostics.md#out-of-memory-evidence) |
| `MCP mutation failed`, `MCP read failed`, or `MCP request rejected` | [MCP diagnostics](agent-turn-diagnostics.md#read-mcp-diagnostics) |
| An agent says that evidence of required checks is incomplete | [Required CI evidence](agent-turn-diagnostics.md#required-ci-evidence-is-incomplete) |
| An agent cannot read the latest default branch | [Default-branch snapshots](agent-turn-diagnostics.md#default-branch-snapshot-acquisition) |
| A question of an agent was rejected | [Rejected clarification requests](agent-turn-diagnostics.md#clarification-request-rejected-without-publication) |
| A Microsandbox environment failed | [Native logs](microsandbox-logs.md), and [SDK diagnostics](observability.md#microsandbox-sdk-failures) |

## Recover a blocked Workflow

1. Correct App permissions/access, credentials, exact images, storage, network, provider availability, or repository configuration.
2. Recreate the orchestrator if image, environment, or mounted configuration changed.
3. Run repository doctor until every check passes.
4. Confirm that the Work Item is open.
5. Ask a user to [resume it](../users/human-handoffs.md#resume-the-work), which starts a fresh Workflow Attempt.

Budgets reset without erasing history.
Retained Sessions are reused when their exact image and state remain available.
If coordinated data restoration is necessary, stop automation and use [restore](restore.md) rather than retry against mismatched state.

## Restart safely

With unchanged configuration and images:

```sh
docker compose restart orchestrator
```

Startup fences stale processes and resumes durable work under retry policy.
Use `docker compose up -d --force-recreate orchestrator` when configuration or images changed.
Inspect logs for private content and identifiers before sharing them; application redaction does not cover every operator-added proxy/platform log.
