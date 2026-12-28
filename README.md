# Omnigrex

**A self-hosted platform on which software-development agents deliver changes, and people decide.**

Describe a piece of work, and a Developer agent writes the change, your checks run, and a separate Reviewer agent evaluates it.
You follow the work in the Omnigrex UI, answer the agents when they ask, and decide what is merged.
That is one Workflow of many: **you define the steps, the agents, and the points where people decide**, in files in your repository.

This is the supplied Workflow that starts with a plan:

```mermaid
flowchart LR
  idea["Your Work Item"] --> planner["Planner: a plan"]
  planner -->|you approve| developer["Developer: Pull Request"]
  developer --> checks["Your checks"]
  checks -->|failed| developer
  checks -->|passed| reviewer["Reviewer"]
  reviewer -->|requests changes| developer
  reviewer -->|approves| merge["You merge"]
```

When the agents cannot go on, the work waits for you instead of being retried forever.

## What you get

- **One place to work with agents.**
  The [Omnigrex UI](docs/users/omnigrex-ui.md) has a Home page with the Work Items that need you and those that run, the whole conversation with the agents, and the estimated cost.
  If you prefer GitHub, you can [work through Issues](docs/users/first-work-item.md#the-same-way-through-a-github-issue), with labels and `/omnigrex` commands.
- **GitHub stays the home of your code**, with its Pull Requests, checks, and branch protection.
- **Your process, not ours.**
  [Workflows](#configure-your-workflows), agents, and their models are files in your repository, which you review and change like code.
- **Agents with limits.**
  Each agent has a Role that decides [what it can change](docs/reference/agent-tools.md), and the Reviewer has a GitHub App of its own, so no agent approves its own change.
- **Your infrastructure.**
  Omnigrex runs on your host with Docker Compose, and starts each agent in a container or, with [Microsandbox](docs/operators/backends.md), in a virtual machine.

## Configure your Workflows

A Workflow is a YAML file in `.omnigrex/workflows/`.
It lists Stages: what starts each one, which agent works in it, and what may come out of it.
An outcome can emit an event, and the event starts the next Stage.

This complete Workflow adds a security review with an agent of your own:

```yaml
version: 1

stages:
  implement:
    profile: developer               # an agent from .omnigrex/team/
    instructions: Implement the Work Item, or correct what the event reports.
    inputs: [work_item, {change_proposal: {optional: true}}, {event: {optional: true}}]
    max_activations_per_attempt: 4   # then a person takes over
    triggers:
      - omnigrex_event: workflow.started
      - omnigrex_event: rework.needed
    outcomes:
      published: {kind: change_proposal_published, actions: [{omnigrex_event: proposal.published}]}
      blocked: {kind: blocked}

  checks:
    kind: github_checks              # waits for your CI, without an agent
    checks: required
    deadline: 1h
    triggers: [{omnigrex_event: proposal.published}]
    outcomes:
      passed: {actions: [{omnigrex_event: checks.passed}]}
      failed: {actions: [{omnigrex_event: rework.needed}]}

  security_review:
    profile: security-reviewer
    instructions: Review the Change Proposal for security problems only.
    inputs: [work_item, change_proposal]
    max_activations_per_attempt: 4
    triggers: [{omnigrex_event: checks.passed}]
    outcomes:
      approved: {kind: review_approved, ends_attempt: true}
      rejected: {kind: review_changes_requested, actions: [{omnigrex_event: rework.needed}]}
      blocked: {kind: blocked}
```

| You decide | How |
| --- | --- |
| Which steps there are, and their order | Stages, connected by events, with loops and a limit for each |
| Who works in a step | An [Agent Profile](docs/repository-owners/configure-agents.md): a Markdown file with the Role, model, step limit, and instructions |
| Where people decide | [Actions](docs/reference/workflow-triggers.md) of your own, which are buttons in the UI and commands on an Issue |
| What happens without an agent | Stages that wait for [checks](docs/reference/ci-gate.md), [merge](docs/reference/merge-stage.md), or [publish a plan](docs/reference/publish-stage.md) |
| What agents know and work with | [Skills](docs/repository-owners/repository-skills.md) and the [development environment](docs/repository-owners/development-environments.md) |

[Write or change a Workflow](docs/repository-owners/write-a-workflow.md) explains it step by step, and the [reference](docs/reference/workflow-definition-members.md) lists every member.

### Start from a template

| Your work | Template |
| --- | --- |
| A clear task | [Development](docs/repository-owners/development-workflow.md): implement, check, and review |
| A task that needs a plan first | [Planned development](docs/repository-owners/planning-workflow.md): a Planner works out a plan with you, and you decide when to implement it |
| A plan for later | [Planning](docs/repository-owners/new-issue-planning.md): the plan becomes a Work Item of its own |
| A larger goal | [Milestone](docs/repository-owners/deliver-a-milestone.md): a Planner designs it with you, and a Dispatcher delivers it in slices |

In these, you merge the result yourself, except for the slices of a milestone, which merge after their checks and two agent reviews.
[Choose a Workflow](docs/repository-owners/choose-a-workflow.md) compares them.

## Status

Omnigrex is in early development, before its first stable release.
Use it only with repositories that you trust, because agents run their code; the [trust model](docs/operators/requirements.md#trust-and-credentials) explains what they can reach.
The [project vision](project-concept.md) says where Omnigrex is going, including what does not exist yet.

## Install

You need a Linux host on amd64 with Docker, a public host name for the webhook of GitHub, and an API key of a model provider or a ChatGPT subscription.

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

| You want to | Start here |
| --- | --- |
| Give work to agents, and answer them | [Your first Work Item](docs/users/first-work-item.md), then the [user guide](docs/users/README.md) |
| Connect a repository, and choose its Workflows and agents | [Repository-owner guide](docs/repository-owners/README.md) |
| Install, monitor, back up, and update Omnigrex | [Operator guide](docs/operators/README.md) |
| Look up a setting, a command, or a member of a Workflow | [Reference](docs/reference/README.md) |
| Change Omnigrex itself | [Contributor guide](docs/contributors/README.md) |

The [documentation hub](docs/README.md) explains how these fit together, and [omnigrex.com](https://omnigrex.com) has the same guides with a search.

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
