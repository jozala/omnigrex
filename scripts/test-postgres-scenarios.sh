#!/bin/sh
set -eu
# Run the Workflow scenarios on PostgreSQL, or one half of them on each of two
# machines. The halves are a pattern and everything that it does not match, so
# every test is in exactly one. The in-memory runs of the scenarios are skipped,
# because the unit tests run all of them.
half="${1:-all}"
[ "$#" -eq 0 ] || shift
memory='^memory(#[0-9]+)?$'
# Shallowest first: Go takes the first alternative that matches a name so far,
# and does not skip a name that only begins to match it.
skip="/$memory|//$memory|///$memory|////$memory|/////$memory"
first='^Test[A-C]'
case "$half" in
  all) set -- -skip "$skip" "$@" ;;
  first) set -- -run "$first" -skip "$skip" "$@" ;;
  rest) set -- -skip "$first|$skip" "$@" ;;
  *) echo "usage: $0 [all|first|rest] [go test arguments]" >&2; exit 2 ;;
esac
exec sh "$(dirname "$0")/go-test.sh" -parallel 8 -race -tags=integration -timeout 30m "$@" ./internal/scenario/configurabletarget
