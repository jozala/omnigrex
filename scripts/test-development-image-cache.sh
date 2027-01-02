#!/bin/sh
set -eu
image="${OMNIGREX_DEVELOPMENT_IMAGE:-omnigrex/development:dev}"
cache_image="${OMNIGREX_DEVELOPMENT_CACHE_IMAGE:-omnigrex/development-cache:dev}"
docker build --platform linux/amd64 --file agent/environments/omnigrex/Dockerfile \
  --target cache-qualification --build-arg "OMNIGREX_DEVELOPMENT_IMAGE=$image" --tag "$cache_image" .
# Expectations come from the testing checkout, not the image being qualified.
go_version="$(sed -n 's/^go = "\([0-9.]*\)"$/\1/p' mise.toml)"
node_version="$(sed -n 's/^node = "\([0-9.]*\)"$/\1/p' mise.toml)"
test -n "$go_version" && test -n "$node_version"
docker run --rm --platform linux/amd64 --network none --read-only \
  --tmpfs /tmp:rw,exec,nosuid,nodev,size=1g,mode=1777 \
  --tmpfs /workspace:rw,exec,nosuid,nodev,size=16m,uid=10001,gid=10001 \
  --tmpfs /home/omnigrex/.local/share/mise:rw,exec,nosuid,nodev,size=128m,uid=10001,gid=10001 \
  --env OMNIGREX_EXPECT_GO="$go_version" --env OMNIGREX_EXPECT_NODE="$node_version" \
  --env OMNIGREX_DEVELOPMENT_CACHE_TEST=1 "$cache_image"
