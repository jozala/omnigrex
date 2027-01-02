# Build and promote the Omnigrex development image

[Contributor guide](README.md) · [Repository environments](../repository-owners/development-environments.md)

The image at `agent/environments/omnigrex/Dockerfile` supports agents developing Omnigrex itself.
It extends Pi with checksum-locked Docker Engine 29.8.1, Compose 5.6.0, Buildx 0.38.0, and Debian Bookworm/amd64 iptables, jq, and headless Chromium dependency closures.
The golden image already provides GCC and Make.
The derived environment preserves Pi resources, entrypoint, workspace, UID/GID 10001, and its OCI source label.

## Prerequisites

Use Microsandbox on Linux/amd64 KVM with `hardware-isolation`, `nested-containers`, and `tool-installation` capabilities.
Use the native orchestrator of the same release, because its patched guest agent delegates the memory controller.
An Agent Participant has an aggregate ceiling of 512 PIDs for its workload.
See [decisions 0028](../decisions/0028-keep-a-domain-parent-for-nested-containers.md) and [0029](../decisions/0029-preserve-historical-pid-budgets-and-size-new-participants.md).

## Build and exercise locally

```sh
mise run development-image
mise run test-development-image-cache
mise run test-development-image-browser
mise run test-development-image-unit
```

The build first creates the current checkout's Linux/amd64 `omnigrex/development-golden:dev`, so bootstrap/storage paths match even before publication.
Release CI and production-derived image qualification use the exact digest in `agent/pi/selected-bundle.json`, which can originate from an older source commit.
The local source-built path above is explicitly candidate testing, not production adoption.
Publishing candidates never edits that selection or a repository pin.
The image embeds `omnigrex-environment`: bootstrap changes require rebuilding and qualifying the agent image, not only restarting or rebuilding the orchestrator.
An already retained Participant continues using its immutable image; it does not acquire new bootstrap behavior through rollout.
For bootstrap fixes, explicitly build and qualify a new Pi candidate through the [bundle selection procedure](runtime-qualification.md), then select its qualified digest before building the production-derived development image.
The older selected base does not acquire bootstrap changes from the current checkout; ordinary Mise qualification will expose that mismatch rather than bypass it.
For an externally qualified base, build with `--platform linux/amd64 --target development --file agent/environments/omnigrex/Dockerfile --build-arg OMNIGREX_GOLDEN_IMAGE=<exact-golden-reference>`.
The base must provide supported `pi-rpc/v2` storage under `/home/omnigrex/.local/share/mise` and `/home/omnigrex/.local/share/omnigrex-tool-data`.

Only the `development` target is published.
Cache, browser, and repository qualification targets add disposable fixtures excluded from the production image.
Repository qualification runs `scripts/go-test.sh -race ./... ./.github/workflows`, including the hidden workflow-test package.
Named build contexts supply documentation, workflow sources, and the website Dockerfile and scripts those tests read only to this disposable target; these qualification-only sources are not published image content.
Before a release candidate, the independent CI `development-qualification` job must pass the module-source check, Chromium launch/rendering check, and unit suite with the selected-bundle-derived image's actual system tools, including jq-based deployment fixtures.
The required `check` job waits for this qualification, Docker checks, and Microsandbox qualification, and the release candidate waits for `check`.

## Repository Go and Node

The development image contains complete, target-platform Go and Node distributions at `/usr/local/share/mise/installs/<tool>/<version>`, outside all runtime attachments.
These directories are root-owned and non-writable by UID/GID 10001.
The build lets mise initialize its native major/minor/latest aliases before switching to the agent identity, so read-only Turns do not need to repair missing aliases.
Mise discovers them natively when the working revision requests their exact versions, without downloading, extracting, or copying distributions into Participant storage.
Go's activated `GOROOT` and the repository PATH select these installations.
Pi continues to use its separately qualified absolute `/usr/local/bin/node`; do not overwrite or repoint it.

Each tool falls back independently to ordinary mise installation when the working revision requests a version absent from the image.
The writable `/home/omnigrex/.local/share/mise` directory is reset every Turn, including old fallback installations.
Returning to matching pins restores image reuse; this does not change module, build, or npm cache retention.
An older image may run a newer working revision through fallback and is not rejected by a runtime image/pin equality check.

When changing the root `mise.toml` pins, update the Dockerfile's exact, digest-pinned target-platform distribution stages and their shared installation destinations together.
The workflow contract test rejects pin-only bumps with an actionable image-update diagnostic.
`scripts/test-development-image-cache.sh` passes the testing checkout's expected pins into the disposable image tests, so an older image cannot qualify itself using only its own manifest.
Those tests run with networking disabled, empty writable installation state, and a read-only root, exercise two resets and actual executable versions/paths, and use a loopback-only synthetic distribution mirror for one-tool and both-tool mismatches.
The fixture mirror's verification exception is local test configuration, never a production download setting.
Browser and repository qualification activate the repository tools; they must not inject a replacement Go distribution or substitute Pi's runtime Node.

The selected bootstrap emits bounded JSON stderr records with `msg=repository tool active`, fixed `tool=go|node`, validated `version`, and `source=image|turn_install|unknown`.
It preserves `repository environment ready` and emits elapsed preparation timings separately from total backend/environment startup; see [startup duration definitions](../operators/observability.md#turn-startup-durations).
Source records describe activated executables, not merely files present in the image.
A development-image rebuild cannot add diagnostics to an older selected bootstrap.
Use the explicitly selected, qualified Pi bundle containing the diagnostics prerequisite; do not copy checkout executables over qualified resources.

For performance evidence, report exact development and golden identities, working pins, resource limits, run count, concurrency, and first versus later Turns.
Keep bootstrap-start-to-readiness, narrower mise-install time, total environment startup, image growth, and root-disk preparation/copy costs distinct.
Do not treat Docker timings as comparable four-CPU Microsandbox measurements, subtract estimated disk-copy costs as measured savings, or put timing thresholds in functional tests.
The existing exact-digest Microsandbox smoke retains source/timing evidence across its two fresh VMs with shared Participant caches.
See the [toolchain decision](../decisions/2027-01-02-image-local-repository-toolchains.md).

## Chromium system libraries

`deb-packages.sha256` pins the library packages and dependencies absent from the golden base; libraries already in that base are pinned by its image digest.
The build verifies every downloaded package checksum and installs the closure with networking disabled.
The browser qualification target installs the UI's exact npm lockfile and Playwright's matching headless shell as UID/GID 10001, without `install-deps`.
It then launches Chromium, clicks a button, and captures a screenshot with networking disabled.
A browser that cannot start or render fails `test-development-image-browser` and the required CI development qualification.
The fixture does not add libraries to the tested image, and its npm packages and browser download are not part of the published image.

When upgrading Playwright, run `mise run test-development-image-browser` against the newly built development image.
If Chromium reports a missing library, update `deb-packages.sha256` with the Bookworm/amd64 package's exact URL path and SHA-256 from Debian's package metadata, including dependencies not provided by the pinned base, then rebuild and repeat qualification.
Do not fix qualification by adding `install-deps` or a library-path override: agents must run `mise run test-ui-browser` without installing system packages.

## Module source and scratch behavior

Module archives/metadata live at `/opt/omnigrex/go-proxy`, outside attached workspace/state/tool data.
The image includes project dependencies and those downloaded while installing Go tools pinned in mise.
Working-revision `scripts/development-environment.sh` prepends the file proxy only when present, retaining an existing upstream proxy or standard public/direct fallback.
It is idempotent and leaves ordinary machines unchanged when the directory is absent.
Go fills writable Participant module caches on demand, without a bootstrap-copy mechanism.
Keep `GOPATH` and `GOCACHE` approved in [operator policy](../operators/agent-policy.md#approve-tool-path-variables) and retain `.omnigrex/turn-configuration.yaml`.

New versions fall back upstream and cache for later Turns; working-revision module files remain authoritative.
The offline cache-coverage test qualifies newly built cache-image publication, not whether an existing image may run a later working revision.
Adding a dependency does not mandate environment adoption; normal fallback and checksum verification must remain enabled.
Checksum verification remains enabled and can require network access for missing records.
The image-local module source is separate from the shared Go distribution; it does not persist writable startup installation data, compiled artifacts, or modules downloaded in separate Docker builds.
See [decision 0026](../decisions/0026-use-an-image-local-go-module-source.md).

In this development image, working-revision `scripts/development-environment.sh` also defaults `NPM_CONFIG_CACHE` to `/home/omnigrex/.local/share/omnigrex-tool-data/assignment/npm-cache` when it is unset or empty.
This disk-backed cache is Participant-local, reusable across Agent Turns, and created lazily by npm; Participant storage collection removes it.
Nonempty explicit overrides are preserved, and activation does not change `HOME`, `TMPDIR`, or npm settings outside the development image.
The default keeps npm's cache out of the Runtime Profile's 64 MiB `/tmp`, even when `HOME=/tmp`; it needs neither an image rebuild nor an orchestrator release.

`scripts/go-test.sh` selects native guest `/var/tmp` for Go test/compiler scratch in this image.
Shared tool-data mounts virtualize permission changes and cannot faithfully test restrictive modes, while Runtime Profile `/tmp` is only 64 MiB.
The override is command-local and preserves persistent caches and parent allocated paths.
Go cleans its private temporary directories, and environment removal discards abnormal leftovers.
This qualifies native scratch, not permission fidelity of retained mounts; see [decision 0027](../decisions/0027-use-native-scratch-for-development-go-tests.md).

## Qualify an exact published digest

CI publishes `ghcr.io/jozala/omnigrex/development:sha-<commit>` and records the exact digest/golden base.
The `development-smoke-microsandbox` job starts the image in two fresh microVMs that share Participant caches and a Pi Session, and it uses the native orchestrator image of the same publication.
It checks what only this environment can show:

- Go and Node execute the checkout pins from read-only shared image installations on both Turns, with bootstrap image-source diagnostics and no writable distribution copy.
- Go modules resolve from the image alone, and then from the Participant's cache alone.
- The UI install has a valid dependency tree and the lockfile's Linux/x64 Biome package executes, with npm's default cache on Participant tool storage rather than `/tmp`.
- Chromium launches, runs page JavaScript, and renders as the non-root agent using the published image's system libraries.
- Nested Compose networking, volumes, and cleanup work.
- A step of a nested image build reaches the network, and a container with a memory limit starts after that build.
- A few race-enabled tests pass that need file modes on the native guest disk, PostgreSQL, or several containers at once within the PID budget.
- The Pi Session continues in the second microVM, nested background containers end with it, and Pi initializes against the diagnostic MCP server.

It does not run the repository's own suites, which other CI jobs run; see [decision 0120](../decisions/0120-check-only-the-environment-in-the-development-smoke.md).
The job runs beside the tests of the same commit, so it uploads the digest-pinned environment only as `development-environment-unqualified-RUN-ATTEMPT`.
After product release readiness also succeeds, the `release-candidate` job uploads the same file as the `development-environment` artifact for repository promotion.
It also uses the file in its qualified deployment guidance summary and `deployment-guidance-RUN-ATTEMPT` Markdown artifact.
The development YAML is specific to the Omnigrex repository and independently adopted, not an automatic update for every managed repository or part of the product release payload.

To repeat qualification on a Linux/amd64 Docker host with KVM:

```sh
OMNIGREX_DEVELOPMENT_IMAGE=ghcr.io/jozala/omnigrex/development@sha256:<qualified-digest> \
OMNIGREX_MICROSANDBOX_KVM_GID=<host-kvm-group> \
mise run test-development-image-microsandbox
```

Set `OMNIGREX_MICROSANDBOX_RUNTIME_IMAGE` to the exact digest of a published native orchestrator to qualify the image with it; otherwise the task builds one from the checkout.

The fixture allocates a 4 GiB VM, 40 GiB root disk, and 6 GiB wrapper with fixture-only diagnostic credentials.
It does not provide nested KVM; native Microsandbox qualification remains a separate CI-host gate.

## Promote to the repository

Publish and qualify before promoting the artifact to `.omnigrex/environment.yaml` on the default branch.
The checked-in `.omnigrex/environment.yaml.example` has no usable digest and is never loaded as configuration.
Ask the operator to provision the exact image, retain readable registry artifacts for flat materialization, and run repository doctor before work.
Later promotions update the digest explicitly; retained Participants keep their original images/caches.
The environment document does not size VM memory or disk: set those deployment limits for the actual build/test workload.
