#!/bin/sh
# Release gate (T07). Exit 0 means that every local gate passed; it does not
# create a tag, and it cannot prove remote-device, public-network or capacity
# claims. No test failure is tolerated: the media tests need a machine on which
# UDP works. The human checklist is docs/archive/release-checklist-17.8.md.
set -eu
cd "$(dirname "$0")/.."
export PATH="$PATH:$HOME/go/bin"
LOGS="$(mktemp -d)"
FAIL=0
check() { # check <name> <command...>
  name="$1"; shift
  log="$LOGS/$(printf '%s' "$name" | tr -c 'A-Za-z0-9\n' '-').log"
  if "$@" >"$log" 2>&1; then echo "PASS: $name"; else echo "FAIL: $name (see $log)"; FAIL=1; fi
}
check "gofmt" sh -c 'test -z "$(gofmt -l .)"'
check "go vet" go vet ./...
check "vulnerability scan" sh scripts/vuln-scan.sh
check "leak scan" sh scripts/leak-scan.sh .
check "source manifest" python3 scripts/source-manifest.py --check
check "architecture atlas" python3 scripts/atlas-coverage.py
check "deployment contract" python3 deploy/test_deployment_contract.py
check "leak scan tests" python3 scripts/test_leak_scan.py
check "Hami Live" npm run -s --prefix examples/android/hami-live check
check "benchmark preregistration" test -f docs/benchmark-preregistration.json
check "changelog, licence and notice" test -f CHANGELOG.md -a -f LICENSE -a -f NOTICE
check "browser SDK tests" node --test sdk/web/hami.test.js sdk/web/livestate.test.js \
  sdk/web/hami-direct.test.js sdk/web/peertree.test.js sdk/web/index.test.js
check "browser SDK types" npm run -s test:types
check "Go tests" go test -count=1 ./...
check "Go tests with race detection" go test -race -count=1 ./...
if [ "$FAIL" -ne 0 ]; then
  echo "RELEASE CHECK: BLOCKED (logs in $LOGS)"
  exit 1
fi
rm -rf "$LOGS"
echo "RELEASE CHECK: ALL LOCAL GATES PASS"
