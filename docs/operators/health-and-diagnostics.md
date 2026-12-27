# Check health and repository readiness

[Operator guide](README.md) · [Troubleshooting](troubleshooting.md)

Use the selected deployment `COMPOSE_FILE` in every diagnostic shell.
Check health after installation, configuration changes, an update, a restore, or credential rotation.

## Liveness and readiness

```sh
curl --fail http://127.0.0.1:8080/healthz
curl --fail http://127.0.0.1:8080/readyz
docker compose ps
```

Use the configured host port if different.
Startup verifies configured golden resources before workers begin.
Readiness continuously checks PostgreSQL, the selected backend, configured/protected exact images, retained state, and supported Runtime Profile history.
Docker writable-path probes use the selected immutable Runtime Profile.
Liveness may remain healthy during a dependency readiness failure.

The bundles set a 60-second readiness budget, a 65-second HTTP client deadline, and a 70-second Compose healthcheck deadline.
The client allows five seconds beyond `OMNIGREX_READINESS_TIMEOUT`.
If changing that setting, keep `OMNIGREX_HEALTHCHECK_TIMEOUT` at least ten seconds longer so Compose can receive the bounded result.

## Repository preflight

Run for each repository before its first trigger and after prerequisite changes:

```sh
docker compose exec orchestrator \
  /usr/local/bin/omnigrex doctor --repository OWNER/REPOSITORY
```

Require every result to be `PASS` and exit code 0.
A check that passes with a notice prints `PASS <check>: <notice>`, such as `agent-profiles` for a repository without Workflow Definitions, whose binding labels will be rejected.
`agent-profiles` also passes with a notice when a Workflow Definition has a `github_merge` Stage, or a `repository_publish` Stage with `merge`, and the default branch requires approving reviews, by count or from a code owner, that the Developer App cannot bypass, one for each such rule, or when doctor cannot read whether it can; those merges would hand off until the repository owner adds the bypass that the [Merge Stage reference](../reference/repository-configuration.md#merge-stage-github_merge-stages) describes.
With [`OMNIGREX_GITHUB_COLLABORATION=off`](github-collaboration.md), it also names in a notice each Workflow Definition that uses `github_label`, `github_comment`, `github_label_add`, or `github_label_remove`, with those of them that it uses, since they have no effect then.
`ui` passes with a notice when the settings of the UI and of GitHub collaboration do not fit together, as [the UI listener](../reference/deployment-configuration.md#the-ui-listener) says.
Exit code 1 means a prerequisite failed; 2 means invalid command arguments.
Configuration errors are reported together before external checks, and independent checks continue after failures.

Checks cover configuration/secrets, PostgreSQL, backend resources, exact configured/protected images and state, GitHub Apps/installations, repository environments, Workflow Definitions, Profiles, effective instructions/permissions, and authenticated runtime-to-MCP compatibility.
The optional compatibility-artifact check accepts an unset file; when configured, evidence must match the exact target/backend contract as described in [imported compatibility results](upgrades.md#imported-compatibility-results).
It does not require cross-image Session migration evidence for fresh Participants or waive protected-image/resource checks.
The PostgreSQL check is read-only and applies no migrations.
Resource inspection does not write named volumes.
GitHub checks create short-lived tokens but do not modify content or start a Workflow.

The Pi runtime check starts an isolated environment with a random exact Session identity, temporary `/state`, fixture-only provider auth, and authenticated diagnostic MCP authority.
It verifies model/thinking and discovery, submits no model prompt or business capability, and removes the environment before success.
It does not attach retained Participant state.
The MCP endpoint check expects the running orchestrator to reject unauthenticated requests with HTTP 401.
Doctor never prints keys, JWTs, installation tokens, webhook secrets, or provider credentials.

Passing doctor does not prove paid provider authorization or successful installation of working-revision tools in a real Turn.
In subscription mode, provider preflight also checks the running authentication manager's safe login, storage, and block status without refreshing tokens or submitting inference.
Use [authentication status and recovery](provider-authentication.md#recover-access) to correct those prerequisites.
Doctor has its own shorter outer diagnostic budget.
Verify actual repository build/tests in controlled work and real ingress through a GitHub delivery returning HTTP 202.

## Webhook intake

Ingress rejects bodies over 25 MiB with HTTP 413 before authentication or recording; GitHub also omits deliveries beyond its own cap.
The orchestrator persists each verified delivery before it answers with HTTP 202 and handles it afterwards.
A delivery of an account that [`OMNIGREX_GITHUB_ACCOUNTS`](github-apps.md#public-apps-for-several-accounts) leaves out gets the same answer, but Omnigrex drops it without a log entry; preflight of the repository names the setting.
GitHub sends the Developer App an event when it is installed, removed, suspended, or given other repositories, without a subscription.
Omnigrex then reads again [which repositories it offers for new Work Items](github-apps.md#developer-app).

## Source-checkout diagnostics

Protocol, live-provider, Workflow, recovery, and upgrade qualification use isolated source-checkout gates.
See [runtime qualification](../contributors/runtime-qualification.md) rather than running test fixtures against deployment state.
Those gates do not replace production repository preflight and real delivery verification.
