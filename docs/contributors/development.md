# Set up source development

[Contributor guide](README.md) · [Testing](testing.md)

## Install and check

Clone the repository and install mise, Git, and Docker with Compose 2.33.1 or newer.
The pinned Go and Node toolchains are declared in [mise.toml](../../mise.toml).

```sh
mise install
mise run check
```

The normal gate formats nothing automatically: it checks formatting, static analysis, package reachability and test-support isolation, race-enabled unit tests, the UI, Compose rendering, and documentation links.
Use `mise run format` to apply Go formatting and `mise run ui-format` to apply that of the UI when needed.
Use `mise run deadcode` for the function-level analysis that CI also runs; it compiles the pinned tool only when requested.
Compose rendering uses fixture values and does not require deployment secrets or start containers.

## Work on the UI

The UI is a React application in `ui/`, written in TypeScript and built with Vite.
`ui/package.json` names exact npm versions, `ui/package-lock.json` locks everything that they need, and every task below installs from the lock first.

| Task | What it does |
| --- | --- |
| `mise run ui-check` | Checks the generated API client, the types, and the lint rules, and runs the unit tests; part of `mise run check` |
| `mise run ui-generate` | Generates the API client from the contract |
| `mise run ui-build` | Builds the UI into `internal/ui/application/dist`, which the Go build embeds and Git ignores |
| `mise run ui-dev` | Serves the UI with live reload at `http://localhost:5173` and takes the API from an orchestrator at `127.0.0.1:8082` |
| `mise run test-ui-browser` | Builds the UI and runs its two [browser suites](testing.md#browser-suites-of-the-ui) |

`api/openapi.yaml` is the contract of the API.
Change it first, run `mise run ui-generate`, and commit the client together with it; `ui-check` fails while the two differ.
Scenarios in `internal/scenario/configurabletarget` hold what the orchestrator answers against the same contract.

Building Omnigrex needs no Node: `go build ./cmd/omnigrex` also compiles without the built UI, and such a binary serves a page that says how to build it.
The Go tests of `agent/pi` need it, because they run the event projection of the agent runner.
Both orchestrator images build the UI in a stage of their own, so they always contain it.
`mise run ui-dev` needs an orchestrator that serves its UI, which is simplest in the [single-user mode](../reference/deployment-configuration.md#the-ui-listener).
Build pages from the components of the [design system](ui-design-system.md).
The texts that the UI shows come from agents and from people outside of the deployment, so render Markdown with `ui/src/Markdown.tsx` alone, which keeps HTML as text, drops unsafe links, and shows an image as a link.
A single line break in these texts breaks the line, as in a comment on GitHub, but not in a plan revision, which is written like a file.
Links between the pages of the UI load the application again, so it needs no routing library.
Name a package that the built UI contains in [THIRD_PARTY_NOTICES.md](../../THIRD_PARTY_NOTICES.md); a unit test of the UI fails while one is missing.

## Build the images

```sh
mise run pi-image
mise run image
```

For the SDK-enabled orchestrator, build on Linux/amd64:

```sh
docker build --file Dockerfile.microsandbox --target runtime --tag omnigrex/orchestrator-microsandbox:dev .
```

The native image packages pinned runtime/firmware/SDK dependencies and the source-pinned guest agent.
The ordinary Dockerfile builds the static Docker backend.
Selecting Microsandbox in a binary without SDK support fails explicitly.
See [backend constraints](../operators/backends.md).

### Docker orchestrator package policy

The orchestrator installs `bash`, `ca-certificates`, `curl`, `git`, `jq`, `gcc`, `musl-dev`, `openssh-client-default`, and `ripgrep` with `apk add --no-cache` and normal signature verification.
Each build records its actual installed closure, including base and transitive packages, as sorted `apk info -v` output at `/usr/share/omnigrex/apk-packages.txt`.
Inspect the inventory bound to an exact image digest without relying on mutable tags.

```sh
docker run --rm --entrypoint /bin/cat IMAGE@sha256:DIGEST /usr/share/omnigrex/apk-packages.txt
```

Verify a built orchestrator image against required tools, compiler and header function, Git HTTPS support, CA certificates, non-root execution, and inventory agreement.

```sh
sh scripts/check-orchestrator-image.sh omnigrex/orchestrator:dev-amd64
sh scripts/check-orchestrator-image.sh omnigrex/orchestrator:dev-arm64
```

Refresh installed OS packages intentionally so the package-installation layer is genuinely uncached on each checked architecture.

```sh
docker buildx build --no-cache-filter runtime --platform linux/amd64 --load --tag omnigrex/orchestrator:dev-amd64 .
docker buildx build --no-cache-filter runtime --platform linux/arm64 --load --tag omnigrex/orchestrator:dev-arm64 .
```

Docker build-layer caching and APK `--no-cache` are distinct mechanisms.
The former controls whether Docker reuses the installation layer, while the latter controls only whether APK keeps a local package cache inside that layer.
Retain released images for recovery because rebuilding a source commit is not a substitute for preserving its qualified image.
See [orchestrator package decision](../decisions/0033-resolve-orchestrator-packages-from-signed-alpine-repositories.md).

## Run a local stack

The root [compose.yaml](../../compose.yaml) and [.env.example](../../.env.example) describe the Docker development stack.
It source-builds the orchestrator and uses an exact registry-pinned Pi image.
Complete the authoritative [App](../operators/github-apps.md), [secret](../operators/secrets.md), [ingress](../operators/installation.md#https-ingress), and [repository setup](../repository-owners/connect-a-repository.md) procedures first.

Copy `.env.example` to a private `.env`, configure required values, and set a real `OMNIGREX_PI_IMAGE` digest with matching `OMNIGREX_PI_PLATFORM`.
The ordinary stack uses the selected production bundle and currently requires `linux/amd64`, even on Apple Silicon.
Provision its exact image before startup; a locally built ARM64 image cannot bypass fresh production admission.
For native ARM64 development, use the explicit source-built [candidate/protocol qualification paths](runtime-qualification.md#pi-protocol-diagnostic), not this full-stack procedure.
Retained ARM64 Participants keep their original contracts independently of the production selection.

From the checkout, select only the root development Compose file, keeping any explicit overrides in the same selection:

```sh
export COMPOSE_FILE=compose.yaml
docker compose up --build --wait
docker compose exec orchestrator /usr/local/bin/omnigrex doctor --repository OWNER/REPOSITORY
```

Do not reuse a downloaded no-clone bundle's Compose selection by accident.
Default named resources are fixed; parallel setups need complete storage/network/namespace overrides as described in [installation](../operators/installation.md#parallel-installations).
Require all-pass preflight and real webhook verification before a test Work Item.

## Develop through Omnigrex

Agents working on this repository need its system tools and Docker-backed tests inside the execution environment.
Use the [Omnigrex development image](development-image.md) with Microsandbox rather than expecting the Docker backend to supply a host daemon.
The agent environment has a private guest daemon and no host Docker socket.

Next: [Choose tests](testing.md).
