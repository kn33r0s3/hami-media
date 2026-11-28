#!/bin/sh
# Job 17.8 — Release checklist enforcement.
# A tag cannot be created until: tests pass (except the 6 known VM
# sandbox UDP failures), gofmt + go vet are clean, the leak scan
# passes, the benchmark preregistration exists (16.1/16.2, R6), the
# docs set exists, and the source manifest exists. Exit 0 = all gates
# pass. This script does NOT create the tag; it only gates it.
#
set -eu
export PATH="$HOME/go/bin:$PATH"
FAIL=0
check() { # check <name> <command...>
  name="$1"; shift
  if "$@" >/tmp/release-check.log 2>&1; then echo "PASS: $name"; else echo "FAIL: $name (see /tmp/release-check.log)"; FAIL=1; fi
}
check "gofmt clean" sh -c 'test -z "$(gofmt -l .)"'
check "go vet" go vet ./...
check "leak scan" ./scripts/leak-scan.sh .
# This manifest records the historical Cluster A source snapshot, not
# the current combined tree. Checking its hashes against current sources
# would fail after the later merged work; retain it as evidence, not a gate.
check "historical source manifest" test -s docs/archive/joblist/cluster-a/source-manifest-2026-11-25.sha256
check "preregistration 16.1/16.2" test -f docs/benchmark-preregistration.json
check "docs set" test -f docs/architecture.md -a -f docs/operator.md -a -f docs/api.md -a -f docs/known-limitations.md
check "changelog" test -f CHANGELOG.md
check "notice" test -f NOTICE
go test -json ./... 2>/dev/null > /tmp/release-check-tests.json || true
python3 - <<'PY' || FAIL=1
import json
known = {"TestCountingUDPMuxCountsPeerWritesWithoutClosingSharedMux",
 "TestLocalPairReceivesAudioAndVideoRTP", "TestLocalSFUCascadeRoutesRTCPAcrossWorkers",
 "TestLocalSFURoutesAuthorizedStreamsAndRTCP", "TestPacketReadCountingConnCountsDatagrams",
 "TestSFUTURNRelayCarriesMedia"}
fails = set()
for line in open("/tmp/release-check-tests.json"):
    try: d = json.loads(line)
    except Exception: continue
    if d.get("Action") == "fail" and d.get("Test"):
        fails.add(d["Test"])
extra = fails - known
print(f"tests: {len(fails)} failing, known-sandbox={sorted(fails & known)}")
if extra:
    print(f"FAIL: unexpected test failures: {sorted(extra)}")
    raise SystemExit(1)
print("PASS: tests (only the 6 known VM sandbox UDP failures)")
PY
[ "$FAIL" -eq 0 ] && echo "RELEASE CHECK: ALL GATES PASS — tag may be created" || { echo "RELEASE CHECK: BLOCKED"; exit 1; }
