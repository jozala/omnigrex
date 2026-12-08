#!/bin/sh
set -eu
# Shared local/CI gate; keep the explicit formatting-method exceptions exact.
if [ "$#" -eq 0 ]; then set -- deadcode; fi

# Test-support packages hold fixtures and bindings shared by several packages'
# tests: mcptest holds MCP fixtures, turnexecution/memory is the neutral
# memory binding of the Turn execution platform that the non-legacy test
# coordinator and the platform conformance suites run against, and the
# scenario tree is the phase-two scenario driver with its fake GitHub,
# scripted agent, and targets, store/postgrestest is the PostgreSQL
# integration harness of the store and the legacy scenario target, and the
# coordinator's repositorytest and repository/memory are the repository
# conformance suite and the memory repositories of the configurable scenario
# target. deadcode does not analyze tests, so their declarations are exempt,
# but only while no production (non-test) source imports them; test-support
# packages may import each other.
test_support='github.com/jozala/omnigrex/internal/mcp/mcptest github.com/jozala/omnigrex/internal/turnexecution/memory github.com/jozala/omnigrex/internal/scenario github.com/jozala/omnigrex/internal/store/postgrestest github.com/jozala/omnigrex/internal/coordinator/repository/repositorytest github.com/jozala/omnigrex/internal/coordinator/repository/memory'
importers="$(go list -f '{{.ImportPath}}{{range .Imports}} {{.}}{{end}}' ./... | awk -v roots="$test_support" '
  BEGIN { count = split(roots, root, " ") }
  function supporting(path,    r) { for (r = 1; r <= count; r++) if (path == root[r] || index(path, root[r] "/") == 1) return 1; return 0 }
  !supporting($1) { for (i = 2; i <= NF; i++) if (supporting($i)) print $1 " imports " $i }')"
if [ -n "$importers" ]; then
  printf 'production source imports test-support packages:\n%s\n' "$importers"
  exit 1
fi

if ! output="$("$@" ./...)"; then
  exit 1
fi

# The configurable coordinator is not wired into cmd/omnigrex until it
# replaces the legacy coordinator, so the application reaches none of it.
# Until then its production packages must be reachable from the
# configurable scenario target instead: the second pass roots the analysis
# at that target's tests and reports only the coordinator tree. The one
# exception is definition.Schema, the published JSON Schema of the
# Definition format, which no caller serves before the composition root does.
# deadcode loads only the packages the target's tests import, so every
# production package of the coordinator tree must be among them first: an
# orphan package would otherwise escape both passes.
orphans="$(go list -deps -test ./internal/scenario/configurabletarget | awk -v packages="$(go list ./internal/coordinator/... | tr '\n' ' ')" -v roots="$test_support" '
  { reached[$1] = 1 }
  END {
    count = split(roots, root, " "); total = split(packages, package, " ")
    for (p = 1; p <= total; p++) {
      exempt = 0
      for (r = 1; r <= count; r++) if (package[p] == root[r] || index(package[p], root[r] "/") == 1) exempt = 1
      if (!exempt && !reached[package[p]]) print package[p]
    }
  }')"
if [ -n "$orphans" ]; then
  printf 'coordinator packages the configurable scenario target does not reach:\n%s\n' "$orphans"
  exit 1
fi
if ! coordinator="$("$@" -test -filter '^github.com/jozala/omnigrex/internal/coordinator($|/)' ./internal/scenario/configurabletarget)"; then
  exit 1
fi
unexpected="$(printf '%s\n' "$coordinator" | grep -Ev '^(internal/coordinator/definition/schema\.go:[0-9]+:[0-9]+: unreachable func: Schema)?$' || true)"
if [ -n "$unexpected" ]; then
  printf '%s\n' "$unexpected"
  exit 1
fi

unexpected="$(printf '%s\n' "$output" | grep -Ev '^((internal/mcp/mcptest|internal/turnexecution/memory|internal/store/postgrestest|internal/scenario(/[a-z_]+)?|internal/coordinator(/[a-z_]+)*)/[a-z_]+\.go:[0-9]+:[0-9]+: unreachable func: .+|internal/turnexecution/execution_worker\.go:[0-9]+:[0-9]+: unreachable func: (ExecutionWorkerConfig|ExecutionWorker)\.(String|GoString)|internal/agentturn/outcome_reconciler\.go:[0-9]+:[0-9]+: unreachable func: OutcomeReconcilerConfig\.(String|GoString))$' || true)"
if [ -n "$unexpected" ]; then
  printf '%s\n' "$unexpected"
  exit 1
fi
