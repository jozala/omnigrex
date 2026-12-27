---
status: accepted
date: 2026-12-26
decision-makers: [Mariusz]
---
# Show agents the refusals of Omnigrex

## Context
The MCP extension of the Agent Image replaced every failed Omnigrex tool call, except a CI diagnostic, by one fixed text, so that no credential, header, or error body of another service enters the Agent Session.
It also hid what Omnigrex writes for agents.
In a real installation, human input arrived while an agent worked, `complete_stage` told it to declare `needs_human_input`, and the agent saw only that the call failed.
It repeated the call and ended its Turn without an outcome, and the Work Item went to Human Handoff.

## Decision
An agent reads a refusal as Omnigrex wrote it.
The gateway guarantees the content: a tool error holds only text of Omnigrex, what the agent itself sent, and numbers and identifiers that Omnigrex checked.
It never quotes an error, an answer, or a file of anybody else.
The extension checks the form: the gateway answered the call itself, with exactly one text of at most 1,024 bytes, without control characters and without the credential of the Turn.
Anything else keeps the fixed text: errors of the transport, HTTP, and JSON-RPC, failed requests, and other content.
CI diagnostics keep their closed list of codes ([decision 0023](0023-scoped-ci-failure-diagnostics.md)).

## Rationale
A list of known refusals in the extension was rejected, because each new refusal would stay hidden until a new Agent Image is selected.
A mark that the gateway sets on its own texts was rejected, because the gateway writes every tool error, so the mark would tell nothing new.
The limit is more than twice the longest refusal that Omnigrex writes today.

## Consequences
An audit found one refusal that quoted others: `create_work_item` told why the Workflow Definitions of the default branch do not load.
It now has a fixed text, and the log has the reason.
Whoever writes a new refusal has to keep the rule of `MaxToolMessageLength` in `internal/mcp`; the agent of the scenario tests fails on a refusal that breaks its form.
The extension is part of the Pi bundle, so agents read refusals once a bundle that was built with it is selected, and agents on earlier Agent Images still see the fixed text.
Expected rejections that are ordinary results, such as those of [decision 0066](0066-return-definite-resolution-rejections.md), stay so.

## Links
- [Fixed error text of the first MCP extension](../plans/2026-10-09-pi-configuration-and-mcp.md)
- [What an agent sees of a failed Omnigrex tool](../contributors/runtime-qualification.md#failed-omnigrex-tools)
