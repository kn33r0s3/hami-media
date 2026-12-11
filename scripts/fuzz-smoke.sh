#!/bin/sh
# Fixed-time smoke run for every Go fuzz target in the repository.
# Usage: sh scripts/fuzz-smoke.sh [seconds-per-target, default 60]
set -eu
cd "$(dirname "$0")/.."
GO="${GO:-go}"
SECS="${1:-60}"
case "$SECS" in
  ''|*[!0-9]*)
    echo "fuzz-smoke: seconds-per-target must be a positive integer" >&2
    exit 2
    ;;
esac
if [ "$SECS" -lt 1 ]; then
  echo "fuzz-smoke: seconds-per-target must be a positive integer" >&2
  exit 2
fi

targets="$(grep -rH --include='*_test.go' '^func Fuzz' . | sed -E 's#^([^:]+):func ([^(]+).*$#\1 \2#' | sort -u)"
if [ -z "$targets" ]; then
  echo "fuzz-smoke: no Go fuzz targets found" >&2
  exit 1
fi

log="$(mktemp)"
echo "fuzz-smoke: go=$GO fuzztime=${SECS}s per target"
printf '%s\n' "$targets" | while IFS=' ' read -r source target; do
  package="$(dirname "$source")"
  echo "--- $package/$target (${SECS}s) ---"
  if "$GO" test -run='^$' -fuzz="^${target}$" -fuzztime="${SECS}s" "$package" > "$log" 2>&1; then
    tail -n 5 "$log"
  else
    status=$?
    cat "$log" >&2
    rm -f "$log"
    exit "$status"
  fi
done
rm -f "$log"
echo "fuzz-smoke: all targets finished with no crash"
