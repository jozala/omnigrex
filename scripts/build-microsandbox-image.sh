#!/bin/sh
# Build a target of Dockerfile.microsandbox: build-microsandbox-image.sh TARGET TAG
# OMNIGREX_MICROSANDBOX_AGENTD names a directory with an agentd compiled from the same sources, which saves compiling it.
set -eu
if [ -n "${OMNIGREX_MICROSANDBOX_AGENTD:-}" ]; then
  test -x "$OMNIGREX_MICROSANDBOX_AGENTD/agentd"
  exec docker build --file Dockerfile.microsandbox --build-context "agentd=$OMNIGREX_MICROSANDBOX_AGENTD" --target "$1" --tag "$2" .
fi
exec docker build --file Dockerfile.microsandbox --target "$1" --tag "$2" .
