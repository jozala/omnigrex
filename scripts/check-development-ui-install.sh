#!/bin/sh
# Validate the installation already made by the microVM browser-launch smoke.
set -eu
cd ui
cache=/home/omnigrex/.local/share/omnigrex-tool-data/assignment/npm-cache
test "$(npm config get cache)" = "$cache"
test -d "$cache/_cacache"
test ! -e /tmp/.npm
# npm ci may succeed even when a platform optional dependency was not installed.
npm ls --all > /dev/null
npm ls @biomejs/cli-linux-x64 --all
node --input-type=module <<'JS'
import { readFileSync } from 'node:fs';
const path = 'node_modules/@biomejs/cli-linux-x64';
const lock = JSON.parse(readFileSync('package-lock.json'));
const installed = JSON.parse(readFileSync(`${path}/package.json`));
if (installed.version !== lock.packages[path].version) {
  throw new Error('Biome platform package differs from lockfile');
}
JS
node_modules/.bin/biome --version
