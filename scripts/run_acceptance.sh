#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$ROOT_DIR"

export GOCACHE="${GOCACHE:-/tmp/feedback-go-build}"
export GOTOOLCHAIN=local
STAMP="$(date +%Y%m%d-%H%M%S)"
OUT="artifacts/validation/run-$STAMP"
mkdir -p "$OUT"

echo "== acceptance run $STAMP =="
echo "cwd=$ROOT_DIR"
date
go version
echo "cpus=$(nproc)"
uptime

echo "== gofmt =="
UNFORMATTED="$(gofmt -l yubico_otp_counter.go otp_codec.go cmd tests)"
if [[ -n "$UNFORMATTED" ]]; then
	echo "unformatted files:"
	echo "$UNFORMATTED"
	exit 1
fi

echo "== go vet =="
go vet ./...

echo "== visible and added unit tests =="
go test ./... -count=1 -v 2>&1 | tee "$OUT/go-test-all-verbose.log"

echo "== repeated adversarial/concurrency tests x10 =="
go test ./tests -run 'TestAcceptance|TestConcurrentVerifySameOtpSingleSuccess' -count=10 2>&1 | tee "$OUT/repeat-targeted-x10.log"

echo "== race detector full suite =="
go test -race ./... -count=1 2>&1 | tee "$OUT/go-test-race.log"

echo "== explicit 100k mixed acceptance tests =="
go test ./tests -run 'TestAcceptanceMixed100k' -count=1 -v 2>&1 | tee "$OUT/mixed-100k-verbose.log"

echo "== Go benchmark: 200k prebuilt unique OTPs =="
go test ./tests -run '^$' -bench 'BenchmarkSingleTokenVerifyThroughput' -benchtime=200000x -count=3 -benchmem 2>&1 | tee "$OUT/bench-throughput.txt"

echo "== Go execution trace and sync profile =="
go test -c -o "$OUT/tests.test" ./tests
"$OUT/tests.test" -test.run 'TestAcceptanceConcurrentSameOTPExactlyOneAccept|TestConcurrentVerifySameOtpSingleSuccess' -test.count=1 -test.trace="$OUT/otp-concurrency.trace" 2>&1 | tee "$OUT/trace-run.log"
go tool trace -pprof=sync "$OUT/otp-concurrency.trace" > "$OUT/trace-sync.pprof" 2>"$OUT/trace-sync-pprof.err" || true
go tool pprof -top -nodecount=25 "$OUT/trace-sync.pprof" > "$OUT/trace-sync-top.txt" 2>&1 || true
go tool trace -d=1 "$OUT/otp-concurrency.trace" > "$OUT/trace-debug.txt" 2>&1 || true

echo "== CPU/memory/mutex profiles for concurrent 100k mixed =="
"$OUT/tests.test" -test.run 'TestAcceptanceMixed100kConcurrentZeroFalseAccept' -test.count=1 \
	-test.cpuprofile="$OUT/cpu.pprof" -test.memprofile="$OUT/mem.pprof" -test.mutexprofile="$OUT/mutex.pprof" \
	2>&1 | tee "$OUT/profile-test.log"
go tool pprof -top -nodecount=25 "$OUT/cpu.pprof" > "$OUT/cpu-top.txt" 2>&1 || true
go tool pprof -top -nodecount=25 "$OUT/mutex.pprof" > "$OUT/mutex-top.txt" 2>&1 || true
go tool pprof -top -nodecount=25 "$OUT/mem.pprof" > "$OUT/mem-top.txt" 2>&1 || true

echo "== end-to-end acceptance CLI =="
go build -o "$OUT/otp-acceptance" ./cmd/otp-acceptance
"$OUT/otp-acceptance" --phase all --workers 32 \
	--report "$OUT/acceptance-report.json" \
	--trace "$OUT/replay-trace.jsonl" 2>&1 | tee "$OUT/otp-acceptance.log"
cp "$OUT/acceptance-report.json" artifacts/validation/acceptance-latest.json
cp "$OUT/replay-trace.jsonl" artifacts/validation/replay-trace-latest.jsonl

echo "== race-enabled end-to-end CLI =="
go run -race ./cmd/otp-acceptance --phase all --throughput-n 50000 --mixed-n 100000 --stress-n 100000 --workers 32 \
	--report "$OUT/race-cli-report.json" \
	--trace "$OUT/race-replay-trace.jsonl" 2>&1 | tee "$OUT/otp-race-cli.log"

echo "== negative control and secure reproduction =="
bash "$SCRIPT_DIR/reproduce_race.sh" "$OUT/repro" 2>&1 | tee "$OUT/reproduce.log"

echo "== summary =="
cat "$OUT/acceptance-report.json"
echo "EVIDENCE_DIR=$OUT"
