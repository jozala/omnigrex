# Configure GitHub Apps

[Operator guide](README.md) · [Installation](installation.md)

Create two GitHub Apps under the account or organization owning the managed repositories.
Names are operator-selected, but numeric App IDs and private keys must differ.
User authorization, callback URLs, and OAuth features are unnecessary.
Separate identities allow the Reviewer to approve a Pull Request authored by the Developer App.

## Developer App

Configure these repository permissions:

| Permission | Access |
| --- | --- |
| Metadata | Read-only |
| Checks | Read-only |
| Actions | Read-only |
| Commit statuses | Read-only |
| Administration | Read-only |
| Contents | Read and write |
| Issues | Read and write |
| Pull requests | Read and write |
| Workflows | Read and write |

Issues read and write also covers the [mirroring](../reference/repository-configuration.md#mirroring-to-the-linked-issue) of Work Items to their Linked Issues, with the descriptions that a Workflow replaces, such as the plan of the [planned-development Workflow](../repository-owners/planning-workflow.md), the [Issues of created Work Items](../reference/repository-configuration.md#the-issue-of-a-created-work-item) and their sub-issue links, as in [new-Issue planning](../repository-owners/new-issue-planning.md) and for [Started Work Items](../reference/repository-configuration.md#started-work-items), and the comment on a closed Source Work Item's Issue, so neither planning nor dispatching needs a new permission.
A Workflow's [merge Stage](../reference/repository-configuration.md#merge-stage-github_merge-stages) merges the approved head of the Change Proposal and deletes its head branch with the Developer App's existing Contents and Pull requests write permissions, so merging needs no new permission either.
Before it merges, it reads the comparison of the base branch with the approved head, with Contents read, and the base branch's classic protection and rulesets, with the Administration read permission already required, to tell whether the base requires up-to-date branches.
When GitHub refuses one of those reads for good, such as for a denied permission, the Stage merges nothing and hands off with `MERGE_REFUSED`, and a read that fails for now waits for the next poll; when a refused policy read meets another that may still pass, the Stage waits, and a deadline handoff names the refusal.
A Workflow's [publish Stage](../reference/repository-configuration.md#publish-stage-repository_publish-stages) creates the plan's commit through the git data API, creates or moves its own branch to it without force, opens its Side Pull Request, and, with `merge`, merges it and deletes the branch, all with the Developer App's existing Contents and Pull requests write permissions, so publishing needs no new permission either.
A [`github_checks` Stage on the default branch](../reference/repository-configuration.md#checks-on-the-default-branch) reads the default branch's head and its repository activity, which tells the head when the activation started, with Contents read and, with `checks: all`, the check suites of that head with the Checks read permission already required, so it needs no new permission either.
On a default branch that requires approving reviews, the repository owner must also let the Developer App bypass that requirement, or its merges hand off; the reference describes the recommended bypass and its accepted risk, [Deliver a milestone](../repository-owners/deliver-a-milestone.md#merge-into-a-branch-that-requires-approving-reviews) shows how to set it up, and doctor reports a missing bypass as a notice.

Subscribe to exactly **Issues**, **Issue comment**, **Pull request**, **Pull request review**, **Push**, and **Repository** events.
The **Push** event delivers the branch pushes that a `github_push` Workflow trigger fires on; a [legacy installation](omnigrex-2-cutover.md#4-update-the-github-apps) lacks it.
After upgrading to human clarification support, add **Issue comment** to the Developer App subscriptions and rerun preflight.
Doctor requires the **Repository** subscription too, although Omnigrex does nothing with its events.

Omnigrex offers the repositories where the Developer App is installed for [new Work Items](../reference/repository-configuration.md#acting-in-omnigrex-itself); only [public Apps](#public-apps-for-several-accounts) need a setting for that.
It reads the list when it starts, every hour, and when GitHub tells of a change with an installation event, which GitHub sends to every App without a subscription.
So a repository that you add or remove appears or disappears at once, and within an hour when the webhook was lost.
The list needs no permission beyond those above; an installation that is suspended is left out, and one that still lacks a permission is offered, but its Workflows cannot be read.
While GitHub cannot be reached, Omnigrex starts and uses the last list.
When only the installation of one account cannot be read, the last list of that account stays, the others are up to date, and the [log](../observability/application.md) says why.

Enable the webhook with:

| Setting | Value |
| --- | --- |
| URL | `https://PUBLIC_HOST/webhooks/github` |
| Content type | `application/json` |
| Secret | Exact contents of `secrets/github-webhook-secret` |
| SSL verification | Enabled |

Use public HTTPS and exactly `/webhooks/github`, with no URL credentials, query, or fragment.

## Reviewer App

| Permission | Access |
| --- | --- |
| Metadata | Read-only |
| Contents | Read-only |
| Pull requests | Read and write |

Select no webhook events and disable its webhook.
Do not reuse the Developer identity or key.
CI diagnostic reads use the Developer App, not expanded Reviewer permissions.
After an upgrade adding required-CI evidence, add Commit statuses and Administration read permissions to the Developer App, approve the updated installation permissions, and rerun preflight before starting Agent Turns.
Administration read is needed for complete classic branch-protection reads; no administration write, Checks write, or CI-completion webhook subscription is required.
App configuration and installation tokens must match the exact permission tables, so updating only the App or only its installation is insufficient.
Doctor rejects missing permissions and broader permissions such as Administration write.
Required-policy permission failures remain explicit unavailable/partial evidence, never an empty requirement set.
See [CI evidence](../reference/ci-evidence.md) for the read contract and recovery guidance.

## Keys and installation

Generate one RSA private key per App in GitHub and store PKCS#1 or PKCS#8 PEM files at:

```text
secrets/github-developer-private-key.pem
secrets/github-reviewer-private-key.pem
```

Set their numeric App IDs in the private deployment `.env`:

```dotenv
OMNIGREX_GITHUB_DEVELOPER_APP_ID=12345
OMNIGREX_GITHUB_REVIEWER_APP_ID=67890
```

Install both Apps on the owning account or organization and grant each access to every managed repository.
A private App can only be installed on the account that owns it; see [public Apps for several accounts](#public-apps-for-several-accounts).
For selected-repository installations, add new repositories to both Apps before preflight.
Coordinate access approvals with repository owners and organization administrators.
Omnigrex creates short-lived installation tokens; no personal access token is required.
Each one is limited to the repository that it is used for, by the repository's ID, so nothing is written to another repository that took over the name of a renamed one.
Only preflight, which knows a repository by its name, uses a token for the whole installation.

Follow [secret placement and groups](secrets.md) before starting the orchestrator.
Verify an actual Developer App delivery receives HTTP 202 as described in [installation](installation.md#7-verify-and-hand-over).

See [ADR 0005](../adr/0005-use-separate-developer-and-reviewer-github-apps.md) and [ADR 0009](../adr/0009-select-github-app-credentials-by-operation.md) for identity and credential selection.

## Public Apps for several accounts

To use one installation of Omnigrex for repositories of several accounts, make both Apps public in their settings on GitHub.
Anybody can then install them on repositories of their own, and Omnigrex would run agents there at your cost.
So first name your accounts, users and organizations, in the private deployment `.env`:

```dotenv
OMNIGREX_GITHUB_ACCOUNTS=your-user,your-organization
```

Then recreate the orchestrator; a mere restart keeps the old value, and Omnigrex would go on working for every account.
Only after that make both Apps public, install them on each account, and run preflight for its repositories.

Omnigrex then drops the webhook deliveries of every other account and does not offer its repositories, and preflight fails for a repository of an account that is missing here.
GitHub shows such a delivery as accepted with HTTP 202, and Omnigrex does not log it.
When an account changes its name, change the setting at once: somebody else may take the old name, and would then be allowed.

Taking an account out of the setting does not stop work that already runs there: close those Work Items in Omnigrex to stop it.
The UI says about such a Work Item that Omnigrex is not installed on its repository.
Without the setting Omnigrex works for every account that the Apps are installed on.

## Clarification command delivery

The Developer App's `issue_comment` subscription delivers the commands in new comments and, together with `issues`, feeds the [conversation](../reference/repository-configuration.md#the-conversation-of-a-work-item) that agents read: without it, agents see no comment written after the binding.
Its `pull_request_review` subscription feeds the conversation with the [Reviews](../reference/repository-configuration.md#reviews) of people and bots: without it, `list_reviews` returns only those that the Reviewer submitted, and no review on GitHub starts a Stage.
The orchestrator checks the exact human actor's current repository permission through the metadata-read collaborator-permission endpoint; Issue authorship alone is not authority.
Accepted input is durable before its visible acknowledgment, so delivery retries reconcile the acknowledgment without queueing the response twice.
If an acknowledgment is missing, inspect webhook-delivery processing and the Developer App's installation, subscription, Metadata-read and Issues-write permissions rather than resubmitting edited comments or resetting the Workflow.
Normal clarification waiting does not require `omnigrex:run`; only an actual Human Handoff uses [explicit recovery](../users/human-handoffs.md).
See [clarification and steering](../users/clarification.md) for the user-facing contract.
