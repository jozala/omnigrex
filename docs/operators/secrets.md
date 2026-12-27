# Place and rotate secrets

[Operator guide](README.md) · [Installation](installation.md)

Work in the `deploy` directory of the installation.
The [setup script](installation.md#2-run-the-setup-script) creates `secrets/` with the database password and the webhook secret, and sets the group and mode of every file there.
Run it again after you added or replaced a file.
Keep `.env`, private keys, provider bundles, compatibility artifacts containing deployment metadata, and backups out of source control.

## Create secret files

Without the script, create `secrets/` with mode 0700 and generate independent database and webhook secrets:

```sh
openssl rand -base64 32 > secrets/database-password
openssl rand -hex 32 > secrets/github-webhook-secret
```

Copy each App key into the separate PEM path in the [App guide](github-apps.md#keys-and-installation).
For API-key authentication, copy a Pi-native API-key bundle:

```sh
cp /secure/path/pi-auth.json secrets/provider-credentials.json
sh setup.sh
```

The bundle is a nonempty JSON object with literal API keys:

```json
{
  "provider-name": {
    "type": "api_key",
    "key": "REPLACE_WITH_SECRET"
  }
}
```

The requested `provider/model` must exist in the exact Pi image and work with that key.
Executable key references, environment references, imported OAuth snapshots, and missing selected API-key providers are unsupported.
For OpenAI subscription login, use [provider authentication](provider-authentication.md); mutable OAuth credentials are owned separately by the orchestrator, not imported through this bundle.
Only the selected entry is written to mode-0600 `/run/pi-agent/auth.json` in disposable tmpfs; MCP bearer authority stays in memory.
Normal retained-state, database, image, and diagnostic paths exclude keys.
Trusted repository code can deliberately copy supplied keys, so this is not credential mediation.

## Secret file group

The setup script finds the group of the backend, too.
Without it, for Docker on Linux, obtain the socket's numeric group:

```sh
stat -c '%g' /var/run/docker.sock
```

Set `OMNIGREX_DOCKER_GID` to that number, or `0` for Docker Desktop.
For Microsandbox, set `OMNIGREX_MICROSANDBOX_KVM_GID` to the group of `/dev/kvm` instead.

The containers read the secrets through the group `OMNIGREX_SECRET_GID`.
The setup script sets it to your own group, or to 10001 when you run it as root, and gives `secrets/*` this group and mode 0640.
Other members of the group cannot read the files, because `secrets/` itself has mode 0700.
To use a dedicated group instead, set its numeric ID in `.env` and run the script again.
The group must differ from the socket or KVM group of the backend.
The orchestrator runs as UID/GID 10001 and receives supplementary groups through Compose.
Socket group membership has host-root authority; mounting the socket read-only does not restrict API operations.

## Verify credentials

Run repository [doctor](health-and-diagnostics.md#repository-preflight) after placing or changing secrets.
Preflight checks configuration and prerequisites without a paid provider prompt; it cannot prove live provider authorization.
Verifying actual selected models needs a controlled Work Item: start a repository Workflow on a [Work Item for the test](../users/first-work-item.md) and inspect its Turn.
The separate [live-provider gate](../contributors/runtime-qualification.md#live-provider-smoke) is an opt-in source-checkout diagnostic.

## Rotation

For a GitHub App key, generate a new key, replace only that App's local PEM file, recreate the orchestrator, run preflight, and delete the old key after success.
Never rotate both App identities to the same key.

Webhook-secret rotation is not atomic across GitHub and the deployment.
Stop the orchestrator, change the remote and local secret during one maintenance window, recreate the orchestrator, and verify a real delivery before new work.

For provider credentials, replace the complete deployment bundle, recreate the orchestrator, run preflight, and verify every configured model with controlled work.
ChatGPT subscription rotation and account replacement instead use the [authentication commands](provider-authentication.md#sign-in).
After suspected repository compromise, rotate the complete provider bundle.
Securely remove superseded local and backup copies according to the operator's retention policy.

Configuration changes require recreation with the same Compose file set:

```sh
docker compose up -d --force-recreate orchestrator
```

Next: [Start Omnigrex](installation.md#6-start-omnigrex).
