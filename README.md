# Omnigrex

**A self-hosted platform for coordinating software-development agents through GitHub.**

Turn a GitHub Issue into a Change Proposal produced by a Developer agent and evaluated by a separate Reviewer agent.
Omnigrex owns the Work Item with its conversation and manages the Workflow, agent permissions, persistent Agent Sessions, retries, and human handoffs, while you go on working with Issues and Pull Requests in GitHub.

```text
GitHub Issue -> Developer -> Pull Request -> Reviewer -> Human review
                   ^                           |
                   +---- requested changes ----+
```

## What works today

Each repository defines its Workflows.
It commits a Workflow Definition `.omnigrex/workflows/<name>.yaml`, and adding the label `omnigrex:workflow:<name>` to an Issue starts it on a Work Item, which the Issue then mirrors.
The [development Workflow](docs/repository-owners/development-workflow.md) reproduces the legacy behavior: a Developer opens a Pull Request, a CI gate waits for its checks with a repair loop, a Reviewer approves it or requests changes, agents can ask questions, and a stuck Work Item moves to Human Handoff until `omnigrex:run` resumes it.
The [planned-development Workflow](docs/repository-owners/planning-workflow.md) adds a Planner whose plan replaces the description, and a human starts the implementation with `/omnigrex implement` or asks for a new plan with `/omnigrex replan`.
[New-Issue planning](docs/repository-owners/new-issue-planning.md) publishes the plan as a new Work Item instead, on which a human then starts the development Workflow.
[Milestone delivery](docs/repository-owners/deliver-a-milestone.md) lets a Planner design a milestone with a human, who approves it with `/omnigrex dispatch`; a Dispatcher then starts its slices, each slice plans, writes acceptance tests, implements, passes CI and two reviews, and merges on its own, and the Planner accepts the delivery against the approved design.
[Commands and labels](docs/users/commands.md) lists every `/omnigrex` command and Omnigrex label.
Moving from a legacy installation is a [fresh installation](docs/operators/omnigrex-2-cutover.md).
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
There is no separate end-user application to install: GitHub is the everyday interface.

Work starts when a person starts a Workflow in the [Omnigrex UI](docs/reference/repository-configuration.md#acting-in-omnigrex-itself), or one with repository write permission adds its binding label to an Issue, or when a Dispatcher Stage of another Work Item starts it; `omnigrex:run` resumes a Work Item in Human Handoff or restarts a dormant one.

## Documentation

The [documentation hub](docs/README.md) provides audience-specific reading paths and reference material.

- [Users](docs/users/README.md): start work, plan it, follow reviews, and handle human handoffs.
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
