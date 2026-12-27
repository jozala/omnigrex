# How agents compact a long context

[Operator guide](README.md) · [Agent policy](agent-policy.md)

A long Agent Session can outgrow the context of its model.
Pi then summarizes the earlier part and goes on with that summary and the recent messages, in the same Agent Turn and the same Agent Session.
Nobody has to act, and no setting of the deployment or the repository changes this.

## When it happens

Pi keeps 16,384 tokens of the context free and the last 20,000 tokens as they are.
It compacts when the model's capacity, which the pinned Pi catalog states, requires it, and once more when the provider rejects a request as too long.
Account quota, rate-limit, and authentication failures never cause a compaction.

- A summary is a request to the selected provider and consumes tokens.
- It uses no step of the [step budget](../reference/agent-step-budgets.md) and refills none.
- It does not extend the Turn's deadline.

Compaction does not rescue every Turn: a single tool result or request can still be too large.

## What is kept

The full history stays in the protected Agent Session, and [retention](retention.md), [backup](backup.md), and [restore](restore.md) treat it as before the compaction.
Agents always follow the instructions of the running deployment, not those in a summary.

## When it fails

A Turn that cannot go on because its compaction failed ends like after any other provider failure, and its messages contain no prompt, summary, or provider error text.
If the same Work Item fails repeatedly:

1. Check the selected model and [the health of the deployment](health-and-diagnostics.md).
2. Follow [troubleshooting](troubleshooting.md), and split the work into smaller Work Items if one Turn has to read too much.

Do not raise execution limits only to hide the failure.
