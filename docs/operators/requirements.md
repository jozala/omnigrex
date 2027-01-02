# Requirements and trust model

[Operator guide](README.md) · [Documentation hub](../README.md)

## Supported deployment

One Docker Compose control plane runs the orchestrator and PostgreSQL.
Disposable Pi Runtime Processes run on one installation-selected Docker or Microsandbox Execution Backend.
Pi is the coding-agent runtime.

Production hosts use published `linux/amd64` images and commit-pinned deployment files without cloning the repository.
Select a release, or a commit whose CI run on `main` passed `release-candidate`.
Published images alone are not enough, because CI also publishes the images of a commit that fails its tests.
A source build or synthetic fixture alone does not establish release qualification.

## Host prerequisites

- Docker Engine 28 (API 1.48) or newer and Docker Compose 2.33.1 or newer, because the Compose files choose the network to which Docker forwards published ports.
- Public DNS and publicly trusted HTTPS ingress for GitHub webhooks.
- `curl`, `tar`, and `sha256sum` for the installation, and `jq`, `openssl`, and `shasum` for some of the maintenance procedures.
- Capacity for the orchestrator, PostgreSQL, admitted Agent Turns, tool compilation, storage growth, and any native VMM overhead.
- For Microsandbox: Linux/amd64, usable `/dev/kvm`, the native control-plane image, and its device group.
- For Microsandbox: a CPU with AVX2, which `grep -m1 -o avx2 /proc/cpuinfo` confirms, because its guest kernel [reportedly does not start without it](https://github.com/superradcompany/microsandbox/issues/2127).
- A host clock synchronized with NTP, because a [`github_checks` Stage on the default branch](../reference/ci-gate.md#checks-on-the-default-branch) compares it with the times that GitHub records and otherwise can evaluate the wrong commit.

Git and mise are not required on the no-clone deployment host.
Runtime Profile qualification uses a separate source checkout.
The ordinary selected-bundle stack currently admits fresh Participants only on Linux/amd64, including when Docker runs on macOS.
Locally built ARM64 images remain supported for explicit [candidate/protocol development tests](../contributors/runtime-qualification.md#pi-protocol-diagnostic), not fresh production-stack admission.
See [backend requirements](backends.md) before choosing the installation backend.

## Trust and credentials

Only trusted repositories are supported, including dependencies, plugins, instructions, and commands.
The Docker control plane has effective host-root authority through the Docker socket and can read deployment secrets.
The Microsandbox control plane receives KVM access instead of the host Docker socket.

Pi Runtime Processes receive no GitHub credentials or host Docker socket.
They receive the selected provider's real API key, or orchestrator-issued access-only ChatGPT tokens, and outbound network access.
Malicious repository code can expose supplied credentials even inside a microVM.
Different Roles can select different providers from one bundle; only the selected entry enters each environment.
Scope provider privileges narrowly, configure spending limits, and rotate the complete bundle after suspected compromise.
Credential mediation is not implemented.
ChatGPT refresh credentials remain orchestrator-owned; see [provider authentication](provider-authentication.md) for login, renewal, and account-wide limits.

Local tool permissions, including Reviewer edit restrictions, do not turn arbitrary trusted shell execution into a file-security boundary.
Workflow transitions and MCP authority remain separately enforced.
A Workflow can wait for the required checks before a review or a merge, but only branch protection keeps a person from merging without them.

## Storage and database

Install on empty PostgreSQL, runtime-state, workspace, and tool volumes, and for Microsandbox also on an empty native home and in a namespace of its own.
Startup refuses a database whose migration history it does not know, and a Runtime Profile that it does not support, and changes nothing in them.
See [Start an installation over](start-over.md) to replace an installation with an empty one.

An Agent Participant keeps the exact image, platform, resources, backend, and storage that it started with.
Docker recovery also needs the management marker and the exact execution identity; labels on an unmarked container do not make Omnigrex adopt or remove it.
Keep protected images and their state available for updates and recovery.

Next: [Install Omnigrex](installation.md).
