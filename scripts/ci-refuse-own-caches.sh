#!/bin/sh
# Fails when a branch of the Pull Request holds a GitHub Actions cache.
# GitHub searches those branches before main, so the cache that was just restored could come from the Pull Request itself.
# Run this after the restore: a cache that is saved later cannot have been restored.
set -eu
set -- "$GITHUB_REF"
# The head branch of a fork is in another repository, whose caches this run cannot read.
if [ "$HEAD_REPOSITORY" = "$GITHUB_REPOSITORY" ]; then set -- "$@" "refs/heads/$GITHUB_HEAD_REF"; fi
if [ "$GITHUB_BASE_REF" != main ]; then set -- "$@" "refs/heads/$GITHUB_BASE_REF"; fi
for ref in "$@"; do
  count="$(gh api --method GET "repos/$GITHUB_REPOSITORY/actions/caches" --raw-field ref="$ref" --jq .total_count)"
  if [ "$count" != 0 ]; then
    printf 'Only main may save caches, but %s holds %s. Delete them and run CI again.\n' "$ref" "$count" >&2
    exit 1
  fi
done
