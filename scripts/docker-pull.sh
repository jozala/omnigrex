#!/bin/sh
# docker pull, tried again when the registry fails for a moment.
set -eu
for delay in 5 20; do
  if docker pull "$@"; then exit; fi
  printf 'docker pull failed, trying again in %s seconds\n' "$delay" >&2
  sleep "$delay"
done
exec docker pull "$@"
