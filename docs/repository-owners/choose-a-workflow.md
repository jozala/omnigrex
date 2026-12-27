# Choose a Workflow

[Repository-owner guide](README.md) · [Documentation hub](../README.md)

Omnigrex ships five Workflow templates, which you copy into your repository and change as you like.
Start with `development`, unless you already know that you want a plan first.
You can add the others later, and several Workflows can stand side by side: a person chooses one for each Work Item.

| Your work | Template | Where people decide |
| --- | --- | --- |
| Clear tasks of any size that one pull request can hold | [`development`](development-workflow.md) | They merge the reviewed pull request |
| Tasks where you want to read and correct a plan before any code is written | [`planned-development`](planning-workflow.md) | They approve the plan with `implement`, and merge |
| Plans that somebody implements later, or as a Work Item of its own | [`planning`](new-issue-planning.md) | They start `development` on the new Work Item that holds the plan |
| Larger goals that need several pull requests | [`milestone` with `slice`](deliver-a-milestone.md) | They approve the design with `dispatch`, and answer questions |

In every one of them, agents can ask questions, and a Work Item that cannot go on waits for a person.

**Only `slice` merges by itself.**
In the milestone templates, each slice merges into your default branch after its checks and two agent reviews, without a person.
In all others, a person merges.

## What each one needs

| Template | Definitions | Agent Profiles |
| --- | --- | --- |
| `development` | `development.yaml` | `developer`, `reviewer` |
| `planned-development` | `planned-development.yaml` | `planner`, `developer`, `reviewer` |
| `planning` | `planning.yaml`, and `development.yaml` or another Workflow for the implementation | `planner`, and those of the other Workflow |
| `milestone` with `slice` | `milestone.yaml` and `slice.yaml`, which work only together | `planner`, `dispatcher`, `atdd`, `developer`, `integrity-reviewer`, `correctness-reviewer` |

More Stages cost more tokens and time: a milestone runs a Planner, a test writer, a Developer, and two Reviewers for every slice.
The milestone templates also need a [bypass for the Developer App](merge-past-required-approvals.md) where your default branch requires approving reviews.

## When no template fits

Most needs are a small change to a template: other Agent Profiles, other instructions, more repairs, or one more Stage.
Copy the closest one, and see [Write or change a Workflow](write-a-workflow.md).

Next: [Configure Agent Profiles](configure-agents.md) for the Workflow that you chose.
