#!/bin/sh
set -eu
# Shared local/CI gate; keep the explicit formatting-method exceptions exact.
if [ "$#" -eq 0 ]; then set -- deadcode; fi

# Test-support packages hold fixtures shared by several packages' tests.
# deadcode does not analyze tests, so their declarations are exempt, but only
# while no production (non-test) source imports them.
test_support='github.com/jozala/omnigrex/internal/mcp/mcptest'
importers="$(go list -f '{{.ImportPath}}{{range .Imports}} {{.}}{{end}}' ./... | awk -v pkg="$test_support" '{ for (i = 2; i <= NF; i++) if ($i == pkg) print $1 }')"
if [ -n "$importers" ]; then
  printf 'production source imports test-support package %s:\n%s\n' "$test_support" "$importers"
  exit 1
fi

if ! output="$("$@" ./...)"; then
  exit 1
fi

unexpected="$(printf '%s\n' "$output" | grep -Ev '^(internal/mcp/mcptest/[a-z_]+\.go:[0-9]+:[0-9]+: unreachable func: .+|internal/turnexecution/execution_worker\.go:[0-9]+:[0-9]+: unreachable func: (ExecutionWorkerConfig|ExecutionWorker)\.(String|GoString)|internal/agentturn/outcome_reconciler\.go:[0-9]+:[0-9]+: unreachable func: OutcomeReconcilerConfig\.(String|GoString))$' || true)"
if [ -n "$unexpected" ]; then
  printf '%s\n' "$unexpected"
  exit 1
fi
