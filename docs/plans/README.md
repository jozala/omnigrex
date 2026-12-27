# Plans and specifications

These documents record accepted intent, proposed work, implementation sequences, or evidence at particular revisions.
They are not current installation or usage instructions.
Use the [audience guides](../README.md) for supported procedures and the [decision log](../decisions/README.md) for decision status.
An accepted specification or decision does not establish that every feature has shipped.

## Product and architecture specifications

- [First-iteration specification](first-iteration.md): accepted specification, preserved as written; subsequent decisions record changes.
- [Original implementation plan](../implementation-plan.md): historical OpenCode/ACP delivery plan.
- [Runtime boundary contracts](2026-10-07-runtime-boundary-contracts.md).
- [Docker execution boundary](2026-10-07-docker-execution-boundary.md).
- [Location-independent workspace evidence](2026-10-08-location-independent-workspaces.md).
- [Retained-state bindings](2026-10-08-retained-state-bindings.md).
- [Repository environments](2026-10-08-repository-environments.md).

## Pi and backend delivery records

These capture the runtime transition and its qualification work; current deployment uses the clean Pi-only baseline.

- [Pi and pluggable backends delivery sequence](2026-10-05-pi-and-pluggable-execution-backends.md).
- [Microsandbox implementation and qualification](2026-10-09-microsandbox-backend.md).
- [Pi protocol adapter](2026-10-09-pi-protocol-adapter.md).
- [Pi configuration and authenticated MCP](2026-10-09-pi-configuration-and-mcp.md).
- [Durable Pi Sessions and History Replay](2026-10-09-durable-pi-sessions.md).
- [Complete Pi Agent Turns](2026-10-09-complete-pi-agent-turns.md).
- [Failure recovery](2026-10-10-pi-failure-recovery.md).
- [Upgrades and state recovery](2026-10-10-pi-upgrades-and-state-recovery.md).
- [Operational integration and backend CI](2026-10-11-pi-operational-integration.md).
- [Deployment documentation and cutover](2026-10-11-pi-operator-documentation-and-cutover.md).
- [Pi-only final qualification](2026-10-13-pi-only-final-qualification.md).
- [Clean supported release baseline](2026-10-16-clean-runtime-baseline.md).
- [Development image delivery](2026-10-16-development-image.md).
- [Participant compatibility cleanup](2026-10-17-participant-compatibility-cleanup.md).
- [Retired runtime experiments](2026-10-17-retire-runtime-experiments.md).
- [Superseded runtime history](runtime-history/README.md).
- [Historical OpenCode-to-Pi migration](../migrations/opencode-to-pi.md).

## Focused designs and plans

Consult each document and linked Work Item for its own delivery/evidence status.

- [Instruction ownership and handoffs](2026-10-04-instruction-ownership-and-handoffs.md).
- [Repository skills and Profiles](2026-10-04-repository-skills-and-agent-profiles.md).
- [Verified multi-commit publication](2026-09-28-verified-multi-commit-publication-design.md).
- [Pi startup readiness budget](2026-10-12-pi-startup-readiness-budget.md).
- [Terminal corroboration recovery](terminal-corroboration-recovery-plan.md).
- [MCP failure diagnostics](mcp-failure-diagnostics-improvement.md).
- [Agent race toolchain](agent-runtime-race-toolchain.md).
- [Application observability](application-observability-first-release.md).
- [Documentation cleanup](2026-10-18-documentation-cleanup.md).
- [ChatGPT subscription authentication](2026-10-20-chatgpt-subscription.md).
- [Omnigrex 2.0 phase one: execution-platform extraction](omnigrex-2.0-phase-1-execution-platform.md): plan, implemented on main through slice S11 and qualified on main on 2026-12-07 (CI run 47725125901 on 85f0311), with the phase-two debt list in section 13.
- [Omnigrex 2.0 phase one: coverage map and lifecycle inventory](omnigrex-2.0-phase-1-inventory.md): S1 coverage evidence, slice progress, and the S11 lifecycle acknowledgment audit.
- [Omnigrex 2.0 phase two: configurable Workflow coordinator](omnigrex-2.0-phase-2-configurable-coordinator.md): plan, implemented on the `omnigrex-2.0` integration branch in every slice of its section 6.4, F0a, F0b, F1a, F1b, V1-V13, F2, F2d, and F2e, and in M5 prep, with decisions 0078 to 0091; merged to main in #283.
- [Omnigrex 2.0 milestone M6: the Planner](omnigrex-2.0-m6-planner.md): plan with decisions 0092 to 0095, and 0096 from slice P5; delivered on main through slices P1 to P6 (#290 to #295) and qualified at 196a53c0, including Microsandbox on a Linux/KVM host.
- [Milestone M7: the Dispatcher and autonomous milestone delivery](m7-dispatcher.md): plan with decisions 0097 to 0102, and 0103 from delivery; delivered on main through slices S1 to S10 (#303, #304, #307, #308, #310 to #315) and qualified at 072e73d5.
- [Milestone M8: native Work Items](m8-native-work-items.md): plan with decisions 0106 to 0110; delivered and qualified on the integration branch `native-work-items`, and not yet on `main`.
- [Milestone M9: the Omnigrex UI](m9-omnigrex-ui.md): plan with decisions 0111 and 0112; delivered and qualified on the integration branch `native-work-items`, and not yet on `main`.
- [Design record: native Work Items and the Omnigrex UI](native-work-items-and-ui-design-record.md): the approved questions and answers that M8 and M9 share.

[Documentation hub](../README.md)
