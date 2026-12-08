#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="${VERIFY_OUT:-$ROOT/artifacts/verification/full-run-$(date +%Y%m%d-%H%M%S)}"
mkdir -p "$OUT"
export GOCACHE="${GOCACHE:-/tmp/uid74327-go-cache}"
export GOPATH="${GOPATH:-/tmp/uid74327-go-path}"
cd "$ROOT"

run_logged() {
  local name="$1"
  shift
  echo "== ${name}: $* =="
  "$@" 2>&1 | tee "$OUT/${name}.log"
}

GO_FILES=(
  jump_intent_buffer.go
  jump_acceptance_test.go
  jump_extra_acceptance_test.go
  cmd/jumpverify/main.go
  tests/test_jump_intent_buffer_test.go
)

echo "VERIFY_OUT=$OUT"
echo "date=$(date -Is)"
go version

unformatted="$(gofmt -l "${GO_FILES[@]}")"
if [[ -n "$unformatted" ]]; then
  echo "$unformatted" | tee "$OUT/01-gofmt.log"
  gofmt -d "${GO_FILES[@]}" | tee -a "$OUT/01-gofmt.log"
  exit 1
fi
echo "gofmt clean" | tee "$OUT/01-gofmt.log"

run_logged 02-vet go vet ./...
run_logged 03-default-tests go test ./... -count=1
run_logged 04-repeat-50 go test ./... -count=50
run_logged 05-race go test -race ./... -count=1
run_logged 06-concurrency-race go test -race . -run '^TestConcurrentBufferStability$' -count=20
run_logged 07-acceptance-10k-v go test . -run '^TestMixedRequestAcceptanceTenThousand$' -count=1 -v
run_logged 08-acceptance-repeat-20 go test . -run '^TestMixedRequestAcceptanceTenThousand$' -count=20
run_logged 09-extra-acceptance go test . \
  -run 'TestMixedRequestAcceptanceRepeatedSeeds|TestMixedRequestAcceptancePublicSixFrameWindow|TestMultipleAirJumpsUseBudgetAndResetOnLanding|TestStrictFourFrameBufferConsumedAtZeroDelay|TestSameRecordingReplayIsDeterministic' \
  -count=1 -v

go build -o "$OUT/jumpverify" ./cmd/jumpverify
"$OUT/jumpverify" trace -out "$OUT/jump-trace.jsonl" 2>&1 | tee "$OUT/10-trace.log"
jq -s 'length as $events | {events:$events, errors:(map(select((.error // "") != "")) | length)}' \
  "$OUT/jump-trace.jsonl" | tee "$OUT/10-trace-summary.json"
"$OUT/jumpverify" pressure -n 10000 2>&1 | tee "$OUT/11-pressure-10k.json"
"$OUT/jumpverify" pressure -n 1000000 2>&1 | tee "$OUT/12-pressure-1m.json"

run_logged 13-coverage-root go test . -coverprofile="$OUT/root.cover"
run_logged 14-coverage-tests go test ./tests -coverprofile="$OUT/tests.cover"
go tool cover -func="$OUT/root.cover" | tee "$OUT/15-cover-func.log"

run_logged 16-benchmark-profile go test . -run '^$' \
  -bench '^BenchmarkMixedRequestAcceptanceTenThousand$' -benchtime=100x -count=1 \
  -cpuprofile "$OUT/cpu.prof" -memprofile "$OUT/mem.prof" -mutexprofile "$OUT/mutex.prof" \
  -o "$OUT/jump-root.test"
go tool pprof -top -nodecount=20 "$OUT/jump-root.test" "$OUT/cpu.prof" \
  | tee "$OUT/17-cpu-top.log"
go tool pprof -top -nodecount=20 -alloc_objects "$OUT/jump-root.test" "$OUT/mem.prof" \
  | tee "$OUT/18-mem-top.log"

MUTATION_OUT="$OUT/mutations" bash scripts/run_mutation_checks.sh 2>&1 | tee "$OUT/19-mutation-checks.log"

echo "ALL VERIFICATION CHECKS PASSED" | tee "$OUT/SUMMARY.txt"
echo "ARTIFACTS=$OUT"
