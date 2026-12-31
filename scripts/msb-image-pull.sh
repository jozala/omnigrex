#!/bin/sh
# Test provisioning only. Run INSIDE the deployment container so timeout kills
# msb itself, not just the host-side Compose client (which leaves a pull alive).
set -eu
umask 077
output="$(mktemp)"
trap 'rm -f "$output"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
attempt=1
while :; do
  started="$(date +%s)"
  status=0
  timeout --kill-after=2s 120s msb image pull "$@" >"$output" 2>&1 || status=$?
  if [ "$status" -eq 0 ]; then exit 0; fi
  elapsed="$(( $(date +%s) - started ))"
  timed_out=false
  case "$status" in 124|137) timed_out=true ;; esac
  printf 'msb image pull attempt %s/3 failed: exit status %s, timeout=%s, elapsed=%ss\n' "$attempt" "$status" "$timed_out" "$elapsed" >&2
  # Redact complete URLs BEFORE taking a bounded tail, so even a long signed
  # query cannot be cut away from its URL prefix and escape sanitization.
  sed -E 's#https?://[^[:space:]<>"\x27]+#[URL redacted]#gI' "$output" | tail -c 4096 >&2
  printf '\n' >&2
  case "$attempt" in 1) delay=5 ;; 2) delay=20 ;; *) exit "$status" ;; esac
  printf 'msb image pull retry in %ss\n' "$delay" >&2
  sleep "$delay"
  attempt=$((attempt + 1))
done
