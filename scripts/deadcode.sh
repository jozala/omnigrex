#!/bin/sh
set -eu
# Shared pin for the opt-in mise task, CI, and the development image's Go proxy.
deadcode_version='v0.50.0'
# Keep the explicit formatting-method exceptions exact.
if [ "$#" -eq 0 ]; then
  set -- go run "golang.org/x/tools/cmd/deadcode@$deadcode_version"
fi

# The analysis roots at the production entry points only, so no test or
# test fixture keeps production code reachable: cmd/omnigrex is the
# orchestrator binary of the orchestrator image, cmd/omnigrex-environment is
# the environment binary of the Pi runtime image, and the scripts are the
# release and qualification tooling binaries that CI and the release
# workflows run (pi-bundle, release, publish-qualification-output,
# test-timings). Every other main package is test support.
roots='./cmd/omnigrex ./cmd/omnigrex-environment ./scripts/pi-bundle ./scripts/release ./scripts/publish-qualification-output ./scripts/test-timings'

# Test-support packages hold fixtures and bindings shared by several packages'
# tests: mcptest holds MCP fixtures, turnexecution/memory is the neutral
# memory binding of the Turn execution platform that the non-legacy test
# coordinator and the platform conformance suites run against, and
# mcp/memoryledger is its in-memory mutation ledger, runtime/pi/fixture is
# the MCP gateway fixture binary of the Pi diagnostic image, the scenario
# tree is the phase-two scenario driver with its fake GitHub, scripted
# agent, and targets, store/postgrestest is the PostgreSQL integration
# harness of the store, and the coordinator's repositorytest and
# repository/memory are the repository conformance suite and the memory
# repositories of the configurable scenario target, and
# runtime/imagetest provisions registry images for integration tests only. No
# production root imports them, so the analysis never loads them, but only
# while no production (non-test) source imports them; test-support packages
# may import each other.
test_support='github.com/jozala/omnigrex/internal/runtime/imagetest github.com/jozala/omnigrex/internal/mcp/mcptest github.com/jozala/omnigrex/internal/turnexecution/memory github.com/jozala/omnigrex/internal/mcp/memoryledger github.com/jozala/omnigrex/internal/runtime/pi/fixture github.com/jozala/omnigrex/internal/scenario github.com/jozala/omnigrex/internal/store/postgrestest github.com/jozala/omnigrex/internal/coordinator/repository/repositorytest github.com/jozala/omnigrex/internal/coordinator/repository/memory'
importers="$(go list -f '{{.ImportPath}}{{range .Imports}} {{.}}{{end}}' ./... | awk -v roots="$test_support" '
  BEGIN { count = split(roots, root, " ") }
  function supporting(path,    r) { for (r = 1; r <= count; r++) if (path == root[r] || index(path, root[r] "/") == 1) return 1; return 0 }
  !supporting($1) { for (i = 2; i <= NF; i++) if (supporting($i)) print $1 " imports " $i }')"
if [ -n "$importers" ]; then
  printf 'production source imports test-support packages:\n%s\n' "$importers"
  exit 1
fi

# deadcode loads only the packages that the roots import, so every other
# package with non-test source must be test support: an orphan package, or
# a main package that is neither a root nor test support, would otherwise
# escape the analysis.
orphans="$(go list -f '{{if .GoFiles}}{{.ImportPath}}{{end}}' ./... | awk -v reached="$(go list -deps $roots | tr '\n' ' ')" -v roots="$test_support" '
  BEGIN { total = split(reached, path, " "); for (p = 1; p <= total; p++) loaded[path[p]] = 1; count = split(roots, root, " ") }
  function supporting(name,    r) { for (r = 1; r <= count; r++) if (name == root[r] || index(name, root[r] "/") == 1) return 1; return 0 }
  $1 != "" && !loaded[$1] && !supporting($1) { print $1 }')"
if [ -n "$orphans" ]; then
  printf 'packages that no production root reaches and that are not test support:\n%s\n' "$orphans"
  exit 1
fi

# The normal local gate needs only the package graph, not function analysis.
if [ "$#" -eq 1 ] && [ "$1" = --packages-only ]; then exit 0; fi

if ! output="$("$@" $roots)"; then
  exit 1
fi

unexpected="$(printf '%s\n' "$output" | grep -Ev '^(internal/turnexecution/execution_worker\.go:[0-9]+:[0-9]+: unreachable func: (ExecutionWorkerConfig|ExecutionWorker)\.(String|GoString))?$' || true)"
if [ -n "$unexpected" ]; then
  printf '%s\n' "$unexpected"
  exit 1
fi
