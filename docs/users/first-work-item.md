# Your first Work Item

[User guide](README.md) · [Documentation hub](../README.md)

This guide follows the [development Workflow](../repository-owners/development-workflow.md) with its legacy label names; a repository that defines its own Workflow may use other Stages and labels.

## Before you start

Ask your repository owner to confirm that both GitHub Apps have access, the required Agent Profiles and a Workflow Definition are on the default branch, and operator preflight and webhook verification have passed.
The repository must contain the code, instructions, and tools needed to build and verify the requested change.
Choose a small change with an observable result for your first Work Item.

## 1. Describe the work in a GitHub Issue

Explain the problem, the desired behavior, relevant context, and acceptance criteria.
For example:

```markdown
## Problem
The setup instructions omit the required configuration file.

## Desired result
Update the setup guide so a new contributor can find the example configuration.

## Acceptance criteria
- Link to the existing example file from the setup instructions.
- Explain where the contributor should copy it.
- Keep secret values out of the documentation.
```

The development Workflow starts with implementation, not a requirements interview.
Resolve important product ambiguities before triggering work.

## 2. Add the binding label

Add the Workflow's binding label `omnigrex:workflow:development` to the Issue once; you need repository write permission or higher.
The label stays on the Issue and binds it to that Workflow.
If the Definition cannot be used, Omnigrex removes the label and explains why in a comment; ask the repository owner to fix the Definition.
If nothing happens at all, ask the repository owner to investigate [repository onboarding](../repository-owners/connect-a-repository.md#confirm-readiness).

## 3. Follow development and review

Look for `omnigrex:developing` while the Developer works, the Pull Request it opens, `omnigrex:waiting-for-ci` while Omnigrex waits for the Pull Request's checks, and `omnigrex:reviewing` while the Reviewer works.
Failing checks send the Change Proposal back to the Developer up to three times, and requested changes up to two times, before the Work Item moves to a Human Handoff.
An agent may ask you a question on the Issue; see [clarification and steering](clarification.md).

Agent-authored comments and reviews end with a signature such as:

```text
_By Omnigrex: `profile-name` [Role Display Name]_
```

The profile name identifies the participating Agent Profile even when several Profiles share a GitHub App identity.
Historical comments and system Human Handoff diagnostics may not have this signature.

## 4. Review the outcome

When `omnigrex:pr-ready` appears on the Issue, inspect the current Pull Request head, tests, and review before deciding whether to merge.
The label means the Reviewer approved that head after the Workflow's CI gate passed; use GitHub branch protection to enforce mandatory checks at merge.
A later push to the Pull Request runs the CI gate and the review again.
Once you merge the Pull Request, Omnigrex closes the Issue; see [After a merge](workflow-and-labels.md#after-a-merge).

If `omnigrex:needs-human` appears, follow [Human handoffs](human-handoffs.md).
An ordinary comment or a push during a Human Handoff does not restart automation; `omnigrex:run` does.

You have completed the first journey when you can identify the Change Proposal and its review result, or understand the blocker and who must resolve it.

Next: [Workflow and labels](workflow-and-labels.md).
