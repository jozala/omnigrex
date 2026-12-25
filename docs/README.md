# Omnigrex documentation

Choose a guide by the responsibility you have right now.
The same person may use several guides.
These audiences are distinct from the Developer, Reviewer, Planner, and Dispatcher agent [Roles](../CONTEXT.md#agents).

| Audience | You are here to… | First outcome |
| --- | --- | --- |
| [User](users/README.md) | Assign work and review results in GitHub | [Complete your first Work Item](users/first-work-item.md) |
| [Repository owner](repository-owners/README.md) | Connect a project and configure its agents | [Prepare a repository](repository-owners/connect-a-repository.md) |
| [Operator](operators/README.md) | Deploy and maintain an installation | [Install Omnigrex](operators/installation.md) |
| [Contributor](contributors/README.md) | Develop Omnigrex itself | [Set up development](contributors/development.md) |

## How the responsibilities fit together

An operator provides an installation, GitHub App identities, provider credentials, execution capacity, and operational maintenance.
A repository owner grants repository access, publishes Agent Profiles and any required skills or environment configuration, and coordinates preflight with the operator.
A user creates Work Items and supervises their Change Proposals in GitHub.
A contributor changes the Omnigrex application and qualifies its behavior.

For a new self-hosted setup, follow **operator installation -> repository onboarding -> first Work Item**.
No shell access to the installation is required for everyday GitHub use.

## Current status

Omnigrex runs the Workflows that a repository defines.
The legacy code-defined Workflow and its coordinator have been removed, and a guide that is marked as describing the legacy Workflow records removed behavior.

- **Work Items.** Omnigrex owns each [Work Item](../CONTEXT.md#work), with its title, description, and [conversation](reference/repository-configuration.md#the-conversation-of-a-work-item), and agents read these and not the Issue on GitHub.
  A Work Item may have one Linked Issue, which [mirrors it](reference/repository-configuration.md#mirroring-to-the-linked-issue); one without it runs all the same, and labels and Issue comments are skipped.
- **Where people act.** People act through GitHub, and in [the UI of Omnigrex's own](reference/deployment-configuration.md#the-ui-listener), which shows Work Items, has an inbox of those that need a person, and lets people [create and start them, move them forward, and answer agents](reference/repository-configuration.md#acting-in-omnigrex-itself), also without an Issue.
- **How work starts.** A person starts a Workflow [in Omnigrex itself](reference/repository-configuration.md#acting-in-omnigrex-itself), or one with repository write permission adds the label `omnigrex:workflow:<name>` of a [Workflow Definition](reference/repository-configuration.md#workflow-definition-files) on the default branch to an Issue, or a Dispatcher Stage starts a [Started Work Item](reference/repository-configuration.md#started-work-items).
- **What a Workflow does.** Its Stages run agents, wait for [checks](reference/repository-configuration.md#ci-gate-github_checks-stages), [merge](reference/repository-configuration.md#merge-stage-github_merge-stages), or [publish a plan](reference/repository-configuration.md#publish-stage-repository_publish-stages), one at a time per Work Item, and [events and human triggers](reference/repository-configuration.md#workflow-triggers) lead from one to the next.
  When no Stage can go on, the Work Item moves to [Human Handoff](users/human-handoffs.md), and `omnigrex:run` resumes it.
- **How it ends.** Omnigrex closes the Work Item and its Issue [after its Change Proposal was merged](users/workflow-and-labels.md#after-a-merge), unless the Definition sets `close_on_merge: false`, and closing the Issue ends the Work Item too.
- **Workflows to copy.** [Development](repository-owners/development-workflow.md), [planned development](repository-owners/planning-workflow.md), [new-Issue planning](repository-owners/new-issue-planning.md), and [milestones with their slices](repository-owners/deliver-a-milestone.md).
  The user guides follow the development Workflow, and the [planning guide](users/planning.md) the two planning templates; [Commands and labels](users/commands.md) lists every `/omnigrex` command and Omnigrex label.
- **Upgrades.** Startup refuses a database of an earlier schema baseline, and there is no migration path from one; follow [Installations that need a fresh database](operators/upgrades.md#installations-that-need-a-fresh-database).

## Look up a contract

- [Repository configuration](reference/repository-configuration.md): file locations, fields, authority, and lifecycle.
- [Deployment configuration](reference/deployment-configuration.md): settings, defaults, and configuration layers.
- [Commands](reference/commands.md): operational commands, arguments, and exit behavior.
- [Domain language](../CONTEXT.md): the terminology used throughout the project.

## Understand the design and its history

Current task guides describe supported behavior.
Plans, accepted decisions, and test evidence explain intent or a particular revision; they do not independently prove that a release is deployed or qualified.

- [Architecture overview](contributors/architecture.md).
- [Decision log](decisions/README.md), including the index of existing ADRs.
- [Plans and specifications](plans/README.md).
- [Experiments](experiments/README.md).
- [Live dogfooding evidence](dogfooding.md).
- [Project vision](../project-concept.md), including future capabilities.

## Maintain the documentation

Give each procedure one authoritative home and link to it from other audiences.
Use focused task pages with prerequisites, steps, and a recognizable success condition.
Keep current instructions separate from historical evidence and identify planned behavior explicitly.
See [contributor documentation guidance](../CONTRIBUTING.md#documentation) for verification and writing conventions.

[Back to the project](../README.md)
