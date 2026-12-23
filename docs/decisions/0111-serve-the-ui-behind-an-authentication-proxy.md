---
status: accepted
date: 2026-12-23
decision-makers: [Mariusz]
---
# Serve a REST API and the UI from the orchestrator behind an authentication proxy

## Context
The orchestrator serves health checks, the GitHub webhook, and the agents' MCP gateway, and knows no users.
The UI needs to be simple to host for anyone who runs Omnigrex, and several people may work on a repository.

## Decision
The orchestrator serves a REST API and a React application on a listener of its own, which is off by default.
An OpenAPI document is the API's contract, and it is unstable at first.
The application's build output is embedded in the Go binary.
An authentication proxy signs people in and passes their identity in headers, and Omnigrex refuses a request without it.
A single-user mode uses a fixed name instead.
Omnigrex has no permissions of its own: everyone who passes the proxy may do everything.

## Rationale
Signing in with GitHub would tie the UI to GitHub, and accounts of its own would add passwords and sessions that a proxy such as Authelia already handles.
Pages rendered by Go would avoid a Node toolchain, but Mariusz prefers a REST API with a TypeScript framework.
React has the largest pool of contributors and components for an open-source project.

## Consequences
A listener that can be reached around the proxy lets anyone claim any identity, so the operator guide has to say this plainly.
Actions in the UI bypass GitHub's repository roles.
The repository gains a Node toolchain for the application, while Go builds work without it.

## Links
- [M9 plan](../plans/m9-omnigrex-ui.md), UI-Q12, Q19 to Q21, Q35, and Q36
