#!/bin/sh
# Unpack what the newest CI run on main uploaded for Pull Requests: ci-reuse-from-main.sh ARTIFACT DIRECTORY
# GitHub records which run made an artifact, so a Pull Request cannot supply its own. It does not record that for a cache.
# Without such an artifact, the job builds everything from scratch.
set -eu
directory="$(mktemp -d)"
trap 'rm -rf "$directory"' EXIT HUP INT TERM
if ! gh api --method GET "repos/$GITHUB_REPOSITORY/actions/artifacts" --raw-field name="$1" --raw-field per_page=100 > "$directory/list"; then
  echo "GitHub did not list the artifacts, so nothing is reused."; exit
fi
newest="$(jq -r '[.artifacts[] | select((.expired | not) and .workflow_run.head_branch == "main" and .workflow_run.head_repository_id == .workflow_run.repository_id)] | max_by(.created_at) // empty | "\(.id) \(.workflow_run.head_sha)"' "$directory/list")"
if [ -z "$newest" ]; then echo "No run on main has uploaded $1, so nothing is reused."; exit; fi
id="${newest% *}" commit="${newest#* }"
# GitHub also calls a tag named main the head branch of its run, so the commit must be on the branch.
if [ "$(gh api "repos/$GITHUB_REPOSITORY/compare/$commit...heads/main" --jq .behind_by)" != 0 ]; then
  echo "GitHub did not confirm that $commit is on main, so nothing is reused."; exit
fi
if ! gh api "repos/$GITHUB_REPOSITORY/actions/artifacts/$id/zip" > "$directory/artifact.zip"; then
  echo "GitHub did not deliver artifact $id, so nothing is reused."; exit
fi
unzip -q "$directory/artifact.zip" -d "$directory/content"
tar -C "$2" -xf "$directory"/content/*.tar
echo "Reused artifact $id from main."
