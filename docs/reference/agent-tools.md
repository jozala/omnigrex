# Tools of the agents

[Reference](README.md) · [Configure Agent Profiles](../repository-owners/configure-agents.md)

Agents reach GitHub and Omnigrex only through the tools below, which the orchestrator offers over MCP.
The Role of the Agent Profile decides which of them an agent has, and nothing in a Profile or a Workflow changes that.
No agent gets GitHub credentials: Omnigrex checks each call against the Work Item of the Turn, and does it itself.

The local tools, such as `read`, `edit`, and `bash`, are the [permissions of the Agent Profile](repository-configuration.md#agent-profiles) instead.

## Read

| Tool | What the agent gets | Developer | Reviewer | Planner | Dispatcher |
| --- | --- | --- | --- | --- | --- |
| `get_work_item` | The Work Item with its title and description | Yes | Yes | Yes | Yes |
| `list_conversation` | Its [conversation](work-item-conversation.md) | Yes | Yes | Yes | Yes |
| `get_plan` | Its plan revisions and [Pinned plans](started-work-items.md#pinned-plans-and-get_plan) | Yes | Yes | Yes | Yes |
| `get_pull_request` | The pull request of the Work Item | Yes | Yes | Yes | No |
| `list_reviews`, `list_review_threads` | Its Reviews and review threads | Yes | Yes | Yes | No |
| `get_check_runs`, `get_check_run_diagnostics` | Its required and observed checks, and the output of one | Yes | Yes | Yes | No |
| `list_ci_runs`, `get_ci_run`, `get_ci_job_logs`, `search_ci_job_logs` | GitHub Actions runs, jobs, and logs | Yes | Yes | Yes | No |
| `list_work_items` | The state of the Work Items that [this one started](started-work-items.md#reading-started-work-items) | No | No | No | Yes |

## Write

| Tool | What it does | Developer | Reviewer | Planner | Dispatcher |
| --- | --- | --- | --- | --- | --- |
| `complete_stage` | Declares the [outcome](workflow-outcomes-and-actions.md) that ends the Stage | Yes | Yes | Yes | Yes |
| `post_message` | Writes into the conversation of the Work Item | Yes | Yes | Yes | Yes |
| `refresh_default_branch` | Brings the latest default branch into the workspace, beside the checkout | Yes | Yes | Yes | No |
| `publish_changes` | Pushes the commits of the workspace to the branch of the Work Item | Yes | No | No | No |
| `open_pr` | Opens that branch as a pull request | Yes | No | No | No |
| `comment_on_pull_request` | Comments on the pull request | Yes | Yes | No | No |
| `submit_review` | Approves the pull request or requests changes, with the Reviewer App | No | Yes | No | No |
| `create_work_item` | Creates a Work Item and [starts a Workflow on it](started-work-items.md) | No | No | No | Yes |

No agent has a tool that merges, closes a Work Item, resumes one, or answers for a person.
Merges are the work of a [merge Stage](merge-stage.md) or a person.

## Questions and human input

Every Role has these four tools, with which an agent asks people and works through what they say:

| Tool | What it does |
| --- | --- |
| `request_clarification` | Asks people a round of [questions](../users/clarification.md) |
| `get_collaboration_record` | Reads [answers, instructions, and amendments](commands.md#agent-collaboration-history) in full |
| `assess_human_input` | Records what each of them changes for the work, which the agent has to do before it ends its Stage |
| `resolve_clarification` | Records how the agent understood the answers |

A Planner may edit files in its workspace, but nothing of that is kept: a Planner, a Reviewer, and a Dispatcher start from a fresh checkout.
