# Project vision

This page says where Omnigrex is going, including things that don't exist yet.
For what works today, see the [README](README.md) and the [documentation hub](docs/README.md).

## The idea

Many tools can make an AI write code.
Omnigrex is about the team around it: agents with different responsibilities that develop a project over a long time, and a system that manages their work, their communication, and what they learn.

The question behind the project is:

> **Can we create an autonomous organization of agents that, across many consecutive tasks, can maintain product, architecture, and project-knowledge consistency without constant human supervision?**

## Principles

- **People decide, agents deliver.**
  A person sets the direction, makes the important product decisions, and approves what is risky.
  Agents ask when a decision is really needed, and not about every detail.
- **Agents have Roles, not just prompts.**
  A Role defines responsibilities, permissions, and limits.
  The agent that reviews a change is not the one that wrote it.
- **Knowledge belongs to the project.**
  It outlives an Agent Session and a change of the AI model.
  A new agent can find out what exists and why it was done that way.
- **Keep outcomes, not every thought.**
  Decisions, their reasons, and the rejected alternatives are worth keeping.
  The whole reasoning of an agent is mostly noise later.
- **The process fits the work.**
  A small fix doesn't need the steps of a large feature.
- **Autonomy has limits.**
  Loops, failures, and disagreements end with a person, and not with endless retries.

## What exists today

Omnigrex owns the Work Item, its conversation, and its Workflow, and GitHub is the Code Host.
A Planner, a Developer, a Reviewer, and a Dispatcher work in the Workflows that a repository defines.
They ask people questions, and hand the work over when they can't go on.

## Where it can go

None of this is built, and the order is open.

| Direction | What it would add |
| --- | --- |
| More Roles | For example product analysis, architecture, security, and testing from the user's point of view |
| Agents that consult each other | A Reviewer asks the author of the plan what was meant, instead of asking a person |
| Adaptive Workflows | Omnigrex chooses the Stages and the team that fit the work |
| Hiring | Omnigrex looks at a repository and proposes a team, which you change and approve |
| Onboarding | Agents write down what they learn about an existing project: its domain, architecture, conventions, and constraints |
| Project memory | Product and architecture decisions are recorded as the work goes on, and agents find those that matter for the next task |
| Cost control | Limits for the cost of a Work Item, and models chosen by the kind of work |

## What makes it hard

- **Context.**
  An agent needs the right knowledge, neither too little nor too much.
- **Errors that travel.**
  A weak plan leads to a weak implementation, so what one agent hands to the next has to be checked.
- **Agreement is not correctness.**
  Agents on similar models can agree on the same mistake, so Roles need different goals.
- **Balance.**
  With too little autonomy, people answer questions all day.
  With too much, agents make decisions that weren't theirs.
