#!/usr/bin/env bash
# Backstab sector judge — full dynamic acceptance pipeline.
# Runs formatting/vet, unit + repeated + race tests, the independent oracle
# differential (target 1), the 32-hit single-batch threshold (target 2),
# deterministic narrative regressions, edge matrix, defective-model reproduction,
# concurrent soak under race, CPU/mem/trace sampling and a short fuzz run.
# All evidence lands in artifacts/acceptance; exits non-zero if any threshold fails.
set -euo pipefail

cd "$(dirname "$0")/.."

export GOCACHE="${GOCACHE:-/tmp/gsb-backstab-gocache}"
export GOPATH="${GOPATH:-/tmp/gsb-backstab-gopath}"
export GOTMPDIR="${GOTMPDIR:-/tmp}"
mkdir -p "$GOCACHE" "$GOPATH" "$GOTMPDIR" artifacts/acceptance

ART="artifacts/acceptance"
mkdir -p "$ART"

{
  echo "timestamp=$(date -Is)"
  go version
  echo "GOOS=$(go env GOOS) GOARCH=$(go env GOARCH)"
  echo "GOCACHE=$GOCACHE GOPATH=$GOPATH"
  echo "uname=$(uname -a)"
  echo "cpus=$(nproc)"
} > "$ART/environment.txt"
cat "$ART/environment.txt"

echo "== gofmt =="
gofmt -l backstab_sector_judge.go backstab_sector_judge_oracle_test.go tests verify > "$ART/gofmt.txt"
if [[ -s "$ART/gofmt.txt" ]]; then
  echo "gofmt reported unformatted files:" >&2
  cat "$ART/gofmt.txt" >&2
  exit 1
fi
echo "gofmt clean"

echo "== go vet =="
go vet ./... 2>&1 | tee "$ART/vet.log"

echo "== unit tests (count=1) =="
go test ./... -count=1 2>&1 | tee "$ART/unit.log"

echo "== repeated tests (count=5) =="
go test ./... -count=5 2>&1 | tee "$ART/repeat-count5.log"

echo "== race detector (count=1) =="
go test ./... -race -count=1 2>&1 | tee "$ART/race.log"

echo "== verify acceptance tests verbose =="
go test ./verify -count=1 -v 2>&1 | tee "$ART/verify-tests.log"

echo "== target 1: independent oracle differential =="
go run ./verify oracle 2>&1 | tee "$ART/oracle.log"

echo "== narrative scenarios =="
go run ./verify scenarios 2>&1 | tee "$ART/scenarios.log"

echo "== edge matrix =="
go run ./verify edge 2>&1 | tee "$ART/edge.log"

echo "== defective model reproduction =="
go run ./verify defective 2>&1 | tee "$ART/defective.log"

echo "== target 2: frame32 throughput / single batch call =="
go run ./verify bench 3000 2>&1 | tee "$ART/bench.log"

echo "== concurrency soak under race (15s, 16 workers, snapshot mixing) =="
go run -race ./verify stress 15s 16 2>&1 | tee "$ART/stress-race-15s.log"

echo "== concurrency soak normal (20s, 16 workers) =="
go run ./verify stress 20s 16 2>&1 | tee "$ART/stress-normal-20s.log"

echo "== profile/trace sampling =="
go run ./verify profile "$ART" 2>&1 | tee "$ART/profile.log"

go test ./verify -run '^$' -bench 'BenchmarkFrame32SingleCall' -benchtime=100000x -count=1 -benchmem \
  -cpuprofile "$ART/bench-cpu.pprof" -memprofile "$ART/bench-mem.pprof" -trace "$ART/bench-trace.out" \
  -o /tmp/verify-bench.test 2>&1 | tee "$ART/bench-profile.log"
go tool pprof -top -nodecount=20 "$ART/bench-cpu.pprof" > "$ART/cpu-top.txt" 2>&1 || true

TRACE_CODE="skipped"
if command -v curl >/dev/null 2>&1; then
  timeout 12 go tool trace -http=127.0.0.1:18099 "$ART/bench-trace.out" > "$ART/trace-server.log" 2>&1 &
  TRACE_PID=$!
  sleep 4
  TRACE_CODE=$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:18099/")
  kill "$TRACE_PID" 2>/dev/null || true
  wait "$TRACE_PID" 2>/dev/null || true
fi
echo "trace_http_status=$TRACE_CODE" | tee "$ART/trace-check.txt"

echo "== fuzz geometry (15s) =="
go test . -run='^$' -fuzz=FuzzZZRearSector -fuzztime=15s 2>&1 | tee "$ART/fuzz-geometry.log"

echo "== threshold assertions =="
FAIL=0
assert_grep() {
  local pattern="$1" file="$2" desc="$3"
  if grep -Eq "$pattern" "$file"; then
    echo "ASSERT_OK: $desc"
  else
    echo "ASSERT_FAIL: $desc (pattern=$pattern file=$file)" >&2
    FAIL=1
  fi
}
assert_no_failure_markers() {
  local file="$1"
  if grep -Eq 'DATA RACE|^--- FAIL:|^FAIL[[:space:]]|panic:|deadlock|fatal error' "$file"; then
    echo "ASSERT_FAIL: failure marker in $file" >&2
    grep -En 'DATA RACE|^--- FAIL:|^FAIL[[:space:]]|panic:|deadlock|fatal error' "$file" | head -20 >&2
    FAIL=1
  else
    echo "ASSERT_OK: no failure markers in $(basename "$file")"
  fi
}

assert_no_failure_markers "$ART/unit.log"
assert_no_failure_markers "$ART/repeat-count5.log"
assert_no_failure_markers "$ART/race.log"
assert_no_failure_markers "$ART/verify-tests.log"
assert_no_failure_markers "$ART/oracle.log"
assert_no_failure_markers "$ART/scenarios.log"
assert_no_failure_markers "$ART/edge.log"
assert_no_failure_markers "$ART/defective.log"
assert_no_failure_markers "$ART/bench.log"
assert_no_failure_markers "$ART/stress-race-15s.log"
assert_no_failure_markers "$ART/stress-normal-20s.log"
assert_no_failure_markers "$ART/profile.log"
assert_no_failure_markers "$ART/bench-profile.log"
assert_no_failure_markers "$ART/fuzz-geometry.log"

# Target 1: every differential counter zero.
assert_grep 'mismatches: geometry=0 protocol=0 threat=0 freeze-after-turn=0 restore=0 boundary=0 total=0' "$ART/oracle.log" 'target1 oracle all counters zero'
assert_grep 'TARGET1 protocol differential zero mismatch' "$ART/oracle.log" 'target1 protocol gate'
assert_grep 'TARGET1 geometry sampling 640k probes zero mismatch' "$ART/oracle.log" 'target1 geometry 640k gate'
assert_grep 'checks total=43 failures=0' "$ART/scenarios.log" '43 narrative checks pass'
assert_grep 'checks total=40 failures=0' "$ART/edge.log" '40 edge checks pass'
assert_grep 'defective model reproduces the incident class' "$ART/defective.log" 'defective witness reproduces bug class'
assert_grep 'real judge same protocol zero mismatch' "$ART/defective.log" 'real judge clean on same protocol'

# Target 2: exactly one SubmitFrame call per 32-hit frame and throughput gate.
assert_grep 'batch_submit_calls=3000 \(threshold: calls per frame = 1\)' "$ART/bench.log" 'target2 call count = 1 per frame (3000 frames)'
assert_grep 'outcomes_all_32=true seq_sorted=true all_rear_verified=true' "$ART/bench.log" 'target2 32 outcomes sorted and correct'
assert_grep 'TARGET2 32 hits in one batch call' "$ART/bench.log" 'target2 gate line'
assert_grep 'large single batch: hits=10000 calls=1 ok=true' "$ART/bench.log" '10k single batch one call'

# Concurrency stability.
assert_grep 'invariant_errors=0' "$ART/stress-race-15s.log" 'race soak zero invariant errors'
assert_grep 'panics=0' "$ART/stress-race-15s.log" 'race soak zero panics'
assert_grep 'goroutines before=[0-9]+ after=[0-9]+' "$ART/stress-race-15s.log" 'goroutine counters sampled under race'
assert_grep 'goroutines before=1 after=1' "$ART/stress-race-15s.log" 'no goroutine leak under race (1->1)'
assert_grep 'invariant_errors=0' "$ART/stress-normal-20s.log" 'normal soak zero invariant errors'
assert_grep 'ACCEPTANCE RESULT: PASS' "$ART/stress-race-15s.log" 'race stress CLI PASS'
assert_grep 'ACCEPTANCE RESULT: PASS' "$ART/stress-normal-20s.log" 'normal stress CLI PASS'
assert_grep 'trace_http_status=200' "$ART/trace-check.txt" 'trace server serves profile'
assert_grep '^PASS$' "$ART/fuzz-geometry.log" 'geometry fuzz passes'
assert_grep '^ok[[:space:]]+gsb/batch67-go-game-dev-14/tests' "$ART/race.log" 'race suite tests package ok'
assert_grep '^ok[[:space:]]+gsb/batch67-go-game-dev-14/verify' "$ART/race.log" 'race suite verify package ok'

{
  echo "Backstab sector judge — acceptance summary"
  echo "generated_at=$(date -Is)"
  echo
  echo "== Target 1 (accuracy; zero misjudgements, sector within configured rear angle) =="
  grep -E 'protocol trials|geometry frames|boundary checks|mismatches:' "$ART/oracle.log"
  grep -E 'CHECK_OK' "$ART/scenarios.log" | wc -l | xargs echo 'scenario CHECK_OK count:'
  grep -E 'CHECK_OK' "$ART/edge.log" | wc -l | xargs echo 'edge CHECK_OK count:'
  echo
  echo "== Defective witness (reproduction) =="
  grep -E 'probes=|ASSERT_OK' "$ART/defective.log" | head -5
  echo
  echo "== Target 2 (32 hits / one batch call / throughput) =="
  sed -n '/frame32 throughput report/,/large single batch/p' "$ART/bench.log"
  echo
  echo "== Concurrency soak =="
  grep -E 'frame_calls=|out_of_order|goroutines|invariant_errors' "$ART/stress-race-15s.log"
  grep -E 'frame_calls=|goroutines|invariant_errors' "$ART/stress-normal-20s.log"
  echo
  echo "== Test / race / repeat =="
  grep -E '^ok|^FAIL' "$ART/unit.log" "$ART/repeat-count5.log" "$ART/race.log"
  echo
  echo "== Benchmark samples =="
  grep -E 'BenchmarkFrame32' "$ART/bench-profile.log"
  echo
  echo "== Trace =="
  cat "$ART/trace-check.txt"
} > "$ART/acceptance-summary.txt"

cat "$ART/acceptance-summary.txt"

if [[ "$FAIL" -ne 0 ]]; then
  echo "ACCEPTANCE_SCRIPT_FAILED" >&2
  exit 1
fi
echo "ACCEPTANCE_SCRIPT_OK"
