#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."

export GOCACHE="${GOCACHE:-/tmp/codex-go-cache}"
export GOPATH="${GOPATH:-/tmp/codex-go-path}"
mkdir -p "$GOCACHE" "$GOPATH" artifacts/verification /tmp/codex-gate-work

OUT="artifacts/verification"
WORK="/tmp/codex-gate-work"
REPEAT="${REPEAT:-20}"
RACE_COUNT="${RACE_COUNT:-3}"
LAB_CASES="${LAB_CASES:-2000}"
LAB_WORKERS="${LAB_WORKERS:-64}"
LAB_REPEAT="${LAB_REPEAT:-5}"
SOAK_CASES="${SOAK_CASES:-20000}"

echo "== environment =="
go version
echo "GOCACHE=$GOCACHE GOPATH=$GOPATH"

echo "== 1. gofmt =="
unformatted="$(gofmt -l .)"
if [[ -n "$unformatted" ]]; then
	echo "gofmt reported unformatted files:"
	echo "$unformatted"
	exit 1
fi

echo "== 2. go vet and build =="
go vet ./... 2>&1 | tee "$OUT/01-vet.log"
go build ./... 2>&1 | tee "$OUT/02-build.log"
go build -o "$WORK/ransomware-lab" ./acceptance
go build -race -o "$WORK/ransomware-lab-race" ./acceptance

echo "== 3. official and acceptance tests (verbose) =="
go test ./... -count=1 -v 2>&1 | tee "$OUT/03-go-test-verbose.log"

echo "== 4. full suite under race =="
go test ./... -race -count="$RACE_COUNT" 2>&1 | tee "$OUT/04-go-test-race.log"

echo "== 5. fast acceptance scenarios repeated $REPEAT times (-short skips 64 MiB case) =="
go test ./tests -short -count="$REPEAT" \
	-run 'TestAcceptanceTripleRecallAndMissingItems|TestAcceptanceConcurrentWorkloadAndSampling|TestAcceptanceSnapshotRestoreConcurrent|TestAcceptanceBoundaryEdgesAndCorruptSnapshots' \
	2>&1 | tee "$OUT/05-acceptance-repeat.log"

echo "== 6. concurrent workload under race repeated =="
go test ./tests -race -count=5 -run '^TestAcceptanceConcurrentWorkloadAndSampling$' \
	2>&1 | tee "$OUT/06-concurrent-race-repeat.log"

echo "== 7. runtime trace and CPU profile from concurrent test =="
go test ./tests -count=1 \
	-run '^TestAcceptanceConcurrentWorkloadAndSampling$' \
	-trace "$OUT/gate-concurrent.trace" \
	-cpuprofile "$OUT/acceptance-cpu.prof" \
	2>&1 | tee "$OUT/07-trace-cpu-test.log"
go tool pprof -top -nodecount=25 "$OUT/acceptance-cpu.prof" > "$OUT/acceptance-cpu-top.txt" 2>&1
if [[ -e tests.test ]]; then
	unlink tests.test
fi

echo "== 8. real filesystem + loopback HTTP acceptance lab =="
"$WORK/ransomware-lab" \
	-cases "$LAB_CASES" -workers "$LAB_WORKERS" -files 24 -payload-kib 256 \
	-report "$OUT/lab-report.json" \
	-trace "$OUT/lab-trace.out" \
	-cpuprofile "$OUT/lab-cpu.prof" \
	-memprofile "$OUT/lab-mem.prof" \
	2>&1 | tee "$OUT/08-lab-full.log"
jq -e '.ok == true and (.checks | length >= 13)' "$OUT/lab-report.json" >/dev/null

echo "== 9. lab repeated $LAB_REPEAT times for timing/interleaving flakiness =="
for index in $(seq 1 "$LAB_REPEAT"); do
	"$WORK/ransomware-lab" -cases 250 -workers 32 -files 8 -payload-kib 64 \
		-report "$WORK/lab-repeat-$index.json" \
		> "$OUT/09-lab-repeat-$index.log" 2>&1
	jq -e '.ok == true' "$WORK/lab-repeat-$index.json" >/dev/null
	echo "lab repeat $index PASS"
done

echo "== 10. race-enabled lab =="
"$WORK/ransomware-lab-race" -cases 300 -workers 32 -files 8 -payload-kib 64 \
	-report "$OUT/lab-race-report.json" \
	2>&1 | tee "$OUT/10-lab-race.log"
jq -e '.ok == true' "$OUT/lab-race-report.json" >/dev/null

echo "== 11. $SOAK_CASES-case concurrent soak with profile =="
"$WORK/ransomware-lab" -cases "$SOAK_CASES" -workers 64 -files 8 -payload-kib 64 \
	-report "$OUT/lab-soak-report.json" \
	-cpuprofile "$OUT/lab-soak-cpu.prof" \
	-memprofile "$OUT/lab-soak-mem.prof" \
	2>&1 | tee "$OUT/11-lab-soak.log"
jq -e '.ok == true and .stress.recalled == '"$SOAK_CASES"' and .stress.unexpected == 0 and .stress.asymmetric_samples == 0' \
	"$OUT/lab-soak-report.json" >/dev/null
go tool pprof -top -nodecount=25 "$OUT/lab-soak-mem.prof" > "$OUT/lab-soak-mem-top.txt" 2>&1

echo "== VERIFICATION SCRIPT PASS =="
echo "Artifacts: $OUT"
