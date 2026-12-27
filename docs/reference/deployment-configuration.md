# Deployment configuration reference

[Reference](README.md) · [Operator guide](../operators/README.md)

## Configuration layers

The no-clone stack uses [deploy/.env.pi.example](../../deploy/.env.pi.example), a common Compose file, exactly one backend overlay, and explicit overrides.
The source-built stack uses [.env.example](../../.env.example) and root [compose.yaml](../../compose.yaml).
Exported shell variables take precedence over `.env` during Compose interpolation.
An `.env` value reaches the process only when the Compose service forwards it; add an explicit service environment override for a binary setting not forwarded by the selected bundle.
`COMPOSE_FILE` in `.env` selects the Compose files, so run every command in the directory of that `.env`.

The binary validates settings in [internal/config/config.go](../../internal/config/config.go).
Compose-only image, port, secret-source, group, and healthcheck settings are interpreted by the bundle rather than that loader.
Do not assume an unset binary default equals the value supplied by Compose.

## Images and authority

| Setting | Meaning |
| --- | --- |
| `OMNIGREX_ORCHESTRATOR_IMAGE` | Exact qualified selected-backend orchestrator digest for no-clone deployment |
| `OMNIGREX_PI_IMAGE`, `OMNIGREX_PI_PLATFORM` | Required exact golden registry digest and supported Linux platform |
| `OMNIGREX_EXECUTION_BACKEND` | One installation backend, `docker` or `microsandbox`; selected by overlay |
| `OMNIGREX_DOCKER_GID` | Docker socket group, Docker only |
| `OMNIGREX_MICROSANDBOX_KVM_GID` | KVM device group, native overlay only |
| `OMNIGREX_SECRET_GID` | Dedicated secret-file group distinct from backend authority group |
| `OMNIGREX_GITHUB_DEVELOPER_APP_ID`, `OMNIGREX_GITHUB_REVIEWER_APP_ID` | Distinct numeric App identities |
| `OMNIGREX_RUNTIME_PROFILE_COMPATIBILITY_RESULTS_FILE` | Optional private absolute host path mounted for exact backend-scoped qualification results |

A change of the Pi image does not need `OMNIGREX_RUNTIME_PROFILE_COMPATIBILITY_RESULTS_FILE`.
When configured, the artifact must match the exact target image/platform, Runtime Profile contract, and backend family/contract version; startup and doctor reject stale evidence.
Leave the setting empty when you update, or replace it with separately qualified matching results.
Import records compatibility only, not Session migration or Participant rebinding authority.
See [imported compatibility results](../operators/upgrades.md#imported-compatibility-results).

See [release/image selection](../operators/installation.md), [App permissions](../operators/github-apps.md), and [secret placement](../operators/secrets.md).
`OMNIGREX_DATABASE_PASSWORD_FILE`, App private-key files, webhook-secret file, and provider-credentials file identify Compose host secret sources.
The orchestrator reads mounted secrets, including `OMNIGREX_DATABASE_PASSWORD_SECRET_FILE` for its PostgreSQL password path.
Never put secret contents into examples or command-line values.

## OpenAI authentication

| Setting | Meaning |
| --- | --- |
| `OMNIGREX_OPENAI_AUTH_MODE` | `api_key` by default, or explicit `subscription`; never automatic paid fallback |
| `OMNIGREX_PROVIDER_CREDENTIALS_FILE` | Literal API-key bundle; optional/empty for subscription-only use; unrelated provider keys remain selectable |
| `OMNIGREX_PROVIDER_AUTH_ROOT` | Binary default `/var/lib/omnigrex/provider-auth`; orchestrator-only mutable credentials, separate from workspace, runtime state, and mise roots |

Compose mounts its dedicated `provider-auth` volume at the fixed container root above.
A custom root requires a matching explicit environment/mount override.
See [provider authentication](../operators/provider-authentication.md) for login, status, recovery, account replacement, and protected backups.

## Runtime and maintenance budgets

| Setting | Supplied stack value or binary default |
| --- | --- |
| `OMNIGREX_AGENT_MAX_STEPS` | Unset: unlimited; positive decimal integer (1..2147483647) or `unlimited`; explicitly empty is invalid; the step budget of a Turn whose Agent Profile omits `max_steps`; [step budgets](agent-step-budgets.md) |
| `OMNIGREX_AGENT_TURN_CONCURRENCY_LIMIT` | 2 |
| `OMNIGREX_INFRASTRUCTURE_RETRY_LIMIT` | 1; decimal integer 0..10; how many times the coordinator retries a Turn that failed for an infrastructure cause before the `TURN_FAILED` Human Handoff, 0 retries nothing; a prompt failure, including a subscription quota, authentication, or configuration failure, a prerequisite conflict, and an exhausted step budget are never retried; [observability](../observability/application.md) |
| `OMNIGREX_PARTICIPANT_RETENTION_DURATION` | `720h`; how long the Participants of a closed Work Item are retained before their collection; [retention](../operators/retention.md) |
| `OMNIGREX_AGENT_TURN_MEMORY_MIB` | Compose 1024 MiB; unset binary 512 MiB |
| `OMNIGREX_CONTROL_PLANE_MEMORY` | Compose `6g`; memory limit of the orchestrator container, read by Compose alone; with Microsandbox the virtual machines of the agents run inside this limit, so raise it when you raise the memory of a Turn or the number of concurrent Turns |
| `OMNIGREX_AGENT_TURN_EXECUTION_TURN_TIMEOUT` | `2h` |
| `OMNIGREX_PI_STARTUP_TIMEOUT` | `10m` |
| `OMNIGREX_AGENT_TURN_EXECUTION_CLEANUP_TIMEOUT` | `10s` |
| `OMNIGREX_ASSIGNMENT_TOOL_CACHE_WARNING_MIB` | 1024 MiB, soft warning only |
| `OMNIGREX_ASSIGNMENT_TOOL_CACHE_POLL_INTERVAL` | `5m` |
| `OMNIGREX_READINESS_TIMEOUT` | Compose `60s`; unset binary `15s` |
| `OMNIGREX_HEALTHCHECK_TIMEOUT` | Compose `70s`, at least 10s beyond readiness |
| `OMNIGREX_SHUTDOWN_TIMEOUT` | `10s` |
| `OMNIGREX_STOP_GRACE_PERIOD` | Compose `1m`; must cover draining/cleanup plus final telemetry shutdown |

Startup and whole-Turn deadlines overlap; increasing one does not automatically increase the other.
See [installation sizing](../operators/installation.md#size-the-installation), [health](../operators/health-and-diagnostics.md), and [retention](../operators/retention.md).

## Policy, networking, and storage

| Setting | Purpose |
| --- | --- |
| `OMNIGREX_AGENT_INSTRUCTIONS_DIR` | Optional mounted operator guidance loaded at orchestrator startup |
| `OMNIGREX_AGENT_PATH_ENV_ALLOWLIST` | Approved comma-separated repository path-variable names |
| `OMNIGREX_HTTP_PORT` | Compose published HTTP port/address, default 8080 |
| `OMNIGREX_HTTP_ADDR` | Binary HTTP listener, default `:8080` |
| `OMNIGREX_UI_URL` | Optional HTTP or HTTPS address at which people open the Omnigrex UI, without credentials, query, fragment, spaces, or brackets; what a person wrote or did in Omnigrex, mirrored to a Linked Issue, and an Issue that a person asks Omnigrex to create link to the Work Item there, and carry no link while it is unset; the single-user mode also serves the UI at its host, see [the UI listener](#the-ui-listener); write a host with other than ASCII letters in its `xn--` form, as browsers send it |
| `OMNIGREX_UI_ADDR` | Listener of the UI and its API, `omnigrex-ui:8082` with the supplied Compose files; empty, the default, serves neither; see [the UI listener](#the-ui-listener) |
| `OMNIGREX_UI_USER_HEADER`, `OMNIGREX_UI_NAME_HEADER`, `OMNIGREX_UI_EMAIL_HEADER` | The headers in which the authentication proxy names the person, by default `Remote-User`, `Remote-Name`, and `Remote-Email`; the name and the email address are optional; something that cannot be the name of a header refuses the start |
| `OMNIGREX_UI_SINGLE_USER` | A fixed name for everybody who opens the UI, instead of the headers; empty by default |
| `OMNIGREX_GITHUB_COLLABORATION` | `on` by default, or `off`; any other value refuses the start; `off` turns Linked Issues, labels, and `/omnigrex` commands off for the whole installation, while pull requests, reviews, checks, and merges go on; see [how people work](../operators/omnigrex-ui.md#choose-how-people-work) for which value to choose, and [GitHub collaboration](../operators/github-collaboration.md) |
| `OMNIGREX_GITHUB_ACCOUNTS` | The GitHub accounts, users and organizations, that Omnigrex works for, separated by commas; empty, the default, stands for every account that the Apps are installed on; something that cannot be the name of an account refuses the start; required in practice for [public Apps](../operators/github-apps.md#public-apps-for-several-accounts) |
| `OMNIGREX_MCP_ADDR`, `OMNIGREX_MCP_ENDPOINT_URL` | Private MCP listener/address contract; never expose publicly |
| `OMNIGREX_WORKSPACE_VOLUME`, `OMNIGREX_RUNTIME_STATE_VOLUME`, `OMNIGREX_MISE_VOLUME` | Logical Docker storage names, must match actual overridden volumes |
| `OMNIGREX_DOCKER_AGENT_NETWORK` | Private agent network, must match the selected Compose network |
| `OMNIGREX_WORKSPACE_ROOT`, `OMNIGREX_RUNTIME_STATE_ROOT`, `OMNIGREX_WORKSPACE_CAPTURE_ROOT`, `OMNIGREX_MISE_ROOT` | Control-plane storage roots with protected binding/ownership requirements |

Some advanced settings require Compose environment/mount overrides; use the loader and selected bundle together as the exact contract.
Backend and namespace bindings are immutable after initialization.
Changing only a Compose project name is insufficient to isolate a second installation.
See [agent policy](../operators/agent-policy.md), [native backend settings](../operators/backends.md#native-configuration-and-storage), and [installation](../operators/installation.md#parallel-installations).

## The UI listener

The UI and its API have a listener of their own, which is off until `OMNIGREX_UI_ADDR` names an address.
[The Omnigrex UI](../operators/omnigrex-ui.md) says how to turn it on, with a complete example of a proxy, and [What the UI shows](omnigrex-ui.md) what people find there.

Omnigrex has no accounts: an authentication proxy signs people in and passes who they are in the three headers above.
A request without the user header is refused with status 401.
**Anyone who reaches the listener around the proxy can claim to be anyone, because Omnigrex believes the headers.**
Let only the proxy reach it, and have the proxy replace these headers on every request, also when a client sent them itself.
Everyone who passes the proxy may do everything that the UI offers, whatever their role in a repository is.

| Address or network | Rule |
| --- | --- |
| `OMNIGREX_UI_ADDR=omnigrex-ui:8082` | The value for the supplied Compose files: the name is the orchestrator's on the network `ui`, which is there for the UI alone |
| `OMNIGREX_UI_ADDR=:8082` | Do not use it: with the Docker backend, agent containers share the `agent` network with the orchestrator and would reach the listener, too |
| A proxy in a container | Attach it to the `ui` network, `omnigrex-ui` by default, and let it forward to `omnigrex-ui:8082`; never attach it to `backend`, which holds PostgreSQL, or to `agent` |
| A proxy on the host | The Compose files publish no port for the listener, so publish it on the host's loopback alone, with the override below, and let the proxy forward to `127.0.0.1:8082` |

The proxy must pass on the original `Host` header, because Omnigrex compares it with the origin of a write when a browser does not say where the write comes from.
It must also let the [event stream](omnigrex-ui.md#the-event-stream) through; [Another proxy](../operators/omnigrex-ui.md#another-proxy) lists everything that a proxy has to do.

[Doctor](../operators/health-and-diagnostics.md#repository-preflight) passes its check `ui` with a notice in these cases:

- the UI is on without `OMNIGREX_UI_URL`,
- `OMNIGREX_UI_URL` is set while the UI is off, so that links on GitHub lead nowhere, or
- the UI and GitHub collaboration are both off, so that nobody can use Omnigrex.

It cannot see whether a proxy sets the headers.

### One person without a proxy

`OMNIGREX_UI_SINGLE_USER` is for one person who runs Omnigrex for themselves, without a proxy.
It answers only at `localhost`, at an IP address, or at the host in `OMNIGREX_UI_URL`, at any port, and refuses every other name with status 403, so that no site whose name leads to the listener can act for that person; to open it at a name of your own, set `OMNIGREX_UI_URL`.
Everyone who reaches the listener is then that person, so publish it where nobody else reaches it, with `OMNIGREX_UI_ADDR=omnigrex-ui:8082` and this Compose override:

```yaml
services:
  orchestrator:
    ports: ["127.0.0.1:8082:8082"]
```

Docker Desktop lets every container reach what the host publishes on its loopback, through `host.docker.internal`, so agents of the Docker backend can reach a published listener there, and such an agent can claim to be anyone.
With Docker Desktop, run the proxy in a container on the `ui` network instead, and publish no port for the listener.

## Telemetry and qualification

[Observability](../operators/observability.md) owns OTLP endpoints, headers, samplers, metrics opt-in, and export timing.
[Runtime qualification](../contributors/runtime-qualification.md) owns `OMNIGREX_PI_*` fixture/upgrade/live-gate inputs.
In particular, `OMNIGREX_PI_DEPLOY_ORCHESTRATOR_IMAGE` and `OMNIGREX_PI_DEPLOY_IMAGE` select test script images, not normal deployment images.
Do not place qualification credentials or compatibility output in source control.
