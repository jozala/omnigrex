# Develop Omnigrex

Start with [CONTRIBUTING.md](../../CONTRIBUTING.md) for the local gate and contribution conventions.
These guides concern Omnigrex's implementation rather than configuring another repository to use it.

- [Development](development.md): source checkout, builds, and local deployment.
- [Design system of the UI](ui-design-system.md): which component is for what, and how to add one.
- [Testing](testing.md): choose focused, integration, backend, and live gates.
- [Runtime qualification](runtime-qualification.md): protocol diagnostics, controlled Workflows, release images, and state recovery.
- [Development image](development-image.md): build and promote Omnigrex's own agent environment.
- [Architecture](architecture.md): components, boundaries, and design records.
- [CI evidence](ci-evidence.md): how Omnigrex reads and judges checks for the agents.
- [Default-branch snapshots](default-branch-snapshots.md): how an agent gets the latest default branch during a Turn.
- [Step budget internals](step-budget-internals.md): how the runtime enforces a step budget, and what it reports.
- [Publish a product release](releases.md): select qualified candidates, publish alphas, and promote without rebuilding.

For deployment maintenance, use the authoritative [operator procedures](../operators/README.md).
For accepted intent and delivery evidence, use the [plans index](../plans/README.md) and [decision log](../decisions/README.md).

[Documentation hub](../README.md)
