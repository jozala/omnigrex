#!/bin/sh
# Decide whether a Pull Request needs code qualification, or changes only documentation and website sources.
# Every other event, an empty change, and any path outside that set need code qualification.
set -eu

# Website sources are qualified by the Website workflow, which builds every change under website/.
# Go files stay code wherever they are: only docker-check runs gofmt, vet, and the dead-code gate.
# The Website workflow and its change detector stay code, so a website Pull Request cannot weaken the Website workflow's change detection.
# A Pull Request that edits this script or ci.yaml also gets full qualification; review is the guard against changing either.
non_code() {
  case "$1" in
    *.go) return 1 ;;
    website/scripts/changes.mjs | website/scripts/publication.mjs) return 1 ;;
    THIRD_PARTY_NOTICES.md) return 1 ;; # Shipped in the orchestrator image.
    docs/*.md | docs/*.png | docs/*.jpg | docs/*.jpeg | docs/*.gif | docs/*.webp | docs/*.avif | docs/*.svg) return 0 ;;
    website/*) return 0 ;;
    */*) return 1 ;;
    *.md) return 0 ;;
    *) return 1 ;;
  esac
}

code_qualification=required
if [ "${GITHUB_EVENT_NAME:-}" = pull_request ]; then
  # A pull_request checkout is the merge commit; its first parent is the base it merges into.
  # Refuse anything else, since diffing a single commit could hide earlier code changes.
  if ! git rev-parse --verify --quiet 'HEAD^2' >/dev/null; then
    echo 'Expected the Pull Request merge commit checked out with both parents' >&2
    exit 1
  fi
  # Without renames, a move out of a code path still lists that path.
  files="$(git diff --name-only --no-renames 'HEAD^1' HEAD --)"
  if [ -n "$files" ]; then
    code_qualification=not-required
    while IFS= read -r file; do
      if ! non_code "$file"; then
        code_qualification=required
        break
      fi
    done <<EOF
$files
EOF
  fi
fi

echo "code_qualification=$code_qualification" >> "$GITHUB_OUTPUT"
if [ "$code_qualification" = required ]; then
  echo 'Code or configuration may have changed; run full qualification.'
else
  echo 'Only documentation or website sources changed; run the non-code qualification instead.'
fi
