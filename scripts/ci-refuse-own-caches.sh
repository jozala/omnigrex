#!/bin/sh
# Fails when one of the given refs, other than main, holds a GitHub Actions cache.
# GitHub searches the caches of a Pull Request's own refs before those of main, so such a cache could hide a failure.
set -eu
for ref in "$@"; do
  if [ "$ref" = refs/heads/main ]; then continue; fi
  count="$(gh api --method GET "repos/$GITHUB_REPOSITORY/actions/caches" --raw-field ref="$ref" --jq .total_count)"
  if [ "$count" != 0 ]; then
    printf '%s holds %s caches; delete them with: gh cache delete --all --ref %s\n' "$ref" "$count" "$ref" >&2
    exit 1
  fi
done
