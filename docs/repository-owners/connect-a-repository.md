# Connect a repository

[Repository-owner guide](README.md) · [Documentation hub](../README.md)

## Agree on the installation

Ask the operator for the Developer and Reviewer GitHub Apps to install, the supported providers/models, selected backend capabilities, and any image or cache requirements.
Only trusted repositories are supported, including their dependencies, instructions, and build scripts.
Repository code can read the provider key supplied to its execution environment.
Read the installation's [requirements and trust model](../operators/requirements.md) before granting access.

## Grant GitHub access

Install both Apps on the account or organization and grant both access to the repository.
If installation requires organization approval, arrange that approval with the account administrator.
When selected-repository access is used, add each new repository to both installations.

The operator creates and configures the App identities and private keys using the [GitHub App guide](../operators/github-apps.md).
You do not need to create a new pair of Apps for every repository on the same installation.
No personal access token belongs in the repository.

## Prepare the default branch

1. Add the [Agent Profiles](configure-agents.md) that your Workflow names under `.omnigrex/team/`.
2. Add a Workflow Definition under `.omnigrex/workflows/`, such as the [development Workflow](development-workflow.md).
3. Publish every [skill](repository-skills.md) required by those Profiles.
4. Ensure the working checkout declares its toolchain and verification commands, for example through `mise.toml`.
5. If needed, publish a digest-pinned [development environment](development-environments.md) and request operator provisioning.
6. If builds need disk-backed scratch or caches, agree on the operator allowlist and add [tool-path configuration](tool-paths-and-caches.md).

Agent Profiles and environment/path configuration come from the default-branch commit that an Attempt starts with, so a change counts from the next Attempt.
Skills and repository tool installation come from the actual working checkout, which may be the Change Proposal.
Keep required skills available on both paths.

## Confirm readiness

Ask the operator to run `doctor --repository OWNER/REPOSITORY` and verify a real Developer App webhook delivery.
All preflight checks must pass before starting work.
Doctor validates configuration and prerequisites but does not prove that the project's complete build or tests pass.

The repository appears in the UI under **New Work Item** as soon as the Developer App is installed there.
Work starts when a person starts a Workflow of the default branch [in the UI](../users/first-work-item.md), or one with repository write permission adds its binding label to an Issue, or when a Dispatcher Stage starts it as a [Started Work Item](../reference/repository-configuration.md#started-work-items); see the [current status](../README.md#current-status).

A Workflow can [wait for the required checks](../reference/repository-configuration.md#ci-gate-github_checks-stages) before a review or a merge.
Only GitHub branch protection keeps a person from merging without them, so configure it if checks must be mandatory.
A Workflow with a [merge Stage](../reference/repository-configuration.md#merge-stage-github_merge-stages), or a [publish Stage](../reference/repository-configuration.md#publish-stage-repository_publish-stages) with `merge`, merges with the Developer App, so on a default branch that requires approving reviews, give the Developer App the approvals bypass that [Deliver a milestone](deliver-a-milestone.md#merge-into-a-branch-that-requires-approving-reviews) sets up, or its merges hand off; doctor reports a missing bypass as a notice.

Setup is complete when access, default-branch configuration, preflight, and webhook delivery are ready.
Next: [Your first Work Item](../users/first-work-item.md).
