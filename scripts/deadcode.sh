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
# integration harness of the store, and store/testcoordinator is the
# test-only coordinator that drives the Pi gates on PostgreSQL. deadcode
# does not analyze tests, so their declarations are exempt, but only while
# no production (non-test) source imports them; test-support packages may
# import each other.
test_support='github.com/jozala/omnigrex/internal/mcp/mcptest github.com/jozala/omnigrex/internal/turnexecution/memory github.com/jozala/omnigrex/internal/scenario github.com/jozala/omnigrex/internal/store/postgrestest github.com/jozala/omnigrex/internal/store/testcoordinator'
importers="$(go list -f '{{.ImportPath}}{{range .Imports}} {{.}}{{end}}' ./... | awk -v roots="$test_support" '
  BEGIN { count = split(roots, root, " ") }
  function supporting(path,    r) { for (r = 1; r <= count; r++) if (path == root[r] || index(path, root[r] "/") == 1) return 1; return 0 }
  !supporting($1) { for (i = 2; i <= NF; i++) if (supporting($i)) print $1 " imports " $i }')"
if [ -n "$importers" ]; then
  printf 'production source imports test-support packages:\n%s\n' "$importers"
  exit 1
fi

# Surviving platform functions that production does not reach while the
# inert coordinator is composed. Each is reached by production when the V1
# PostgreSQL part wires the configurable coordinator; until then the second
# pass below proves that the test-only coordinator and the Pi gates reach
# every entry, so nothing truly dead is exempt, and an entry that production
# reaches again, or that nothing reaches, fails the gate. One entry per line:
# file, then the reported function.
reserved='internal/agentprofile/loader.go Snapshot.TurnConfiguration
internal/agentprofile/loader.go Snapshot.SelectRole
internal/agentprofile/profile.go Profile.MaxSteps
internal/agentprofile/profile.go Profile.ContentSHA256
internal/agentprofile/profile.go Profile.ContentHash
internal/agentprofile/profile.go Profile.CanonicalJSON
internal/mcp/github/reconciler.go RecoveryGrant
internal/mcp/github/recovery.go ValidRecovery
internal/stepbudget/budget.go Resolve'
# The second pass roots: the Pi gates and the platform conformance suite in
# the store's integration tests, which drive internal/store/testcoordinator.
reserved_roots='./internal/store/'

if ! output="$("$@" ./...)"; then
  exit 1
fi
if ! rooted="$("$@" -test -tags integration -filter 'github.com/jozala/omnigrex/internal/' $reserved_roots)"; then
  exit 1
fi

reported() {
  printf '%s\n' "$2" | awk -v file="$1" -v name="$3" '
    { split($1, location, ":"); if (location[1] == file && $0 ~ ": unreachable func: " && substr($0, index($0, ": unreachable func: ") + 20) == name) found = 1 }
    END { exit found ? 0 : 1 }'
}
stale=''
reserved_output="$output"
while read -r file name; do
  if ! reported "$file" "$output" "$name"; then
    stale="$stale
production reaches reserved $file $name; remove it from the reserved list"
  fi
  if reported "$file" "$rooted" "$name"; then
    stale="$stale
nothing reaches reserved $file $name from $reserved_roots; delete it"
  fi
  reserved_output="$(printf '%s\n' "$reserved_output" | awk -v file="$file" -v name="$name" '
    { split($1, location, ":"); if (!(location[1] == file && substr($0, index($0, ": unreachable func: ") + 20) == name)) print }')"
done <<EOF_RESERVED
$reserved
EOF_RESERVED
if [ -n "$stale" ]; then
  printf '%s\n' "$stale" | sed '/^$/d'
  exit 1
fi
output="$reserved_output"

unexpected="$(printf '%s\n' "$output" | grep -Ev '^((internal/mcp/mcptest|internal/turnexecution/memory|internal/store/postgrestest|internal/store/testcoordinator|internal/scenario(/[a-z_]+)?)/[a-z_]+\.go:[0-9]+:[0-9]+: unreachable func: .+|internal/turnexecution/execution_worker\.go:[0-9]+:[0-9]+: unreachable func: (ExecutionWorkerConfig|ExecutionWorker)\.(String|GoString))$' || true)"
if [ -n "$unexpected" ]; then
  printf '%s\n' "$unexpected"
  exit 1
fi
