---
status: Accepted; amends 0106
date: 2026-12-27
decision-makers: [Mariusz]
---
# Limit the GitHub accounts of an installation

## Context
A private GitHub App can only be installed on the account that owns it.
Whoever runs one installation for repositories of several accounts therefore has to make both Apps public.
Anybody can then install them on repositories of their own.
Omnigrex worked for every installation of the Developer App, so a stranger could start Agent Turns at the operator's cost.

## Decision
The optional setting `OMNIGREX_GITHUB_ACCOUNTS` names the GitHub accounts, users and organizations, that Omnigrex works for.
Omnigrex drops the webhook deliveries of every other account before it stores them, and leaves the repositories of the account out of those that it offers for new Work Items.
Without the setting it works for every account that the Apps are installed on, as before.
Doctor fails for a repository of an account that the setting does not name.
This narrows the rule that no configuration names the repositories (UI-Q4): GitHub still decides which repositories of an allowed account Omnigrex works in.

## Rationale
One pair of Apps for each account would keep them private, but one installation of Omnigrex takes only one pair, so each account would need an installation of its own.
A list of repositories was rejected because it would repeat what the owner of an account already selects in GitHub, and both would have to be kept up to date.
Requiring the setting was rejected because private Apps do not need it, and existing installations would stop working after an upgrade.
A dropped delivery gets the answer of an accepted one, because GitHub would report anything else as a failure that nobody has to repair.

## Consequences
An operator has to set the accounts and recreate the orchestrator before the Apps become public.
A changed login of an account has to be changed in the setting at once, because somebody else may take the old one.
An account that is taken out of the setting keeps its Work Items, but Omnigrex no longer hears of anything that happens to them on GitHub.
Work that already runs there goes on until somebody closes the Work Item in Omnigrex, because the setting limits what comes in and not the credentials.
The UI says about such a Work Item that Omnigrex is not installed on its repository, and each opened page reads the list of repositories again.
Omnigrex still stores the few deliveries that name no account, such as a person's withdrawn authorization of the App; nothing acts on them.
The setting limits what comes from GitHub, not the people who use the UI.

## Links
- Amends [record 0106](0106-own-work-items-in-omnigrex.md).
- [Public Apps for several accounts](../operators/github-apps.md#public-apps-for-several-accounts)
