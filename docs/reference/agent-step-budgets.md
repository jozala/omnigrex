# Agent Turn step budgets

[Reference](README.md) · [Repository configuration](repository-configuration.md) · [Deployment configuration](deployment-configuration.md)

## Configure a ceiling

A step is one admitted conversational model request and its response, potentially followed by multiple tools.
It is not a tool-call, token, shell-command, elapsed-time, or cost limit.
Use a ceiling as runaway-work protection, not a target.

```yaml
# .omnigrex/team/developer.md front matter
max_steps: 100
```

An explicit `max_steps: unlimited` overrides a finite operator fallback.
Omitting the field inherits `OMNIGREX_AGENT_MAX_STEPS`; an unset environment variable means unlimited.
The operator fallback is not a security cap on trusted repository configuration.
Both boundaries reject zero, negative, fractional, unknown, overflowing, and empty values.
Profile integers are YAML integers, not quoted numeric strings; `unlimited` is the only accepted string.
The highest finite limit is 2147483647.

Omnigrex takes the budget from the Stage's Agent Profile, at the Attempt's commit, when it requests a Turn, and a queued or running Turn keeps it.
Every new Turn starts with a fresh budget, also when it continues an Agent Session.

## What happens at the limit

With a finite limit N, a Turn makes at most N model requests:

1. Before request N, the agent works with all its tools, and is told neither the limit nor a countdown.
2. Request N has no tools.
   It asks the agent for a summary of what is done, what is not, and what blocks it.
3. The Turn ends.

A limit of one therefore permits only such a summary.
An agent that finishes earlier makes no summary request.
[Compaction](../operators/context-compaction.md) of a long context uses no step, and never refills the budget.

When the budget ended a Turn before the agent declared an outcome, the Work Item moves to [Human Handoff](../users/human-handoffs.md) with the cause `STEP_BUDGET_EXHAUSTED`, and Omnigrex does not retry the Turn.
A person who resumes the work gives the agent a fresh budget.
A provider error, a cancellation, or a token limit is no exhausted budget and is handled as any other failed Turn.

## Per-Turn diagnostics

Correlate the `Agent Turn step budget` observations with `agent_turn_id`, `agent_session_id`, Participant, execution epoch, and control revision.
They report finite/unlimited configuration, requests, responses, summary pressure, budget stop, and observation completeness.
A crash or transport failure can leave only a partial lower bound; `complete=false` must not be interpreted as an exact total, even when the observed lower bound is zero.
No observation means usage is unknown, not zero.
Do not classify every summary entry as a failed Turn or an exhausted-work handoff.
See the [aggregate telemetry contract](agent-metrics.md#agent-turn-step-budget-metrics) for orchestrator-side instruments, bounded labels, and partial/unknown usage.

[Step budget internals](../contributors/step-budget-internals.md) has the runtime semantics and the observation contract.
