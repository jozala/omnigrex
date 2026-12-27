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
- Docker or Linux/KVM Microsandbox execution, with a Docker Compose control plane and a PostgreSQL ledger built from one clean schema baseline.

Omnigrex is in active early development toward its first dogfooding iteration.
The current runtime is Pi, and only trusted repositories are supported.
Docker provides container isolation; Microsandbox adds hardware isolation and supports guest Docker, Compose, and Testcontainers.
The [operator requirements](docs/operators/requirements.md) explain credentials, host authority, supported platforms, and the fresh-installation baseline.

The broader [project vision](project-concept.md) includes capabilities beyond this implementation, such as additional agent Roles and adaptive Workflows.
It is not a list of shipped features.

## Get started

| What you want to do | Start here |
| --- | --- |
| Ask agents to work on an already configured repository | [Your first Work Item](docs/users/first-work-item.md) |
| Connect your project and configure its agents | [Repository-owner guide](docs/repository-owners/README.md) |
| Deploy and maintain an Omnigrex installation | [Operator guide](docs/operators/README.md) |
| Build, test, or contribute to Omnigrex | [Contributing](CONTRIBUTING.md) |

If you are self-hosting for your own project, first deploy an installation, then connect the repository, then create your first Work Item.
The UI is part of the installation; an operator [turns it on](docs/operators/omnigrex-ui.md) behind a proxy that signs people in, or for one person without a proxy.

## Documentation

The [documentation hub](docs/README.md) provides audience-specific reading paths and reference material.

- [Users](docs/users/README.md): create work, follow it, answer agents, and handle human handoffs.
- [Repository owners](docs/repository-owners/README.md): connect repositories and configure Agent Profiles, skills, and environments.
- [Operators](docs/operators/README.md): install, monitor, back up, restore, and upgrade.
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
