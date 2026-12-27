# Install Omnigrex

[Operator guide](README.md) · [Documentation hub](../README.md)

You install Omnigrex from a release, without a source checkout.
The steps lead from an empty directory to a repository that agents can work on.

## Before you start

You need:

- A Linux host on amd64 with Docker Engine 28 or newer and Docker Compose 2.33.1 or newer.
- A public host name that leads to this host, because GitHub has to reach it over HTTPS.
- The right to create GitHub Apps for the account or organization that owns your repositories.
- An API key of a model provider, or a ChatGPT subscription.

Agents run code from your repositories, and Omnigrex controls Docker on the host.
So read [requirements and the trust model](requirements.md) first, and connect only repositories that you trust.

Agents run on Docker unless you choose Microsandbox, which isolates them in virtual machines and needs `/dev/kvm`.
[Backends](backends.md) compares them, and you cannot change the backend later without [starting over](start-over.md).

Connect each repository to one installation only.
If another installation worked on it before, first [remove its leftover branches](start-over.md#leftover-branches).

## 1. Download a release

Choose a version from the [releases](https://github.com/jozala/omnigrex/releases), read its notes, and put it in place of `X.Y.Z`:

```sh
VERSION=X.Y.Z
mkdir omnigrex
cd omnigrex
for asset in payload.tar.gz candidate.json SHA256SUMS release.json; do
  curl -fSLO "https://github.com/jozala/omnigrex/releases/download/v${VERSION}/${asset}"
done
sha256sum -c SHA256SUMS
tar -xzf payload.tar.gz
cd deploy
```

Run every later command in this `deploy` directory.
It will hold your settings in `.env` and your secrets in `secrets/`, so keep it private.

## 2. Run the setup script

```sh
sh setup.sh
```

The script asks for the backend, for how agents reach their models, and for your host name and GitHub organization.
It then:

- writes `.env`, with the exact images of the release,
- creates the database password and the webhook secret,
- gives the containers, but not other users of the host, access to `secrets/`, and
- prints links with which you create the GitHub Apps in the next step.

It ends with a list of what is still missing.
Run it again whenever you added something: it keeps what there is, and asks only for the rest.

## 3. Create the GitHub Apps

Omnigrex needs two Apps, so that the Reviewer can approve what the Developer wrote.
Each link opens GitHub's form with the permissions and events filled in.

1. Open the link for the **Developer App**, and give the App a name.
2. Paste the content of `secrets/github-webhook-secret` into **Webhook secret**, and create the App.
3. On the page of the App, note the **App ID**.
   Choose **Generate a private key**, and save the file as `secrets/github-developer-private-key.pem`.
4. Do the same with the link for the **Reviewer App**, which has no webhook, and save its key as `secrets/github-reviewer-private-key.pem`.
5. Choose **Install App** on both pages, and give both Apps access to every repository that agents shall work on.
6. Run `sh setup.sh` again, and enter the two App IDs.

[GitHub Apps](github-apps.md) lists every permission and event with its reason.

## 4. Give agents access to models

With **API keys**, write `secrets/provider-credentials.json`, with one entry for each provider that your agents use:

```json
{
  "openai": {
    "type": "api_key",
    "key": "REPLACE_WITH_YOUR_KEY"
  }
}
```

Then run `sh setup.sh` again, which sets the access to the file.

With a **ChatGPT subscription**, there is nothing to do yet: you sign in after the start.
See [provider authentication](provider-authentication.md) for both.

## 5. Route HTTPS to Omnigrex

Omnigrex listens on `127.0.0.1:8080`, and a proxy on the same host has to forward the webhook of GitHub to it.
With [Caddy](https://caddyserver.com/docs/), which also gets the certificate, this is the whole configuration:

```caddyfile
omnigrex.example.com {
  handle /webhooks/github {
    reverse_proxy 127.0.0.1:8080
  }

  respond 404
}
```

For another proxy, see [what it has to do](#https-ingress).

## 6. Start Omnigrex

When nothing is missing, `sh setup.sh` prints the commands for your installation.

### Docker bundle

```sh
docker compose up -d --no-build --wait
```

### Microsandbox bundle

Microsandbox has an image cache of its own, so load the Pi image into it first:

```sh
docker compose run --rm --no-deps -T --entrypoint /usr/local/bin/msb orchestrator image pull "$(sed -n 's/^OMNIGREX_PI_IMAGE=//p' .env)"
docker compose up -d --no-build --wait
```

### Sign in to ChatGPT

Only with a ChatGPT subscription, [sign in](provider-authentication.md#sign-in) now:

```sh
docker compose exec orchestrator /usr/local/bin/omnigrex auth login
```

## 7. Connect a repository

1. Commit a Workflow and its agents to the default branch, as [Connect a repository](../repository-owners/connect-a-repository.md) describes.
   The [development Workflow](../repository-owners/development-workflow.md) is a good first one.
2. Check the installation together with this repository:

   ```sh
   docker compose exec orchestrator /usr/local/bin/omnigrex doctor --repository OWNER/REPOSITORY
   ```

   Every line has to say `PASS`.
   A line that fails says what is wrong, and [troubleshooting](troubleshooting.md) helps with the rest.
3. Check that GitHub reaches Omnigrex, which `doctor` cannot see.
   On the page of the Developer App, open **Advanced**, and require that a recent delivery got the response `202`.
   You can redeliver one there after you corrected the proxy.

Do this for every repository that you add later, too.

## After the installation

1. [Turn the UI on](omnigrex-ui.md).
   Without it, people work through GitHub Issues only.
2. Let one small [first Work Item](../users/first-work-item.md) run.
3. Set up [backups](backup.md#plan-your-backups) and [monitoring](observability.md), and read how to [maintain the host](host-maintenance.md).

The rest of this page is for looking things up.

## What runs on the host

```mermaid
flowchart LR
  github["GitHub"] -->|webhooks| proxy["Your HTTPS proxy"]
  people["People"] -->|UI| proxy
  subgraph host["Your host"]
    proxy -->|"port 8080: webhooks, 8082: UI"| orchestrator["Orchestrator"]
    orchestrator --> postgres[("PostgreSQL")]
    orchestrator -->|starts and stops| agents["Agent environments: containers or virtual machines"]
    agents -->|"port 8081: tools"| orchestrator
  end
  orchestrator -->|GitHub Apps| github
  agents --> models["Model providers"]
```

The orchestrator and PostgreSQL run all the time.
Each Agent Turn has an environment of its own, which Omnigrex removes when the Turn has ended.

| Volume | What it holds | Backup |
| --- | --- | --- |
| `omnigrex-postgres` | Work Items, conversations, plans, and the history | [Yes](backup.md) |
| `omnigrex-runtime-state` | Agent Sessions and Workspace Captures | Yes, together with the database |
| `omnigrex-provider-auth` | The sign-in to ChatGPT, if you use one | [Yes](provider-authentication.md#renewal-and-storage) |
| `omnigrex-workspaces` | Checkouts of your repositories | No, Omnigrex creates them again |
| `omnigrex-mise` | Tools that the repositories install | No, the same |
| `omnigrex-microsandbox`, only with Microsandbox | Image cache, virtual machines, and the native journal | The journal only, as the backup procedure does |

## HTTPS ingress

Only `POST /webhooks/github` has to be public.
The proxy has to:

- use a certificate that GitHub trusts,
- forward the path, the body, and the headers `X-Hub-Signature-256`, `X-GitHub-Delivery`, and `X-GitHub-Event` unchanged,
- accept bodies of up to 25 MiB, and
- send the headers of a request within five seconds and the whole request within fifteen.

`OMNIGREX_HTTP_PORT` in `.env` is the address on which Omnigrex listens, `127.0.0.1:8080` as the setup script writes it.
For a proxy on another host, change it to an address that this proxy reaches, and let a firewall keep others away.

A proxy that runs in a container joins the Compose network `ui`, named `omnigrex-ui` by default, and forwards to `omnigrex-ui:8080` instead.
Do not attach it to `backend`, which holds PostgreSQL, or to `agent`.
Keep port 8081, with which agents call Omnigrex, private.

### A proxy for the UI

The UI needs a proxy that signs people in, unless only you use it.
[The Omnigrex UI](omnigrex-ui.md#turn-it-on-behind-a-proxy) has a complete example that takes the place of the proxy above and serves the webhook as well, and [lists what another proxy has to do](omnigrex-ui.md#another-proxy).

## Size the installation

Two Agent Turns run at the same time, with 1 GiB of memory each.
Leave room for the orchestrator, PostgreSQL, and what your repositories compile, and for Microsandbox also for its virtual machines.

| Setting in `.env` | Meaning |
| --- | --- |
| `OMNIGREX_AGENT_TURN_CONCURRENCY_LIMIT` | How many Agent Turns run at the same time |
| `OMNIGREX_AGENT_TURN_MEMORY_MIB` | Memory of each |
| `OMNIGREX_CONTROL_PLANE_MEMORY` | Memory limit of the orchestrator, `6g` by default; with Microsandbox it includes the virtual machines, so raise it with the two above |
| `OMNIGREX_MICROSANDBOX_CPUS`, `OMNIGREX_MICROSANDBOX_ROOT_DISK_MIB` | CPUs and disk of each virtual machine |

A Turn that prepares a large repository can need more than the ten minutes of `OMNIGREX_PI_STARTUP_TIMEOUT`.
[Deployment settings](../reference/deployment-configuration.md) has all settings.

## Compose files

`COMPOSE_FILE` in `.env` names the common Compose file and the one of your backend.
Append files of your own to it, such as for [agent guidance](agent-policy.md) or [the UI](omnigrex-ui.md#one-person-without-a-proxy).

Values that you export in a shell win over `.env`.
To see what Compose really uses, without the secrets:

```sh
docker compose config --format json |
  jq '.services.orchestrator | {image} + (.environment | {OMNIGREX_PI_IMAGE, OMNIGREX_PI_PLATFORM, OMNIGREX_EXECUTION_BACKEND})'
```

## Parallel installations

The names of the volumes and networks are fixed, so another Compose project name alone does not separate two installations on one host.
Give the second one other names for every volume and for the networks `omnigrex-backend`, `omnigrex-agent`, and `omnigrex-ui`, and change the settings that name them, with the Microsandbox namespace.

## Without the setup script

The script only writes files, and you can do the same by hand:

1. Copy `.env.pi.example` to `.env` with mode 0600, and create `secrets/` with mode 0700.
2. Take the images for `OMNIGREX_ORCHESTRATOR_IMAGE` and `OMNIGREX_PI_IMAGE` from `images` in `../build.json`, with their digests.
   Microsandbox has an orchestrator image of its own, `orchestrator-microsandbox`, and its own file in `COMPOSE_FILE`, `compose.pi-microsandbox.yaml`.
3. Create the secrets and set the groups, as [Secrets](secrets.md) describes.
4. Create the Apps, as [GitHub Apps](github-apps.md) describes.

## What a release contains

| File | Content |
| --- | --- |
| `payload.tar.gz` | The Compose files, `setup.sh`, the example of `.env`, `build.json` with the exact images, and the licenses |
| `candidate.json` | The source commit and the CI run that tested it |
| `release.json` | The version, whether it is an alpha or stable, and its breaking changes |
| `SHA256SUMS` | Checksums, which detect a damaged download but are not a signature |

Omnigrex is before version 1.0: a stable release is the recommended one, but it does not promise production readiness or lasting compatibility.
The images are for Linux on amd64, public, and named by digest; there is no `latest`.
[Publish a product release](../contributors/releases.md) says how a release is tested.

Next: [The Omnigrex UI](omnigrex-ui.md), then [backup](backup.md).
