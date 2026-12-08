#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="$ROOT/artifacts/verification"
WORK="/tmp/gsb-idn-verify-work"
export GOCACHE="${GOCACHE:-/tmp/gsb-idn-go-build}"
export GOPATH="${GOPATH:-/tmp/gsb-idn-go-path}"
mkdir -p "$OUT" "$WORK" "$GOCACHE" "$GOPATH"
cd "$ROOT"

LAB_CASES="${LAB_CASES:-50000}"
SOAK_CASES="${SOAK_CASES:-100000}"
REPEAT_COUNT="${REPEAT_COUNT:-20}"
RACE_COUNT="${RACE_COUNT:-5}"

echo "== 00 environment =="
{
  date -Is
  go version
  echo "GOCACHE=$GOCACHE GOPATH=$GOPATH"
  uname -a
} 2>&1 | tee "$OUT/00-environment.log"

echo "== 01 gofmt =="
unformatted="$(gofmt -l .)"
if [[ -n "$unformatted" ]]; then
  echo "gofmt reported unformatted files:"
  printf '%s\n' "$unformatted"
  exit 1
fi
echo "gofmt clean" | tee "$OUT/01-gofmt.log"

echo "== 02 Python Punycode oracle =="
python3 scripts/crosscheck_punycode.py 2>&1 | tee "$OUT/02-python-punycode-oracle.log"

echo "== 03 vet and build =="
go vet ./... 2>&1 | tee "$OUT/03-vet.log"
go build ./... 2>&1 | tee "$OUT/04-build.log"
go build -o "$WORK/idnlab" ./cmd/idnlab
go build -race -o "$WORK/idnlab-race" ./cmd/idnlab

echo "== 04 official and runtime tests verbose =="
go test ./... -count=1 -v 2>&1 | tee "$OUT/05-go-test-verbose.log"

echo "== 05 race suite repeated $RACE_COUNT =="
go test ./... -race -count="$RACE_COUNT" 2>&1 | tee "$OUT/06-race-count${RACE_COUNT}.log"

echo "== 06 ordinary suite repeated $REPEAT_COUNT =="
go test ./... -count="$REPEAT_COUNT" 2>&1 | tee "$OUT/07-repeat-count${REPEAT_COUNT}.log"

echo "== 07 race suite with GOMAXPROCS=1 =="
GOMAXPROCS=1 go test ./... -race -count=3 2>&1 | tee "$OUT/08-race-gomaxprocs1.log"

echo "== 08 concurrent test trace and profiles =="
go test ./tests -count=1 \
  -run '^TestRuntimeAcceptanceConcurrentWorkload$' \
  -trace "$OUT/gate-concurrent.trace" \
  -cpuprofile "$OUT/gate-cpu.prof" \
  -memprofile "$OUT/gate-mem.prof" \
  2>&1 | tee "$OUT/09-trace-concurrent.log"
go tool pprof -top -nodecount=25 "$OUT/gate-cpu.prof" > "$OUT/gate-cpu-top.txt" 2>&1 || true
go tool pprof -top -nodecount=25 "$OUT/gate-mem.prof" > "$OUT/gate-mem-top.txt" 2>&1 || true

echo "== 09 cache benchmark =="
go test ./tests -run '^$' -bench '^BenchmarkRuntimeEvaluate' -benchtime=100000x -count=1 \
  2>&1 | tee "$OUT/10-bench.log"

echo "== 10 deterministic $LAB_CASES-case sampling/stress lab =="
"$WORK/idnlab" -cases "$LAB_CASES" -workers 16 \
  -report "$OUT/lab-${LAB_CASES}-report.json" \
  -cpuprofile "$OUT/lab-cpu.prof" \
  -memprofile "$OUT/lab-mem.prof" \
  -trace "$OUT/lab-trace.out" \
  2>&1 | tee "$OUT/11-lab-${LAB_CASES}.log"
jq -e \
  '.ok == true and
   .contract.attack_ok == .contract.attack_total and
   .contract.foreign_ok == .contract.foreign_total and
   .contract.plain_ok == .contract.plain_total and
   .contract.bad_ok == .contract.bad_total and
   .cost.pass == true and .cost.max_edit_calls <= 64 and
   .cost.max_candidate_checks <= 8 and
   .cost.cache_hit_edit_calls == 0 and
   .cost.cache_hit_candidate_checks == 0 and
   .order.pass == true and .order.mismatches == 0 and
   .stress.unexpected == 0 and .stress.completed_cases == '"$LAB_CASES" \
  "$OUT/lab-${LAB_CASES}-report.json" >/dev/null

echo "== 11 lab repeatability =="
: > "$OUT/12-lab-repeat-summary.log"
for index in $(seq 1 5); do
  repeat_report="$WORK/lab-repeat-${index}.json"
  "$WORK/idnlab" -cases 5000 -workers 8 -report "$repeat_report" \
    > "$OUT/12-lab-repeat-${index}.log" 2>&1
  jq -e '.ok == true and .stress.unexpected == 0' "$repeat_report" >/dev/null
  echo "lab repeat $index PASS" | tee -a "$OUT/12-lab-repeat-summary.log"
done

echo "== 12 race-enabled lab =="
"$WORK/idnlab-race" -cases 3000 -workers 8 \
  -report "$OUT/lab-race-report.json" \
  2>&1 | tee "$OUT/13-lab-race.log"
jq -e '.ok == true and .stress.unexpected == 0' "$OUT/lab-race-report.json" >/dev/null

echo "== 13 $SOAK_CASES-case soak with profiles =="
"$WORK/idnlab" -cases "$SOAK_CASES" -workers 32 \
  -report "$OUT/lab-soak-${SOAK_CASES}-report.json" \
  -cpuprofile "$OUT/lab-soak-cpu.prof" \
  -memprofile "$OUT/lab-soak-mem.prof" \
  2>&1 | tee "$OUT/14-lab-soak-${SOAK_CASES}.log"
jq -e \
  '.ok == true and .stress.unexpected == 0 and .stress.completed_cases == '"$SOAK_CASES" \
  "$OUT/lab-soak-${SOAK_CASES}-report.json" >/dev/null

{
  echo "IDN homograph gate verification summary"
  echo "generated: $(date -Is)"
  echo "git HEAD: $(git rev-parse HEAD 2>/dev/null || echo unknown)"
  echo
  jq '{ok, contract: {attack: "\(.contract.attack_ok)/\(.contract.attack_total)", foreign: "\(.contract.foreign_ok)/\(.contract.foreign_total)", plain: "\(.contract.plain_ok)/\(.contract.plain_total)", bad: "\(.contract.bad_ok)/\(.contract.bad_total)"}, cost, order, stress}' \
    "$OUT/lab-${LAB_CASES}-report.json"
  echo
  jq '{ok, stress}' "$OUT/lab-soak-${SOAK_CASES}-report.json"
} > "$OUT/SUMMARY.txt"

echo "== VERIFICATION SCRIPT PASS =="
echo "Artifacts: $OUT"
