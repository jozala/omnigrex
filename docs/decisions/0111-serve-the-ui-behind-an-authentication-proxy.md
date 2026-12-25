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

## Amendment (2026-12-25)
The implementation settled how the supplied Compose files keep agents away from the listener.
The orchestrator joins a third network, `ui`, which holds only it and the proxy, and the listener binds to the orchestrator's name there.
With the Docker backend, agent containers share the network `agent` with the orchestrator and would reach a listener on every interface.
Docker forwards a published port to one network of a container, so the Compose files choose `ui` for it with `gw_priority`, which raised the required versions to Docker Engine 28 and Docker Compose 2.33.1.
Traces of the listener hold neither the address nor any header of a request, and its logs name nobody, so nothing about a person leaves Omnigrex with its telemetry.
The application renders Markdown with `react-markdown`, which builds elements instead of HTML text, so HTML in a text of an agent or a commenter stays text.
Only links to `http`, `https`, and `mailto` addresses stay links, and an image is a link to it, so opening a page tells no other site about it.

## Amendment (2026-12-25, writes)
A refusal by the rules of the Workflow is an answer with status 200 and its reason, and no failure of the request.
Status 503 says that the Code Host cannot be reached now, during an outage or a rate limit, and that the same request may succeed later under its key; a missing permission or a rejected credential is status 500, because somebody has to act.
The body of a write has at most 256 KiB, which leaves room for the longest description that Omnigrex takes and for the longest comment that GitHub takes.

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
