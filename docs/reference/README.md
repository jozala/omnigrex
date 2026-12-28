# Reference

[Documentation hub](../README.md)

Use the reference to look up a contract after choosing an [audience guide](../README.md).
Task instructions stay in the user, repository-owner, operator, and contributor guides.

## Repository files

| Page | What it covers |
| --- | --- |
| [Repository configuration](repository-configuration.md) | Every file that Omnigrex reads from a repository, Agent Profiles, the environment, and tool paths |
| [Tools of the agents](agent-tools.md) | Which MCP tools each Role has |
| [Agent step budgets](agent-step-budgets.md) | How many steps a Turn may take, and what happens at the limit |

## Workflows

| Page | What it covers |
| --- | --- |
| [Workflow Definitions](workflow-definitions.md) | The files, state indicators, and rules across members |
| [Members of a Workflow Definition](workflow-definition-members.md) | Every member, with its type, limits, and default |
| [Workflow triggers](workflow-triggers.md) | What starts a Stage, declared actions, the activation queue, and exhausted budgets |
| [Stage inputs](stage-inputs.md) | What an agent finds in its prompt |
| [Outcomes, actions, and published output](workflow-outcomes-and-actions.md) | How a Stage ends, and what Omnigrex does then |
| [CI gate](ci-gate.md) | Stages that wait for the checks of a Change Proposal or the default branch |
| [Merge Stage](merge-stage.md) | Stages that merge the Change Proposal, and closing after a merge |
| [Publish Stage](publish-stage.md) | Stages that write a plan into the repository |
| [Resume and reactivation](resume-and-reactivation.md) | How work goes on after a Human Handoff, a completion, or a closing |

## Work Items

| Page | What it covers |
| --- | --- |
| [The conversation of a Work Item](work-item-conversation.md) | What Omnigrex records, Reviews, and mirroring to the Linked Issue |
| [What the Omnigrex UI shows](omnigrex-ui.md) | The pages, Home and its inbox, costs, and live updates |
| [Acting in Omnigrex itself](acting-in-omnigrex.md) | What people can do in the UI, and when Omnigrex refuses it |
| [Started Work Items](started-work-items.md) | Work Items that a Dispatcher starts, their events, and Pinned plans |

## Running Omnigrex

| Page | What it covers |
| --- | --- |
| [Deployment configuration](deployment-configuration.md) | Settings of the installation and their defaults |
| [Commands](commands.md) | The operational command line and `/omnigrex` commands |
| [Log events](log-events.md) | What the coordinator logs about a Work Item, and how to find one in the log |
| [Application observability](../observability/application.md) | Traces, and the metrics of the queue, operations, and Work Items |
| [Agent Turn and storage metrics](agent-metrics.md) | Metrics of prompts, tools, step budgets, and storage |

## Terms

[Domain language](../../CONTEXT.md) explains the terms of the project.
How Omnigrex works inside is in the [contributor guide](../contributors/README.md).
