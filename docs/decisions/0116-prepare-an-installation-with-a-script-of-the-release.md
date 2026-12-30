---
status: Accepted
date: 2026-12-27
decision-makers: [Mariusz]
---
# Prepare an installation with a script of the release

## Context
A new operator had to copy image digests out of `build.json`, export `COMPOSE_FILE` in every shell, find group IDs, generate secrets, and enter 12 permissions and 6 events into GitHub's forms by hand.
Mariusz asked for an installation that is clear and short enough for the README.

## Decision
The release payload contains `deploy/setup.sh`.
It writes `.env` with the images of its release and the selected Compose files, creates the database password and the webhook secret, and sets the group and mode of the secrets.
It links to GitHub's forms for a new App with the permissions and events filled in, and the operator creates the Apps and copies their IDs and keys.
It can run again at any time: it keeps what exists, asks only for what is missing, and never starts or changes a running installation.
It needs only the standard tools of a Linux host, and everything that it does can be done by hand.

## Rationale
Better documentation alone would have kept every manual step.
Creating the Apps with GitHub's manifest flow would save copying two IDs and two keys, but needs a page that GitHub redirects the browser to and a code exchange, before Omnigrex runs.
A subcommand of the orchestrator image was rejected, because the operator would need the image digest, and access to the socket's group, before the script could provide them.

## Consequences
A test keeps the links equal to the permissions and events that doctor requires.
The release tooling requires the script in a payload, so an alpha that was published without it can no longer be promoted to stable.
An update still takes the images from the new release by hand, as [Update](../operators/upgrades.md#update) describes.

## Links
- [Installation guide](../operators/installation.md)
- [Product releases](0054-manual-product-releases.md)
