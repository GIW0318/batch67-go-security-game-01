#!/usr/bin/env bash
# End-to-end real-run verification for batch67-go-safety-auth-13
# (trusted list hierarchy: replay / 100k flood / 5000-entry P99 / concurrency).
# All evidence is written under artifacts/my-*.json and artifacts/profiles.
set -u
cd "$(dirname "$0")/.."
export GOCACHE="${GOCACHE:-/tmp/gocache-74279}"
mkdir -p "$GOCACHE" artifacts/profiles /tmp/tlh79-bin
LOG=artifacts/verification-run.log
: > "$LOG"
FAIL=0

step() { echo; echo "==================== $* ====================" | tee -a "$LOG"; }
ok()   { echo "PASS: $*" | tee -a "$LOG"; }
bad()  { echo "FAIL: $*" | tee -a "$LOG"; FAIL=1; }

run_logged() { "$@" >>"$LOG" 2>&1; local rc=$?; tail -n 20 "$LOG" | tail -n 20; return $rc; }

step "1/8 gofmt / vet / build"
FMT=$(gofmt -l . 2>/dev/null | grep -v '^artifacts/' || true)
if [ -z "$FMT" ]; then ok "gofmt clean"; else echo "$FMT" | tee -a "$LOG"; bad "gofmt"; fi
go vet ./... >>"$LOG" 2>&1 && ok "go vet" || bad "go vet"
go build ./... >>"$LOG" 2>&1 && ok "go build ./..." || bad "go build"

step "2/8 full unit + contract tests (count=1)"
if go test ./... -count=1 >>"$LOG" 2>&1; then ok "go test ./..."; else bad "go test ./..."; tail -40 "$LOG"; fi

step "3/8 race detector on public tests and boundary contract"
if go test -race ./tests/... ./validation/contract/... -count=1 >>"$LOG" 2>&1; then ok "race tests"; else bad "race tests"; tail -60 "$LOG"; fi

step "4/8 level-by-level replay trace (26 checks)"
if go run ./validation/replay >>"$LOG" 2>&1; then ok "replay"; else bad "replay"; tail -60 "$LOG"; fi
cp artifacts/my-replay-report.json artifacts/my-replay-report.latest.json 2>/dev/null || true
cp artifacts/my-replay-trace.jsonl artifacts/my-replay-trace.latest.jsonl 2>/dev/null || true

step "5/8 build harness binaries"
go build -o /tmp/tlh79-bin/replay  ./validation/replay     >>"$LOG" 2>&1 || bad "build replay"
go build -o /tmp/tlh79-bin/flood   ./validation/flood      >>"$LOG" 2>&1 || bad "build flood"
go build -o /tmp/tlh79-bin/bench   ./validation/bench       >>"$LOG" 2>&1 || bad "build bench"
go build -o /tmp/tlh79-bin/stress  ./validation/stress       >>"$LOG" 2>&1 || bad "build stress"
go build -race -o /tmp/tlh79-bin/stress-race ./validation/stress >>"$LOG" 2>&1 || bad "build stress-race"
ok "harness binaries"

step "6/8 100k-query flood x5 (two waves each = 200k queries per run)"
FLOOD_OK=0
for i in 1 2 3 4 5; do
  SEED=$((20261209 + i))
  if /tmp/tlh79-bin/flood -seed "$SEED" -queries 100000 \
       -cpuprofile "artifacts/profiles/flood-run$i.cpu.pprof" \
       -trace "artifacts/profiles/flood-run$i.trace" >>"$LOG" 2>&1; then
    MIS=$(python3 -c "import json;d=json.load(open('artifacts/my-flood-report.json'));print(d['misplacements'])" 2>/dev/null || echo NA)
    echo "flood run $i seed=$SEED misplacements=$MIS" | tee -a "$LOG"
    [ "$MIS" = "0" ] && FLOOD_OK=$((FLOOD_OK+1))
  else
    echo "flood run $i crashed" | tee -a "$LOG"
  fi
done
[ "$FLOOD_OK" = "5" ] && ok "flood 5/5 zero misplacement" || bad "flood runs ok=$FLOOD_OK/5"
cp artifacts/my-flood-report.json artifacts/my-flood-report.latest.json 2>/dev/null || true

step "7/8 P99 bench at 5000 entries (default GOMAXPROCS and GOMAXPROCS=1)"
/tmp/tlh79-bin/bench -out artifacts/my-bench-report.json >>"$LOG" 2>&1 && ok "bench default" || bad "bench default"
GOMAXPROCS=1 /tmp/tlh79-bin/bench -out artifacts/my-bench-report-gomax1.json >>"$LOG" 2>&1 && ok "bench gomax1" || bad "bench gomax1"
go test ./validation/bench -run='^$' -bench='.' -benchtime=200x >>"$LOG" 2>&1 && ok "go benchmarks" || bad "go benchmarks"
python3 - <<'PY' | tee -a "$LOG"
import json
for p in ["artifacts/my-bench-report.json","artifacts/my-bench-report-gomax1.json"]:
    d=json.load(open(p))
    r=[s for s in d["sets"] if s["name"]=="resolve_full_5000"][0]
    print(f"{p}: resolve_full p99={r['p99_ms']:.3f}ms pass={r['pass']} max_p99={d['max_p99_ms']:.3f}")
PY

step "8/8 concurrency stress (normal 3s/12 workers + race 2s/8 workers)"
/tmp/tlh79-bin/stress -duration=3s -workers=12 -out artifacts/my-stress-report.json >>"$LOG" 2>&1 && ok "stress normal" || bad "stress normal"
timeout 60 /tmp/tlh79-bin/stress-race -duration=2s -workers=8 -out artifacts/my-stress-race-report.json >>"$LOG" 2>&1 && ok "stress race" || bad "stress race"
python3 - <<'PY' | tee -a "$LOG"
import json
for p in ["artifacts/my-stress-report.json","artifacts/my-stress-race-report.json"]:
    d=json.load(open(p))
    print(f"{p}: pass={d['pass']} lookups={d['lookups']} resolves={d['resolves']} unexpected={d['unexpected_errors']} panics={d['panics']} deadlocked={d['deadlocked']} goroutines={d['goroutines_after']}")
PY

echo
if [ "$FAIL" = "0" ]; then
  echo "VERIFICATION_ALL_PASS" | tee -a "$LOG"
  exit 0
fi
echo "VERIFICATION_HAS_FAILURES (see $LOG)" | tee -a "$LOG"
exit 1
