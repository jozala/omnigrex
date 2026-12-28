#!/bin/sh
# Explicit pre-adoption runtime qualification, never production admission.
set -eu
: "${OMNIGREX_PI_CANDIDATE_FILE:?provide the captured candidate record}"
: "${OMNIGREX_PI_BUNDLE_OUTPUT:?provide an empty output directory}"
test ! -e "$OMNIGREX_PI_BUNDLE_OUTPUT"
work="$(mktemp -d)"
container="omnigrex-pi-bundle-$(date +%s)-$$"
trap 'docker rm --force "$container" >/dev/null 2>&1 || true; rm -rf "$work"' EXIT HUP INT TERM
go run ./scripts/pi-bundle validate-candidate > "$work/candidate.json"
source_image="$(go run ./scripts/pi-bundle image)"
target_image="$(jq -er .image "$work/candidate.json")"
go run ./scripts/pi-bundle profile > "$work/source-profile.json"
sh "$(dirname "$0")/docker-pull.sh" --platform linux/amd64 "$source_image"
sh "$(dirname "$0")/docker-pull.sh" --platform linux/amd64 "$target_image"
version() {
  # Read the expected version without executing an unqualified image. The
  # integration gate still verifies the manifest/hash and actual locked SDK.
  rm -f "$work/package.json"
  docker create --name "$container" --network none --entrypoint /bin/true "$1" >/dev/null || return 1
  docker cp "$container:/opt/omnigrex/pi/package.json" "$work/package.json" || return 1
  docker rm "$container" >/dev/null
  if [ ! -f "$work/package.json" ] || [ -L "$work/package.json" ]; then return 1; fi
  jq -er '.dependencies["@earendil-works/pi-coding-agent"]' "$work/package.json"
}
source_version="$(version "$source_image")"
target_version="$(version "$target_image")"
OMNIGREX_PI_UPGRADE_SOURCE_IMAGE="$source_image" \
OMNIGREX_PI_UPGRADE_TARGET_IMAGE="$target_image" \
OMNIGREX_PI_UPGRADE_SOURCE_CONTRACT_FILE="$work/source-profile.json" \
OMNIGREX_PI_UPGRADE_SOURCE_VERSION="$source_version" \
OMNIGREX_PI_UPGRADE_TARGET_VERSION="$target_version" \
OMNIGREX_PI_UPGRADE_SELECTED_SOURCE=1 \
OMNIGREX_PI_UPGRADE_MODE=bundle \
OMNIGREX_PI_BUNDLE_CANDIDATE_FILE="$work/candidate.json" \
sh scripts/test-pi-upgrade.sh
# Success proves this exact image/inventory passed the resource, protocol,
# retained R1 continuation/replay/restore and independent fresh R2 Sessions.
# Cross-image Session migration is optional evidence, not an adoption gate.
mkdir "$OMNIGREX_PI_BUNDLE_OUTPUT"
cp "$work/candidate.json" "$OMNIGREX_PI_BUNDLE_OUTPUT/candidate.json"
