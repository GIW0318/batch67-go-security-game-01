#!/usr/bin/env bash
# Repeatable terminal acceptance for batch67-go-safety-auth-16 (GssapiMessageContext).
# Gates BOTH quantitative targets:
#   T1: 200k mixed messages -> duplicate/out-of-window/attack accepted == 0
#   T2: per-message Open <= 1 O(1) window decision, window state <= 64 entries,
#       throughput >= 20000 msg/s
# plus gofmt/vet, the shipped spec suite, -race repeats, pprof and trace.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

export GOCACHE="${GOCACHE:-/tmp/gss74282-gocache}"
export GOPATH="${GOPATH:-/tmp/gss74282-gopath}"
mkdir -p "$GOCACHE" "$GOPATH"

STAMP="${STAMP:-$(date +%Y%m%d-%H%M%S)}"
ART="artifacts/validation/$STAMP"
mkdir -p "$ART"
ln -sfn "$STAMP" artifacts/validation/latest
LOG="$ART/run.log"
exec > >(tee "$LOG") 2>&1

echo "== gss acceptance $STAMP =="
date -Is
go version
echo "cpus=$(nproc) gocache=$GOCACHE"

echo "== [1/8] gofmt =="
UNFMT="$(gofmt -l . | grep -v '^$' || true)"
if [[ -n "$UNFMT" ]]; then
  echo "gofmt needs formatting:"; echo "$UNFMT"; exit 1
fi
echo "gofmt clean"

echo "== [2/8] go vet =="
go vet ./...

echo "== [3/8] shipped spec + 200k acceptance (normal) =="
go test -count=1 ./...

echo "== [4/8] race detector, full 200k class =="
go test -race -count=1 ./...

echo "== [5/8] repeated concurrency exactly-once =="
go test -race -count=10 -run 'TestReplayAcceptedOnceUnderConcurrency' ./tests/
go test -count=5 -run 'TestSequenceOutsideWindowRejected|TestRotationWaitsForConfirmation|TestSnapshotRestoreKeepsWindowAndGeneration' ./tests/

echo "== [6/8] build load driver =="
BIN="$ART/gss-loadtest"
go build -o "$BIN" ./cmd/gss-loadtest
echo "built $BIN"

run_matrix () {
  local tag="$1" n="$2" workers="$3" span="$4" seed="$5" perfn="$6"
  local json="$ART/load-${tag}.json"
  echo "== [7/8] load matrix tag=$tag n=$n workers=$workers span=$span seed=$seed =="
  "$BIN" -n "$n" -workers "$workers" -contexts 8 -span "$span" -seed "$seed" \
    -perf-n "$perfn" -out "$json" \
    -cpuprofile "$ART/cpu-${tag}.pprof" -memprofile "$ART/heap-${tag}.pprof" \
    -mutexprofile "$ART/mutex-${tag}.pprof" -trace "$ART/trace-${tag}.trace" \
    -timeout 8m >"$ART/load-${tag}.stdout" 2>"$ART/load-${tag}.stderr"
  python3 - "$json" <<'PY'
import json, sys
p = sys.argv[1]
r = json.load(open(p))
ok = r["criteria_pass"] and r["false_accepts"] == 0 and r["dup_accepted"] == 0 and r["stale_accepted"] == 0
print(f"MATRIX {p}: pass={r['criteria_pass']} false_accepts={r['false_accepts']} "
      f"dup={r['dup_accepted']} stale={r['stale_accepted']} dir={r['direction_accepted']} "
      f"tamper={r['tamper_accepted']} honest_late={r['honest_late_out_of_window']} "
      f"ordered={r['ordered_success']}/{r['ordered_streams']*r['ordered_stream_messages_per_stream']} "
      f"fanout_bad={r['fanout_bad_groups']} rot_viol={r['rotation_violations']} panics={r['panics']} "
      f"open_seq={r['open_seq_ops_per_sec']:.0f}/s ordered={r['ordered_open_ops_per_sec']:.0f}/s "
      f"storm={r['storm_attempts_per_sec']:.0f}/s")
if not ok:
    print("CRITERIA FAILURES:", r.get("failures"))
    sys.exit(1)
if r["open_seq_ops_per_sec"] < 20000:
    print("PERF FAIL: sequential open below 20000/s")
    sys.exit(1)
PY
}

# Canonical acceptance: exactly the 200k mixed threshold with the bounded 64-entry window.
run_matrix "200k-span64-w16" 200000 16 64 20261209 200000
# Boundary/robustness matrix: tiny unit-style window, heavy contention, larger soak, different seed.
run_matrix "200k-span8-w16"  200000 16 8  20261210 20000
run_matrix "200k-span64-w32" 200000 32 64 20261211 20000
run_matrix "300k-span16-w8"  300000 8  16 20261212 20000

echo "== [8/8] benchmarks and pprof tops =="
go test -run '^$' -bench '.' -benchtime=200000x -benchmem ./... 2>&1 | tee "$ART/bench.log"
go tool pprof -top -nodecount=25 "$BIN" "$ART/cpu-200k-span64-w16.pprof" > "$ART/cpu-top.txt" 2>&1 || true
go tool pprof -top -nodecount=25 "$BIN" "$ART/heap-200k-span64-w16.pprof" > "$ART/heap-top.txt" 2>&1 || true
go tool pprof -top -nodecount=25 "$BIN" "$ART/mutex-200k-span64-w16.pprof" > "$ART/mutex-top.txt" 2>&1 || true

cp "$ART/load-200k-span64-w16.json" "$ROOT/artifacts/gss-acceptance-200k.json"
{
  echo "GSS ACCEPTANCE SUMMARY $STAMP"
  python3 - "$ART/load-200k-span64-w16.json" <<'PY'
import json,sys
r=json.load(open(sys.argv[1]))
for k in ["total_attempts","false_accepts","dup_accepted","stale_accepted","direction_accepted","tamper_accepted",
          "honest_accepted","honest_late_out_of_window","ordered_success","ordered_streams","ordered_stream_messages_per_stream",
          "fanout_bad_groups","rotation_violations","panics","unexpected_errors",
          "open_seq_ops_per_sec","ordered_open_ops_per_sec","storm_attempts_per_sec","duration"]:
    print(f"{k}={r[k]}")
print("criteria_pass=",r["criteria_pass"], "failures=", r.get("failures"))
PY
} | tee "$ART/SUMMARY.txt"

echo "ACCEPTANCE_SCRIPT_OK art=$ART"
