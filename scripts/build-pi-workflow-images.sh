#!/bin/sh
# Build the images of test-pi-workflow.sh, which also runs this script. Building them earlier saves it that time.
set -eu
backend="${OMNIGREX_PI_BACKEND:-docker}"
selected="$(go run ./scripts/pi-bundle image)"
sh "$(dirname "$0")/docker-pull.sh" --platform linux/amd64 "$selected"
docker build --quiet --platform linux/amd64 --file agent/pi/Dockerfile --build-arg "OMNIGREX_SELECTED_PI=$selected" --target selected-workflow-fixture --tag omnigrex/pi-workflow:step12 .
if [ "$backend" = microsandbox ]; then
  : "${OMNIGREX_MICROSANDBOX_KVM_GID:?set the approved Docker host KVM group}"
  sh scripts/build-microsandbox-image.sh pi-workflow-qualification omnigrex/pi-workflow-qualification:step12
else
  docker build --quiet --file Dockerfile.pi-qualification --tag omnigrex/pi-workflow-qualification:step12 .
fi
