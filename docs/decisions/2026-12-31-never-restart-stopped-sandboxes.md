---
status: Accepted; amends 0043
date: 2026-12-31
decision-makers: [Work Item owner, Implementation agent]
---
# Upgrade to Microsandbox 0.8.7 and never restart a stopped sandbox

## Context

Work Item #456 selects Microsandbox 0.8.7 instead of the 0.7.11 of decision 0043.
SDK 0.8 has no `Connect`, which refused a sandbox that was not running.
Instead, running a command in a stopped sandbox starts that sandbox again.
Omnigrex must not do that: a stopped microVM is evidence about the workspace, and nothing would own the new run.
Checking the status first leaves a gap, because the sandbox can stop between the check and the command.
Upstream has [an open request](https://github.com/superradcompany/microsandbox/issues/2436) for a handle that never starts a sandbox.

## Decision

Move the SDK, runtime image, firmware, and patched `agentd` to 0.8.7 together, under the rules of decision 0043.

Check that the sandbox is running before every command, and refuse the command otherwise.
Release the handle of a command with `Close` and never with `Detach`.
Refuse to remove an active sandbox, because `Destroy` of SDK 0.8 would also stop it.

## Rationale

The check covers every case except a stop in the moment before the command.
In that case the SDK gives the new run to the handle that started it, and closing the handle stops the run.
`Detach` would give up that ownership and leave the microVM running.
The Agent also cannot start in such a run, because its launch file is in a temporary file system that the stop discards.
Dispatch, stop, and cleanup of one Turn already exclude each other through the journal lock, so only a microVM that ends by itself can reach the gap.

The raw agent protocol of the SDK never starts a sandbox, but Omnigrex would have to implement and maintain that protocol.
Ephemeral sandboxes cannot start again either, but they delete the logs and the stop evidence that Omnigrex keeps.
0.7.16 keeps `Connect`, but has the same catalog migrations and lacks the fixes for two crashes of the Go process.
One of them, SIGPIPE while a sandbox stops, did not occur on 0.7.11 in repeated attempts through this adapter, so the fix is a precaution and has no test here.

## Consequences

`TestNativeStoppedSandboxStaysStopped` checks the refusal and also provokes the gap on purpose.
A later upgrade must run it again, and should use an upstream handle that never starts a sandbox once there is one.
The 0.7.11 runtime refuses the upgraded catalog, so going back needs the archive of the native home.
The guest kernel needs a CPU with AVX2.

## Links

- [Work Item #456](https://github.com/jozala/omnigrex/issues/456).
- [Coordinated upgrades](0043-coordinate-microsandbox-catalog-upgrades.md).
- [Domain parent cgroups](0028-keep-a-domain-parent-for-nested-containers.md).
- [Archive of the native home](../operators/upgrades.md#microsandbox-version-change).
