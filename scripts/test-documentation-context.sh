#!/bin/sh
# Check documentation links in the build context that qualification images test, with .dockerignore applied
# and docs/ added back, so a link to a path the context leaves out fails before development-qualification on main.
set -eu
golang="$(sed -n 's/^FROM \(golang:[^ ]*\) AS qualification-go$/\1/p' agent/environments/omnigrex/Dockerfile)"
if [ -z "$golang" ]; then
  echo 'Missing the qualification-go image in agent/environments/omnigrex/Dockerfile' >&2
  exit 1
fi
printf 'FROM %s\nWORKDIR /workspace\nCOPY . .\nCOPY --from=development-docs / docs/\nRUN go test -count=1 ./internal/documentation\n' "$golang" |
  docker build --file - --build-context development-docs=./docs --progress plain .
