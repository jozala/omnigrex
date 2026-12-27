# Deployment configuration reference

[Reference](README.md) · [Operator guide](../operators/README.md)

## Configuration layers

The no-clone stack uses [deploy/.env.pi.example](../../deploy/.env.pi.example), a common Compose file, exactly one backend overlay, and explicit overrides.
The source-built stack uses [.env.example](../../.env.example) and root [compose.yaml](../../compose.yaml).
Exported shell variables take precedence over `.env` during Compose interpolation.
An `.env` value reaches the process only when the Compose service forwards it; add an explicit service environment override for a binary setting not forwarded by the selected bundle.
Keep the exact `COMPOSE_FILE` exported for every operational shell.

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

A normal supported Pi image rollout without Session migration does not require `OMNIGREX_RUNTIME_PROFILE_COMPATIBILITY_RESULTS_FILE`.
When configured, the artifact must match the exact target image/platform, Runtime Profile contract, and backend family/contract version; startup and doctor reject stale evidence.
Clear an obsolete optional import setting or replace it with separately qualified matching results while preserving historical private artifacts and ledger evidence.
Import records compatibility only, not Session migration or Participant rebinding authority.
See [normal rollout and optional qualification](../operators/upgrades.md#runtime-profile-image-change).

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
See [installation sizing](../operators/installation.md#5-size-the-installation), [health](../operators/health-and-diagnostics.md), and [retention](../operators/retention.md).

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
See [agent policy](../operators/agent-policy.md), [native backend settings](../operators/backends.md#native-configuration-and-storage), and [installation](../operators/installation.md#2-stage-deployment-files).

## The UI listener

The UI and its API have a listener of their own, which is off until `OMNIGREX_UI_ADDR` names an address.
The UI shows the overview of the Work Items of all repositories, the inbox, a page for each Work Item, and the page "Usage" at `/usage`.
People [create Work Items, start Workflows on them, move them forward, and write to their agents](repository-configuration.md#acting-in-omnigrex-itself) in it.
The inbox, at `/inbox`, lists the Work Items that wait for input, are in Human Handoff, are idle, or are completed with a Change Proposal that is still open, each with what it needs, and the one that waits longest first.
Its filter "Only Work Items involving me" shows those that the person created or acted on in Omnigrex; it knows nothing of what they did on GitHub.
It reads nothing from GitHub: whether a Change Proposal is still open comes from the events of the pull request, so when one is lost, a completed Work Item stays in the inbox after its pull request was merged or closed.
Close such a Work Item to take it out.
A completed Work Item is missing in the inbox when the event of the reopening of its pull request is lost, or when an older closing arrives after it, until work on the Work Item goes on with that pull request.
It is missing, too, when Omnigrex recorded no open pull request for it: when the pull request was reopened while an agent worked whose outcome did not verify it, or when an agent opened one and ended with an outcome of the kind `done`.
The page of a Work Item, at `/work-items/W-12` for W-12, holds its state, its Change Proposal, the last CI outcome, its description, its plan revisions, each to read in full, and a timeline of what people and agents said and of the starts and ends of the Attempts and Stages.
Every text there, in the inbox, in the overview, and on the page "Usage" has `[REDACTED]` in place of a credential of the deployment, as the comments on a Linked Issue do.
The database keeps what people wrote, and the questions, the summary, and the output of an agent, with such a credential in them, but the messages and Reviews of agents without it.
The timeline has no entry for the start of a Stage and the end of an Attempt that happened before Omnigrex recorded these times, nor for the end of such a Stage.
The overview tells the estimated cost of each Work Item, the page of a Work Item its tokens and cost by Stage, and the page "Usage" those of every repository and Work Item.
The cost is an estimate in US dollars at the list prices that Pi knows, and not what is paid with a subscription; a model without a price has tokens and no cost.
Calls can be missing from these figures, and the log then says so: Omnigrex stores no more than 10,000 calls and 20 different models of a Turn, and gives up those that the database does not take in time.
Omnigrex keeps these numbers forever, also after the retention removed the Agent Session.
An Agent Image from before this version reports no usage, and neither does a Turn that ended before the upgrade.
An open page [updates by itself](#live-updates).
The UI shows HTML in a Markdown text as text and an image as a link, and loads nothing from other sites.
Omnigrex has no accounts: an authentication proxy, such as Authelia behind a reverse proxy, signs people in and passes who they are in the headers above.
A request without the user header is refused with status 401.
**Anyone who reaches the listener around the proxy can claim to be anyone, because Omnigrex believes the headers.**
Let only the proxy reach it, and have the proxy replace these headers on every request, also when a client sent them itself.
With the supplied Compose files, set `OMNIGREX_UI_ADDR=omnigrex-ui:8082`: the name is the orchestrator's on the network `ui`, which is there for the UI alone.
Do not listen on every interface, as `:8082` does: with the Docker backend, agent containers share the `agent` network with the orchestrator and would reach the listener, too.
Everyone who passes the proxy may do everything that the UI offers, whatever their role in a repository is.
[Doctor](../operators/health-and-diagnostics.md#repository-preflight) passes its check `ui` with a notice when the UI is on without `OMNIGREX_UI_URL`, when `OMNIGREX_UI_URL` is set while the UI is off, so that links on GitHub lead nowhere, and when the UI and GitHub collaboration are both off, so that nobody can use Omnigrex.
It cannot see whether a proxy sets the headers.

The supplied Compose files publish no port for the listener.
Attach a proxy that runs in a container to the `ui` network, `omnigrex-ui` by default, and let it forward to `omnigrex-ui:8082`.
Do not attach it to `backend`, which holds PostgreSQL, or to `agent`.
For a proxy on the host, publish the port on the host's loopback alone, with the override below, and let it forward to `127.0.0.1:8082`.
The proxy must pass on the original `Host` header, because Omnigrex compares it with the origin of a write when a browser does not say where the write comes from.

Omnigrex stores the user, the name, and the email address of everyone who opened the UI, and takes over a name or an address that changed.
It writes none of them to its logs or telemetry, and the traces of the UI hold neither the address nor any header of a request.

### Live updates

The overview, the inbox, and the page of a Work Item follow what changes, whoever changed it, within a few seconds, and show the tool that each running agent called last, whether it runs, succeeded, or failed, and the steps that the Turn used of its budget.
What an agent ran with the tool, what the tool returned, and what the agent says while it works are not shown.
An open page has one event stream, `GET /api/events`, which names the Work Items that changed; the page then reads them again.
When a page opens, it reads what it shows at once, and once more when its stream is there, so that it does not wait for the stream and misses nothing that changed in between.
Several changes in a short time are one read, and between two reads of its own accord a page waits 2 seconds, or 3 seconds in the overview.
Each model call that is stored is such a change, so the cost and the tokens grow while an agent works; its last calls can appear a few seconds after it ended.
The page "Usage" adds up every call that there ever was, so it reads again at most every 30 seconds, and when its tab is shown again.
What a person can do is read again only when a Stage or an Attempt started or ended, when the state changed, when somebody gave a Review or ran an action, after the merge, when the person did something, or when the tab is shown again, because that asks GitHub; when it is out of date for another reason, such as a new commit, Omnigrex refuses the action and says why.
A Review is of the commit that the page showed when the person began it, so after a new commit Omnigrex refuses it.
After a refusal for any reason, the page reads the Change Proposal again, and when that is at another commit, the form says so and the button to submit the Review names it; only this button takes the new commit, and the text and the comments on lines stay.
Until the page knows the new commit, the button stays as it was, and Omnigrex refuses the next click again.
When a write got no answer and the person repeats it, the page sends it as the same one, also after it updated itself, so nothing is done twice.
Workflow Definitions, Agent Profiles, and the lists of their files at a commit are read from GitHub once and then kept in at most 16 MiB of memory; whether Omnigrex still has access, the head of the default branch, the Change Proposal, and its checks are read each time.

Each visible window or tab holds one connection for its stream; a tab that is not visible closes it, and reads once when it is shown again.
A browser opens at most six connections to one host over HTTP/1.1, so with six or more visible windows of Omnigrex the pages would wait for each other; a proxy that serves the UI over HTTP/2 or HTTP/3 has no such limit.
The stream sends a line at least every 15 seconds, also when nothing happens, so a proxy may cut connections that are silent for longer, but not sooner.
Omnigrex disconnects a reader that takes nothing for 10 seconds, and ends every stream when it stops.
A page whose stream ends, or cannot be opened, works on, tries again after a second at first and after about a minute in the end, and reads everything again once the stream is there; after 30 seconds without one it says that it does not update by itself now.
Omnigrex checks who a person is when the stream opens, so a stream that is open stays open after their sign-in ended, until it breaks off; it names Work Items, Stages, and tools, and no text.
See [a proxy for the UI](../operators/installation.md#a-proxy-for-the-ui) for what the proxy needs.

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

The API under `/api` serves the UI, follows [its OpenAPI contract](../../api/openapi.yaml), and is unstable: it can change with every release.

## Telemetry and qualification

[Observability](../operators/observability.md) owns OTLP endpoints, headers, samplers, metrics opt-in, and export timing.
[Runtime qualification](../contributors/runtime-qualification.md) owns `OMNIGREX_PI_*` fixture/upgrade/live-gate inputs.
In particular, `OMNIGREX_PI_DEPLOY_ORCHESTRATOR_IMAGE` and `OMNIGREX_PI_DEPLOY_IMAGE` select test script images, not normal deployment images.
Do not place qualification credentials or compatibility output in source control.
