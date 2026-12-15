# Configure a repository for Omnigrex

You own the project's Agent Profiles, skills, development environment, and repository access.
An [operator](../operators/README.md) provides the running installation, GitHub App identities, credentials, and execution capacity.
You may perform both responsibilities yourself.

## First setup

1. [Connect a repository](connect-a-repository.md).
2. [Configure its agents](configure-agents.md).
3. [Adopt the development Workflow](development-workflow.md), the template that reproduces the legacy Workflow.
4. Coordinate operator preflight, then follow [Your first Work Item](../users/first-work-item.md).

## Customize the project

- [Repository skills](repository-skills.md): engineering procedures loaded from the working checkout.
- [Development environments](development-environments.md): prebuilt images, required capabilities, and tool installation.
- [Tool paths and caches](tool-paths-and-caches.md): disk-backed scratch and reusable caches.
- [CI gate](../reference/repository-configuration.md#ci-gate-github_checks-stages): a `github_checks` Stage that waits for the Change Proposal's checks before review.
- [Repository configuration reference](../reference/repository-configuration.md): supported files, schemas, and provenance.
- [Troubleshooting](troubleshooting.md): configuration and onboarding failures.

Several Profiles may share a Role, and each agent Stage names the one it runs.
Creating another Profile does not add a new Role.

[Documentation hub](../README.md)

## Planning and implementation consent

[Adopt the planned-development Workflow](planning-workflow.md) to let a Planner write a plan into the Issue description before a human authorizes the implementation with `/omnigrex implement`.
