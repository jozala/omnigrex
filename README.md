# Omnigrex

**A self-hosted platform on which software-development agents deliver changes, and people decide.**

Describe a piece of work, and a Developer agent writes the change, your checks run, and a separate Reviewer agent evaluates it.
You follow the work in the Omnigrex UI, answer the agents when they ask, and merge the Pull Request on GitHub.

```text
Work Item -> Developer -> Pull Request -> checks -> Reviewer -> you merge
                 ^                                      |
                 +--------- requested changes ----------+
```

Omnigrex owns the Work Item with its conversation, and manages the Workflow, agent permissions, persistent Agent Sessions, retries, and human handoffs.
GitHub is the Code Host, with the repositories, Pull Requests, and checks.
A GitHub Issue is an option: a Work Item can have one, and people who prefer Issues can work through them.

## What works today

- **The [Omnigrex UI](docs/users/omnigrex-ui.md)** has an overview of all Work Items, an inbox of those that need a person, a page for each Work Item with everything that people and agents said, and the usage and estimated cost.
  It updates by itself, and works on a phone.
- **[Work through GitHub](docs/users/first-work-item.md#the-same-way-through-a-github-issue)** with labels and `/omnigrex` commands on an Issue, beside the UI or instead of it.
- **Workflows of your own**: each repository commits its [Workflow Definitions](docs/reference/repository-configuration.md#workflow-definition-files), and can start from these:
  - [Development](docs/repository-owners/development-workflow.md): implementation, checks with repairs, and a review with fixes.
  - [Planned development](docs/repository-owners/planning-workflow.md): a Planner first writes a plan, and a person decides when to implement it.
  - [New-Issue planning](docs/repository-owners/new-issue-planning.md): the plan becomes a Work Item of its own.
  - [Milestone delivery](docs/repository-owners/deliver-a-milestone.md): a Planner designs a milestone with you, and a Dispatcher delivers it in slices, which are tested, reviewed, and merged on their own.

See the [current status](docs/README.md#current-status) for details.

The platform underneath:

- A durable execution platform that runs authorized Agent Turns in persistent Agent Sessions across disposable execution environments.
- A generic MCP gateway with explicit grants, reusable GitHub and clarification capabilities, and `complete_stage`.
- Repository-owned Agent Profiles, model selection, skills, and development environments.
- Separate GitHub Apps for development and independent reviews.
- Docker or Linux/KVM Microsandbox execution, with a Docker Compose control plane and a PostgreSQL ledger.

Omnigrex is in active early development, before its first stable release.
The agents run on Pi, and only trusted repositories are supported.
Docker provides container isolation; Microsandbox adds hardware isolation and supports guest Docker, Compose, and Testcontainers.
The [operator requirements](docs/operators/requirements.md) explain credentials, host authority, and supported platforms.

The broader [project vision](project-concept.md) includes capabilities beyond this implementation, such as additional agent Roles and adaptive Workflows.
It is not a list of shipped features.

## Get started

| What you want to do | Start here |
| --- | --- |
| Ask agents to work on an already configured repository | [Your first Work Item](docs/users/first-work-item.md) |
| Connect your project and configure its agents | [Repository-owner guide](docs/repository-owners/README.md) |
| Deploy and maintain an Omnigrex installation | [Operator guide](docs/operators/README.md) |
| Build, test, or contribute to Omnigrex | [Contributing](CONTRIBUTING.md) |

## Install

You need a Linux host on amd64 with Docker, a public host name for the webhook of GitHub, and an API key of a model provider or a ChatGPT subscription.
Agents run code from your repositories, so read the [trust model](docs/operators/requirements.md#trust-and-credentials) first.

1. Download a [release](https://github.com/jozala/omnigrex/releases), with its version in place of `X.Y.Z`, and run the setup script:

   ```sh
   VERSION=X.Y.Z
   mkdir omnigrex && cd omnigrex
   curl -fSL "https://github.com/jozala/omnigrex/releases/download/v${VERSION}/payload.tar.gz" | tar -xz
   cd deploy
   sh setup.sh
   ```

2. Open the two links that the script prints, and create the GitHub Apps with them.
   Save their private keys in `secrets/`, and install both Apps on your repository.
3. With an API key, write it to [`secrets/provider-credentials.json`](docs/operators/installation.md#4-give-agents-access-to-models).
4. Forward `https://YOUR_HOST/webhooks/github` to `127.0.0.1:8080`, for example [with Caddy](docs/operators/installation.md#5-route-https-to-omnigrex).
5. Run `sh setup.sh` again.
   It asks for the IDs of the Apps, says what is still missing, and then prints the command that starts Omnigrex:

   ```sh
   docker compose up -d --no-build --wait
   ```

6. [Connect your repository](docs/repository-owners/connect-a-repository.md), and check everything together:

   ```sh
   docker compose exec orchestrator /usr/local/bin/omnigrex doctor --repository OWNER/REPOSITORY
   ```

Then [turn the UI on](docs/operators/omnigrex-ui.md) and create [your first Work Item](docs/users/first-work-item.md).
The [installation guide](docs/operators/installation.md) explains each step, the ChatGPT sign-in, and the Microsandbox backend.

## Documentation

The [documentation hub](docs/README.md) provides audience-specific reading paths and reference material.

- [Users](docs/users/README.md): create work, follow it, answer agents, and handle human handoffs.
- [Repository owners](docs/repository-owners/README.md): connect repositories and configure Agent Profiles, skills, and environments.
- [Operators](docs/operators/README.md): install, monitor, back up, restore, and update.
- [Contributors](docs/contributors/README.md): development, architecture, testing, and runtime qualification.
- [Reference](docs/reference/README.md): repository configuration, deployment settings, and commands.

## Contributing

Omnigrex is written in Go, and its UI in TypeScript.
Install the pinned toolchains and run the local gate with [mise](https://mise.jdx.dev/):

```sh
mise install
mise run check
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for prerequisites, focused test commands, and contribution guidance.

## Help and feedback

Report reproducible problems and propose improvements through [GitHub Issues](https://github.com/jozala/omnigrex/issues).
For an installation-specific failure, begin with the appropriate [repository troubleshooting](docs/repository-owners/troubleshooting.md) or [operator troubleshooting](docs/operators/troubleshooting.md) guide.
Include the revision, relevant configuration names, and sanitized diagnostics; keep credentials and private repository content out of public reports.

## License

Omnigrex is available under the [MIT License](LICENSE).
Attribution and licenses for copied or adapted third-party material are recorded in [Third-party notices](THIRD_PARTY_NOTICES.md).
