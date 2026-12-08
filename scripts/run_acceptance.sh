#!/usr/bin/env bash
# ASPA route leak gate — full dynamic acceptance pipeline.
# Runs formatting/vet, unit + repeated + race tests, 5x 100k adversarial
# audits, the long million-path/concurrency soak under race, the standalone
# gatecheck thresholds with CPU/mem/trace sampling, and benchmark profiles.
# Writes all evidence under artifacts/acceptance/ and exits non-zero if any
# threshold or stability check fails.
set -euo pipefail

cd "$(dirname "$0")/.."

export GOCACHE="${GOCACHE:-/tmp/gsb-aspa-go-cache}"
export GOPATH="${GOPATH:-/tmp/gsb-aspa-go-path}"
export GOFLAGS="${GOFLAGS:-}"
mkdir -p "$GOCACHE" "$GOPATH" artifacts/acceptance

ART="artifacts/acceptance"
mkdir -p "$ART"

{
  echo "timestamp=$(date -Is)"
  go version
  echo "GOOS=$(go env GOOS) GOARCH=$(go env GOARCH)"
  echo "GOCACHE=$GOCACHE"
  echo "GOPATH=$GOPATH"
  echo "uname=$(uname -a)"
} > "$ART/environment.txt"

echo "== gofmt =="
gofmt -l aspa_route_leak_gate.go aspa_acceptance_test.go cmd verify tests > "$ART/gofmt.txt"
if [[ -s "$ART/gofmt.txt" ]]; then
  echo "gofmt reported unformatted files:" >&2
  cat "$ART/gofmt.txt" >&2
  exit 1
fi

echo "== go vet =="
go vet ./... 2>&1 | tee "$ART/vet.log"

echo "== unit tests (count=1) =="
go test ./... -count=1 2>&1 | tee "$ART/unit.log"

echo "== repeated tests (count=10) =="
go test ./... -count=10 2>&1 | tee "$ART/repeat-count10.log"

echo "== race detector (count=1) =="
go test ./... -race -count=1 2>&1 | tee "$ART/race.log"

echo "== 5x headline acceptance + churn + edge + mixed + tail guard =="
go test ./verify -run 'TestHeadlineAdversarial100k|TestDefectiveModelReproducesIncident|TestGenerationChurnAndRollback|TestEdgeBoundaries|TestMixedConcurrencyBounded|TestTailLatencyNoAmplification' -count=5 -v -timeout 240s 2>&1 | tee "$ART/acceptance-count5.log"

echo "== long soak under race (1M tail + 64x1000 mixed) =="
GSB_STRESS_SCALE=long go test ./verify -run 'TestTailLatencyMillionLong|TestMixedConcurrencyLong' -race -count=1 -v -timeout 600s 2>&1 | tee "$ART/stress-long-race.log"

echo "== gatecheck full thresholds (100k adversarial + 1M tail x2 + profiles) =="
go run ./cmd/gatecheck \
  -adversarial 100000 -tail 1000000 -epochs 12 -per-epoch 400 \
  -mixed-workers 32 -mixed-ops 500 -seed 20261209 \
  -report "$ART/gatecheck-report.txt" \
  -cpuprofile "$ART/gatecheck-cpu.pprof" \
  -memprofile "$ART/gatecheck-mem.pprof" \
  -trace "$ART/gatecheck-trace.out" 2>&1 | tee "$ART/gatecheck-run.log"

echo "== benchmarks with profiles/trace =="
go test ./verify -run '^$' \
  -bench 'BenchmarkEvaluateAuthorizedChain|BenchmarkEvaluateMiddleLeak|BenchmarkEvaluateUnknownHop|BenchmarkEvaluateWithGenerationChurn|BenchmarkRelationsSorted' \
  -benchtime=300000x -count=3 -benchmem \
  -o "$ART/verify-bench.test" \
  -cpuprofile "$ART/bench-cpu.pprof" \
  -memprofile "$ART/bench-mem.pprof" \
  -trace "$ART/bench-trace.out" \
  2>&1 | tee "$ART/bench.log"

go tool pprof -top -nodecount=25 "$ART/bench-cpu.pprof" > "$ART/cpu-top.txt" 2>&1 || true
go tool pprof -list='judgePath|EvaluatePathWithHopCount|buildRelationTable' "$ART/bench-cpu.pprof" > "$ART/cpu-list.txt" 2>&1 || true
go tool pprof -top -nodecount=25 "$ART/gatecheck-cpu.pprof" > "$ART/gatecheck-cpu-top.txt" 2>&1 || true

echo "== trace parse/serve check =="
TRACE_CODE="skipped"
if command -v curl >/dev/null 2>&1; then
  timeout 8 go tool trace -http=127.0.0.1:18097 "$ART/bench-trace.out" > "$ART/trace-server.log" 2>&1 &
  TRACE_PID=$!
  sleep 3
  TRACE_CODE=$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:18097/" || true)
  kill "$TRACE_PID" 2>/dev/null || true
  wait "$TRACE_PID" 2>/dev/null || true
fi
echo "trace_http_status=$TRACE_CODE" | tee "$ART/trace-check.txt"

echo "== threshold assertions =="
FAIL=0
assert_grep() { # pattern file description
  local pattern="$1" file="$2" desc="$3"
  if grep -Eq "$pattern" "$file"; then
    echo "ASSERT_OK: $desc"
  else
    echo "ASSERT_FAIL: $desc (pattern=$pattern file=$file)" >&2
    FAIL=1
  fi
}
assert_no_failure_markers() { # file
  local file="$1"
  if grep -Eq 'DATA RACE|^--- FAIL:|^FAIL[[:space:]]|panic:|deadlock' "$file"; then
    echo "ASSERT_FAIL: failure marker in $file" >&2
    grep -En 'DATA RACE|^--- FAIL:|^FAIL[[:space:]]|panic:|deadlock' "$file" | head -20 >&2
    FAIL=1
  else
    echo "ASSERT_OK: no failure markers in $(basename "$file")"
  fi
}

assert_no_failure_markers "$ART/unit.log"
assert_no_failure_markers "$ART/repeat-count10.log"
assert_no_failure_markers "$ART/race.log"
assert_no_failure_markers "$ART/acceptance-count5.log"
assert_no_failure_markers "$ART/stress-long-race.log"
assert_no_failure_markers "$ART/gatecheck-run.log"
assert_no_failure_markers "$ART/bench.log"

# Five repeated 100k runs must each show zero false accepts and full leak rejection.
HEADLINE_LINES=$(grep -c 'headline adversarial=100000' "$ART/acceptance-count5.log" || true)
if [[ "$HEADLINE_LINES" == "5" ]] && grep 'headline adversarial=100000' "$ART/acceptance-count5.log" | grep -q 'false_accept=0' \
   && grep 'headline adversarial=100000' "$ART/acceptance-count5.log" | grep -q 'leak_rejected=50000' \
   && ! grep 'headline adversarial=100000' "$ART/acceptance-count5.log" | grep -Eq 'oracle_mismatch=[1-9]|check_budget_violation=[1-9]|skipped_hop_checks=[1-9]'; then
  echo "ASSERT_OK: 5x100k headline thresholds held ($HEADLINE_LINES runs)"
else
  echo "ASSERT_FAIL: headline repetition count=$HEADLINE_LINES" >&2
  FAIL=1
fi

assert_grep 'GATECHECK_ACCEPT_OK' "$ART/gatecheck-report.txt" 'gatecheck full thresholds OK'
assert_grep '\[PASS\] target1-100k-zero-false-accept' "$ART/gatecheck-report.txt" 'target one zero false accept'
assert_grep '\[PASS\] target1-leak-100pct-rejected' "$ART/gatecheck-report.txt" 'target one 100% leak rejection'
assert_grep '\[PASS\] target2-tail-no-generation-amplification' "$ART/gatecheck-report.txt" 'target two tail ratio'
assert_grep 'ratio_p999=[0-9]+\.[0-9]+ \(limit 3\.0\)' "$ART/gatecheck-report.txt" 'p999 ratio numeric'
assert_grep 'generation_churn epochs=12 cases=[0-9]+ mismatches=0 stale_generation=0' "$ART/gatecheck-report.txt" 'churn correctness'
assert_grep 'edge_boundaries failures=0' "$ART/gatecheck-run.log" 'edge matrix'
assert_grep 'mixed_concurrency workers=32 ops=16000 panics=0' "$ART/gatecheck-report.txt" 'mixed concurrency'
assert_grep '^ok[[:space:]]+gsb/batch67-go-safety-net-11/verify' "$ART/stress-long-race.log" 'long race stress ok'
assert_grep 'BenchmarkEvaluateAuthorizedChain-16' "$ART/bench.log" 'benchmark samples'
assert_grep 'judgePath' "$ART/cpu-list.txt" 'pprof judgePath listing'

if [[ "$TRACE_CODE" != "200" && "$TRACE_CODE" != "skipped" ]]; then
  echo "ASSERT_FAIL: trace server HTTP=$TRACE_CODE" >&2
  FAIL=1
fi

{
  echo "ASPA route leak gate — acceptance summary"
  echo "generated_at=$(date -Is)"
  echo
  echo "Target 1: 5 x 100,000 adversarial paths (interior over-auth + missing relations)"
  grep 'headline adversarial=100000' "$ART/acceptance-count5.log" | tail -5
  echo
  echo "Narrative reproduction (real gate vs defective terminal-only/stale-cache model)"
  grep -E 'narrative "|real:|bug:' "$ART/gatecheck-run.log" | head -6
  echo
  echo "Cross-generation churn and rollback"
  grep 'generation_churn' "$ART/gatecheck-report.txt" | tail -1
  echo
  echo "Target 2: million-path tail latency (stable vs 199 swaps + rollback cycles)"
  grep 'tail_latency paths=1000000' "$ART/gatecheck-report.txt"
  echo
  echo "Concurrency / race"
  grep -E '^ok|^FAIL|WARNING: DATA RACE' "$ART/race.log" "$ART/stress-long-race.log" | tail -8
  echo
  echo "Benchmark samples (300k x 3 counts)"
  grep -E 'BenchmarkEvaluate|BenchmarkRelations' "$ART/bench.log"
  echo
  echo "CPU profile top hotspots"
  sed -n '1,22p' "$ART/cpu-top.txt"
  echo
  echo "Gatecheck verdict"
  grep -E '\[PASS\]|\[FAIL\]|GATECHECK_ACCEPT' "$ART/gatecheck-report.txt"
} > "$ART/acceptance-summary.txt"

cat "$ART/acceptance-summary.txt"

if [[ "$FAIL" -ne 0 ]]; then
  echo "ACCEPTANCE_SCRIPT_FAILED" >&2
  exit 1
fi
echo "ACCEPTANCE_SCRIPT_OK"
