#!/bin/sh
# Check what only a microVM with the published development image can show. The
# repository's own suites run in other jobs of CI, not here.
set -eu
turn="$1"
busybox=docker.io/library/busybox@sha256:5cec3fc171c87218698e85a52af7087de727372aae264a787b8112901a5b0092
# A bare test fails without a word.
check() {
  "$@" || { echo "check failed: $*" >&2; exit 1; }
}
check test "$(id -u):$(id -g)" = 10001:10001
# Expected versions belong to the testing checkout, not an image manifest.
go_version="$(sed -n 's/^go = "\([0-9.]*\)"$/\1/p' mise.toml)"
node_version="$(sed -n 's/^node = "\([0-9.]*\)"$/\1/p' mise.toml)"
: "${go_version:?no exact go version in mise.toml}" "${node_version:?no exact node version in mise.toml}"
check test "$(command -v go)" = "/usr/local/share/mise/installs/go/$go_version/bin/go"
check test "$(command -v node)" = "/usr/local/share/mise/installs/node/$node_version/bin/node"
check test "$(go version)" = "go version go$go_version linux/amd64"
check test "$(node --version)" = "v$node_version"
check test "$(go env GOROOT)" = "/usr/local/share/mise/installs/go/$go_version"
# Repository activation must not replace the independently qualified Pi Node.
check test "$(/usr/local/bin/node --version)" = "$(jq -er .resources.node_version agent/pi/selected-bundle.json)"
for tool in go node; do
  check test ! -e "/home/omnigrex/.local/share/mise/installs/$tool"
done
# The mode of a symbolic link is always 0777 and protects nothing.
check test -z "$(find "/usr/local/share/mise/installs/go/$go_version" "/usr/local/share/mise/installs/node/$node_version" ! -type l -perm /222 -print -quit)"
docker info
docker compose version
docker buildx version
case "$GOPROXY" in file:///opt/omnigrex/go-proxy,*) ;; *) echo "unexpected GOPROXY: $GOPROXY" >&2; exit 1 ;; esac
# Keep compilation inside the normal Runtime Profile's bounded PID budget.
export GOMAXPROCS=2 GOFLAGS='-p=1 -modcacherw'
if [ "$turn" = 1 ]; then
  sh scripts/qualify-development-compose.sh
  GOPROXY=file:///opt/omnigrex/go-proxy go mod download
  mise run format-check
  mise run compose-check
  # The pinned browser must launch with only the published image's system libraries.
  mise run test-ui-browser-launch
  # Reuse that install to catch npm silently omitting platform dependencies.
  mise exec -- sh scripts/check-development-ui-install.sh
  # The race detector, and tests that need the native guest disk to keep file modes.
  sh scripts/go-test.sh -race -count=1 ./internal/runtime/dirstate ./internal/workspace
else
  # A fresh VM can use the same Participant's cache without any module source.
  GOPROXY=off go mod download
  # A step of a nested build reaches the network, and a container with a memory
  # limit still starts after the build (decision 0028).
  printf 'FROM %s\nRUN for try in 1 2 3; do wget -T 20 -O /dev/null http://deb.debian.org/debian/dists/bookworm/Release && exit; done; exit 1\n' "$busybox" |
    docker build --tag development-nested-build -
  docker run --rm --memory 64m development-nested-build sh -ec 'test "$(cat /sys/fs/cgroup/memory.max)" = 67108864'
  # PostgreSQL, several containers at once within the PID budget, and retained state on the guest disk.
  store_tests='TestExecutionOrphanCleanupPreservesLegitimateProfileReservation TestRepositoryRuntimeContractIsCommittedAtomicallyAndImmutable TestRetainedStateCollectionKeepsNeighborProtectedAndReadinessAvailable'
  store_log="$(mktemp)"
  status=0
  sh scripts/go-test.sh -p 1 -race -tags=integration -count=1 -timeout 5m -v \
    -run "^($(echo "$store_tests" | tr ' ' '|'))\$" ./internal/store > "$store_log" 2>&1 || status=$?
  cat "$store_log"
  # go test also succeeds when a name matches nothing or a test skips itself.
  for name in $store_tests; do
    grep -q "^--- PASS: $name " "$store_log" || { echo "$name did not pass" >&2; status=1; }
  done
  rm "$store_log"
  if [ "$status" -ne 0 ]; then
    for name in pids.current pids.max pids.events; do
      printf 'workload %s:\n' "$name" >&2
      cat "/sys/fs/cgroup/microsandbox-workload/$name" >&2 || true
    done
    exit "$status"
  fi
  docker run --detach --name development-background "$busybox" sleep 600
fi
