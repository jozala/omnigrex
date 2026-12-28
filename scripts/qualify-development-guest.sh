#!/bin/sh
# Check what only a microVM with the published development image can show. The
# repository's own suites run in other jobs of CI, not here.
set -eu
turn="$1"
busybox=docker.io/library/busybox@sha256:5cec3fc171c87218698e85a52af7087de727372aae264a787b8112901a5b0092
test "$(id -u):$(id -g)" = 10001:10001
docker info
docker compose version
docker buildx version
case "$GOPROXY" in file:///opt/omnigrex/go-proxy,*) ;; *) exit 1 ;; esac
# Keep compilation inside the normal Runtime Profile's bounded PID budget.
export GOMAXPROCS=2 GOFLAGS='-p=1 -modcacherw'
if [ "$turn" = 1 ]; then
  sh scripts/qualify-development-compose.sh
  GOPROXY=file:///opt/omnigrex/go-proxy go mod download
  mise run format-check
  mise run compose-check
  # The race detector, and tests that need the native guest disk to keep file modes.
  sh scripts/go-test.sh -race -count=1 ./internal/runtime/dirstate ./internal/workspace
else
  # A fresh VM can use the same Participant's cache without any module source.
  GOPROXY=off go mod download
  # Containers with a memory limit must still start after a nested build.
  printf 'FROM %s\nRUN true\n' "$busybox" | docker build --tag development-nested-build -
  # PostgreSQL, several containers at once within the PID budget, and retained state on the guest disk.
  if sh scripts/go-test.sh -p 1 -race -tags=integration -count=1 -timeout 10m -v \
    -run '^(TestExecutionOrphanCleanupPreservesLegitimateProfileReservation|TestRepositoryRuntimeContractIsCommittedAtomicallyAndImmutable|TestRetainedStateCollectionKeepsNeighborProtectedAndReadinessAvailable)$' ./internal/store; then
    :
  else
    status=$?
    for name in pids.current pids.max pids.events; do
      printf 'workload %s:\n' "$name" >&2
      cat "/sys/fs/cgroup/microsandbox-workload/$name" >&2 || true
    done
    exit "$status"
  fi
  docker run --detach --name development-background "$busybox" sleep 600
fi
