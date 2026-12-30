---
status: Accepted; later changes noted in the record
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

## Amendment (2026-12-25, hosts)
The single-user mode serves a request only at `localhost`, at an IP address, or at the host in `OMNIGREX_UI_URL`, and refuses every other host with status 403, before it takes the request for that person's.
Without this, a site whose name comes to resolve to the listener (DNS rebinding) could read and write in the person's name from its own origin, where the protection against other origins sees nothing wrong.
An IP address stays allowed whatever it is, because no site can give one another meaning.
Behind a proxy Omnigrex checks no host: the proxy decides which names it serves, and a request without its headers is refused.

## Amendment (2026-12-25, writes)
A refusal by the rules of the Workflow is an answer with status 200 and its reason, and no failure of the request.
Status 503 says that the Code Host cannot be reached now, during an outage or a rate limit, and that the same request may succeed later under its key; a missing permission or a rejected credential is status 500, because somebody has to act.
The body of a write has at most 256 KiB, which leaves room for the longest description that Omnigrex takes and for the longest comment that GitHub takes.

## Amendment (2026-12-25, live updates)
The application has one stream of server-sent events, which tells which Work Items changed and what the running agents do; the application then reads what it shows again over the REST API.
Every stored write to a Work Item is told at one place, the ports of the coordinator's repositories (`repository.Announcing`), which both bindings hand out only with the announcement around them.
It is told after the commit, whoever wrote: a person, a webhook, a worker, or a timer.
The stored model calls of [decision 0112](0112-store-model-usage-per-turn.md) are told there, too, also those that are stored after their Turn ended; the page "Usage" sums all of them and therefore follows only every 30 seconds.
The list of the installed repositories is told there for the Work Items of the repositories that were added, removed, or renamed, and for nobody when it is the same as before.
Two writers can be told in another order than their commits, so a running Turn is removed only by a revision of its Work Item that is later than the one in which it was found running.
A test lists every method of these ports and fails for a new one that is neither announced nor known as one that changes nothing.
What an agent does now comes from the Agent Events of its Turn, stays in memory, and goes with the end of the execution or of the activation; the control connection to Pi names a tool also when it starts, with the known names of [decision 0039](0039-project-pi-control-events.md) and without arguments.
A call in each operation of the coordinator was rejected, because the next operation could forget it.
Asking the database what changed was rejected, because the revision of a Work Item does not count its conversation, its question rounds, or its mirroring, and because every open page would cause queries while nothing happens.
PostgreSQL notifications were rejected, because one orchestrator process writes everything and would only tell itself.
A second orchestrator over the same database would need them.
What a commit holds on the Code Host never changes, so the provider keeps the Definitions, the Agent Profiles, and their lists in a bounded memory; it asks for them only at a commit that it just read as the head of the default branch, so a repository without access is never served from there.

## Amendment (2026-12-28, queued Turns)
The API tells that a Stage waits for a free agent, which ends when an agent takes the queued Turn and not with a write to the Work Item.
The coordinator therefore tells the stream of that claim where it binds the claimed Turn, which both bindings of the execution platform let it do after the claim is stored and before the Runtime Process is launched.
When the platform fails between the two, the claim is not told, and an open page learns of it only when it reads the Work Item again for another reason, such as a later write or a new connection to the stream.
Whether a Turn is queued is read from the execution platform when somebody reads the Work Item.
Recording the claim on the Work Item was rejected, because the platform knows it already, and a second record could differ from it.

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
- [Plan of the redesign](../plans/2026-12-27-ui-redesign.md), section 3.4, RD-12, and RD-13, for the queued Turns
