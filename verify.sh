#!/usr/bin/env bash
# Reproducible terminal verification for batch67-go-game-av-07
# (codec_mode_redundancy). Runs formatting, vet, the public + acceptance test
# suites, the race detector, the quantitative acceptance harness and a short
# benchmark sample. All logs/artifacts land in artifacts/.
set -euo pipefail
cd "$(dirname "$0")"

# The sandboxed shell may ship a read-only default GOCACHE; redirect caches to
# /tmp unless the caller already configured a writable one.
export GOCACHE="${GOCACHE:-/tmp/gocache-av07}"
export GOPATH="${GOPATH:-/tmp/gopath-av07}"
mkdir -p "$GOCACHE" "$GOPATH" artifacts

echo "== [1/6] gofmt =="
unformatted="$(gofmt -l .)"
if [ -n "$unformatted" ]; then
  echo "gofmt needs formatting:"; echo "$unformatted"; exit 1
fi
echo "gofmt clean"

echo "== [2/6] go vet =="
go vet ./...

echo "== [3/6] go test ./... (public + acceptance + concurrency) =="
go test ./... -count=1

echo "== [4/6] go test -race ./... =="
go test -race ./... -count=1

echo "== [5/6] acceptance harness (repro baseline + thresholds + weak net + stress + mem/trace) =="
go run ./cmd/avverify -mode all \
  -trace artifacts/av_trace.out \
  -report artifacts/av_verify_report.log

echo "== [6/6] benchmark sampling =="
go test -bench='BenchmarkObserveChurn|BenchmarkDecodeSwitchStream|BenchmarkSnapshotRestore' \
  -run='^$' -benchtime=200ms -count=1 . | tee artifacts/av_bench_short.log

echo "ALL VERIFICATION STEPS COMPLETED"
