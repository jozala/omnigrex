# Contributing to Omnigrex

Start with a [GitHub Issue](https://github.com/jozala/omnigrex/issues) describing the problem, desired behavior, and how to verify it.
Keep changes focused on that outcome and explain the reason for the change in the Pull Request.

## Set up

Clone the repository, install [mise](https://mise.jdx.dev/), and install Docker Engine with Compose 2.33.1 or newer, or a Docker Desktop that has it.
Docker is needed for the Compose configuration check and integration tests; the normal local gate does not start a deployment.

```sh
mise install
mise run check
```

The gate checks Go formatting, static analysis, package reachability and test-support isolation, race-enabled unit tests, the UI, Compose configuration, and local documentation links.
Function-level dead-code analysis runs in CI; use `mise run deadcode` to run it locally, compiling the pinned tool on demand.
See [development](docs/contributors/development.md) for source-built images and local stacks, and [testing](docs/contributors/testing.md) for focused and backend-specific gates.

## Understand the project

- Read [AGENTS.md](AGENTS.md) for repository working conventions.
- Use [CONTEXT.md](CONTEXT.md) terminology.
- Start with the [architecture overview](docs/contributors/architecture.md), then read applicable [decisions](docs/decisions/README.md).
- Put implementation plans in `docs/plans/` and consequential choices in the decision log.
- Keep the accepted `docs/plans/first-iteration.md` specification intact.

Write behavior-focused tests for implementation changes and run the narrowest applicable tests plus `mise run check`.
Run Docker-backed integration tests when their behavior is affected.
For agents run by Omnigrex, the [Omnigrex verification exception](AGENTS.md#omnigrex-run-versus-external-agents) replaces these full local runs with focused tests, format, and lint, then publication and the `published` Stage outcome without waiting for CI.
Full suites run in CI; passing CI evidence for the published commit satisfies acceptance criteria requiring those checks to pass.
External agents and other contributors keep the normal local gate above.
The [testing guide](docs/contributors/testing.md) explains fixtures, backend requirements, and opt-in live tests.

## Documentation

Document current supported behavior in the relevant audience guide or reference page.
Link to authoritative operator procedures instead of copying secret, deployment, or recovery commands.
Update navigation and incoming links when moving a page.
Describe only the current behavior, without earlier versions or what changed ([decision 0115](docs/decisions/0115-document-current-behavior-only.md)); an accepted decision is not evidence that delivery is complete.

Use descriptive task titles, explain prerequisites and success conditions, and introduce terminology before relying on it.
Put each full sentence on one physical line when writing or substantially editing long Markdown files.
Use plain hyphens rather than em dashes.

```sh
mise run docs-check
```

The documentation check validates repository-local Markdown links, heading anchors, and decision-record naming, status, and relationships without network access.
Operational shell examples also have focused executable checks; preserve those when moving procedures.

## Third-party material

When copying or adapting third-party code, prompts, or documentation, record the upstream source, pinned revision, affected local files, and modifications in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
Preserve the original copyright and license text under `third-party/<component>/LICENSE`, rather than adding legal metadata to agent-facing instructions.
Add the notice and license paths to the release packager's `licenseFiles` allowlist in `scripts/release/artifacts.go`.
The npm packages in the UI are the exception: [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) itself names them and has their license.
Both orchestrator images copy the `third-party/` directory and notices to `/usr/share/licenses/omnigrex/`.
Include the notices and referenced licenses alongside any separately distributed binaries or adapted files as well.

## Submit a change

Describe what changed, why, and the checks actually run.
Call out unavailable checks or remaining limitations explicitly.
Never include `.env`, private keys, provider credentials, private deployment metadata, compatibility artifacts, or backups in a commit or public report.

[Contributor guides](docs/contributors/README.md) · [Documentation hub](docs/README.md)
