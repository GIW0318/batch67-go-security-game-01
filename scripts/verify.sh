#!/usr/bin/env bash
# Reproducible verification for batch67-go-safety-auth-05 (DPoP proof replay gate).
#
# Pipeline:
#   1. gofmt / go vet on the delivered module
#   2. go test ./...            (15 official acceptance cases + 7 supplementary)
#   3. go test ./... -race      (data-race / deadlock detection)
#   4. repeated race stress on the concurrency tests
#   5. standalone adversarial + perf + cache-trace + chaos harness
#      (replay/misbind/expired accept counters must be 0; p99 <= 3ms;
#       JTI cache <= 4096; expired entries purged within 60s)
#
# Logs and machine-readable results land in artifacts/.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

# The sandbox may expose a read-only default GOCACHE; keep caches inside the
# workspace unless the caller explicitly overrides them.
export GOCACHE="${GOCACHE:-$ROOT/.verify/gocache}"
export GOTMPDIR="${GOTMPDIR:-$ROOT/.verify/tmp}"
export GOPATH="${GOPATH:-$ROOT/.verify/gopath}"
mkdir -p "$GOCACHE" "$GOTMPDIR" "$GOPATH" artifacts

DELIVERED=(
  "dpop_proof_replay_gate.go"
  "tests/test_dpop_proof_replay_gate_test.go"
  "tests/supplement_dpop_security_test.go"
)

echo "== [1/5] gofmt check =="
UNFORMATTED="$(gofmt -l "${DELIVERED[@]}")"
if [ -n "$UNFORMATTED" ]; then
  echo "gofmt needs formatting: $UNFORMATTED"
  gofmt -d $UNFORMATTED
  exit 1
fi
echo "gofmt clean"

echo "== [2/5] go vet ./... =="
go vet ./...

echo "== [3/5] go test ./... -count=1 =="
go test ./... -count=1 2>&1 | tee artifacts/test_run.txt

echo "== [4/5] go test ./... -race =="
go test ./... -count=1 -race 2>&1 | tee artifacts/test_run_race.txt

echo "== [4b] repeated race stress on concurrency/chaos tests (x10) =="
go test ./tests/ -count=10 -race \
  -run 'TestConcurrentValidateOnlyOneWins|TestSuppDPoPReplayStormExactlyOneWins|TestSuppDPoPMisbindingNeverAccepted|TestSuppDPoPChaosConcurrent' \
  2>&1 | tee artifacts/test_race_stress.txt

echo "== [5/5] adversarial / perf / cache / chaos harness =="
( cd "$ROOT/.verify/harness" && go build -o "$ROOT/.verify/dpop-verify" . )
"$ROOT/.verify/dpop-verify" -mode=all \
  -workers=16 -perf-total=100000 -chaos-duration=15s \
  -artifacts="$ROOT/artifacts" 2>&1 | tee artifacts/harness_all.log

echo
echo "ALL VERIFICATION STEPS PASSED"
echo "Key artifacts:"
echo "  artifacts/dpop_verification_result.json"
echo "  artifacts/harness_all.log"
echo "  artifacts/cache_trace.jsonl"
echo "  artifacts/sampling_trace.jsonl"
echo "  artifacts/latency_samples.csv"
