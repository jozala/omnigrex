#!/bin/sh
set -eu
# Shared local/CI gate; keep the explicit formatting-method exceptions exact.
if [ "$#" -eq 0 ]; then set -- deadcode; fi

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
# harness of the store, store/testcoordinator is the test-only coordinator
# that drives the Pi gates on PostgreSQL, and the coordinator's
# repositorytest and repository/memory are the repository conformance suite
# and the memory repositories of the configurable scenario target. No
# production root imports them, so the analysis never loads them, but only
# while no production (non-test) source imports them; test-support packages
# may import each other.
test_support='github.com/jozala/omnigrex/internal/mcp/mcptest github.com/jozala/omnigrex/internal/turnexecution/memory github.com/jozala/omnigrex/internal/mcp/memoryledger github.com/jozala/omnigrex/internal/runtime/pi/fixture github.com/jozala/omnigrex/internal/scenario github.com/jozala/omnigrex/internal/store/postgrestest github.com/jozala/omnigrex/internal/store/testcoordinator github.com/jozala/omnigrex/internal/coordinator/repository/repositorytest github.com/jozala/omnigrex/internal/coordinator/repository/memory'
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

# Functions that production does not reach yet, because the slice that
# composes them into the production coordinator has not landed. Each is
# reached from the tests named in reserved_roots, which the second pass
# below proves, so nothing truly dead is exempt; an entry that production
# reaches, or that those tests do not reach, fails the gate. One entry per
# line: the slice that composes it, the file, then the reported function.
#
# V6, the clarification group: the clarification capabilities
# (internal/mcp/clarification) and the collaboration publication and
# rejection helpers they use (internal/collaboration). No production
# gateway serves a clarification tool until V6 composes the clarification
# group with its coordinator ports; until then the gateway fixtures
# (mcptest) and the test-only coordinator's Pi gates compose them.
reserved='V6 internal/collaboration/publication.go Publication.Publish
V6 internal/collaboration/publication.go Publication.Reconcile
V6 internal/collaboration/publication.go Publication.freeze
V6 internal/collaboration/request_validation.go IsRequestRejection
V6 internal/collaboration/results.go ResolutionRejectionResult
V6 internal/mcp/clarification/clarification.go ScopeOf
V6 internal/mcp/clarification/clarification.go Capabilities
V6 internal/mcp/clarification/clarification.go PublicationArtifacts
V6 internal/mcp/clarification/clarification.go WorkflowMutationMetadata
V6 internal/mcp/clarification/clarification.go recordTool.Definition
V6 internal/mcp/clarification/clarification.go recordTool.Execute
V6 internal/mcp/clarification/clarification.go workflowMutation.PlanMutation
V6 internal/mcp/clarification/clarification.go workflowMutation.RestoreMutationReplay
V6 internal/mcp/clarification/clarification.go requestTool.Definition
V6 internal/mcp/clarification/clarification.go requestTool.BindDefinition
V6 internal/mcp/clarification/clarification.go requestTool.PrepareArguments
V6 internal/mcp/clarification/clarification.go requestTool.PlanMutation
V6 internal/mcp/clarification/clarification.go requestTool.RestoreMutationReplay
V6 internal/mcp/clarification/clarification.go requestTool.ReservedArguments
V6 internal/mcp/clarification/clarification.go requestTool.FailureRecordMessage
V6 internal/mcp/clarification/clarification.go requestTool.Execute
V6 internal/mcp/clarification/clarification.go assessTool.Definition
V6 internal/mcp/clarification/clarification.go assessTool.Execute
V6 internal/mcp/clarification/clarification.go resolveTool.Definition
V6 internal/mcp/clarification/clarification.go resolveTool.Execute
V6 internal/mcp/clarification/reconcile.go recoveryOwner
V6 internal/mcp/clarification/reconcile.go RecoveryLedgerOf
V6 internal/mcp/clarification/reconcile.go found
V6 internal/mcp/clarification/reconcile.go unresolved
V6 internal/mcp/clarification/reconcile.go requestTool.ReconcileMutation
V6 internal/mcp/clarification/reconcile.go resolveTool.ReconcileMutation
V6 internal/mcp/clarification/reconcile.go assessTool.ReconcileMutation'
# The second pass roots: the MCP gateway tests, which compose the
# clarification group through mcptest, and the store's integration tests,
# whose Pi gates and collaboration tests drive it through the test-only
# coordinator.
reserved_roots='./internal/mcp ./internal/store'

if ! output="$("$@" $roots)"; then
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
remaining="$output"
while read -r slice file name; do
  if ! reported "$file" "$output" "$name"; then
    stale="$stale
production reaches reserved $file $name; remove it from the $slice reserved list"
  fi
  if reported "$file" "$rooted" "$name"; then
    stale="$stale
nothing reaches reserved $file $name from $reserved_roots; delete it"
  fi
  remaining="$(printf '%s\n' "$remaining" | awk -v file="$file" -v name="$name" '
    { split($1, location, ":"); if (!(location[1] == file && substr($0, index($0, ": unreachable func: ") + 20) == name)) print }')"
done <<EOF_RESERVED
$reserved
EOF_RESERVED
if [ -n "$stale" ]; then
  printf '%s\n' "$stale" | sed '/^$/d'
  exit 1
fi

unexpected="$(printf '%s\n' "$remaining" | grep -Ev '^(internal/turnexecution/execution_worker\.go:[0-9]+:[0-9]+: unreachable func: (ExecutionWorkerConfig|ExecutionWorker)\.(String|GoString))?$' || true)"
if [ -n "$unexpected" ]; then
  printf '%s\n' "$unexpected"
  exit 1
fi
