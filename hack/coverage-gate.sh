#!/usr/bin/env bash
#
# Coverage gate for the three packages the plan of record pins at 60%:
#
#   internal/protocol  internal/data  internal/persistence
#
# Run it from the repository root. Pass the threshold as the first argument
# (default 60). It must run in the same environment as the integration job:
# persistence repository tests need GOATHENA_TEST_DSN (and the schema applied
# by `goathena migrate`) or they skip and report low coverage.

set -euo pipefail

threshold="${1:-60}"
packages=(
  ./internal/protocol
  ./internal/data
  ./internal/persistence
)

failed=0
for pkg in "${packages[@]}"; do
  # `go test` prints one "coverage: X.Y% of statements" line per tested
  # package on success; a test failure or build error must fail the gate
  # outright, not be read as a low number.
  out="$(go test -cover "$pkg" 2>&1)" || {
    echo "coverage gate: go test failed for $pkg" >&2
    echo "$out" >&2
    exit 1
  }
  pct="$(printf '%s\n' "$out" | sed -n 's/.*coverage: \([0-9.]*\)% of statements.*/\1/p' | tail -n 1)"
  if [ -z "$pct" ]; then
    echo "coverage gate: no coverage percentage reported for $pkg" >&2
    echo "$out" >&2
    exit 1
  fi
  # Compare with awk: bash arithmetic is integer-only.
  if awk -v p="$pct" -v t="$threshold" \
    'BEGIN { exit !(p+0 < t+0) }'; then
    echo "FAIL $pkg: coverage ${pct}% is below the ${threshold}% threshold" >&2
    failed=1
  else
    echo "ok   $pkg: coverage ${pct}% (threshold ${threshold}%)"
  fi
done

if [ "$failed" -ne 0 ]; then
  exit 1
fi
