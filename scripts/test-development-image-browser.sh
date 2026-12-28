#!/bin/sh
set -eu
image="${OMNIGREX_DEVELOPMENT_IMAGE:-omnigrex/development:dev}"
browser_image="${OMNIGREX_DEVELOPMENT_BROWSER_IMAGE:-omnigrex/development-browser:dev}"
docker build --platform linux/amd64 --file agent/environments/omnigrex/Dockerfile \
  --target browser-qualification --build-arg "OMNIGREX_DEVELOPMENT_IMAGE=$image" --tag "$browser_image" .
# Browser download is a build step; launching and rendering need no network,
# root privileges, host Docker socket, or additional system packages.
docker run --rm --platform linux/amd64 --network none \
  --cpus 2 --memory 1g --pids-limit 128 "$browser_image"
