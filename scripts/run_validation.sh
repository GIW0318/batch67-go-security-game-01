#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

export GOCACHE="${GOCACHE:-/tmp/cmp-gocache}"
export GOPATH="${GOPATH:-/tmp/cmp-gopath}"
export GOTMPDIR="${GOTMPDIR:-/tmp}"
mkdir -p "$GOCACHE" "$GOPATH" "$GOTMPDIR" artifacts

STAMP="$(date +%Y%m%d-%H%M%S)"
LOG="artifacts/validation-${STAMP}.log"

{
  echo "== uid74275 CMP enrollment validation $(date -Is) =="
  echo "go: $(go version)"
  echo "GOCACHE=$GOCACHE GOPATH=$GOPATH"

  echo "== gofmt =="
  UNFORMATTED="$(gofmt -l cmp_enrollment_transaction.go cmd/cmpacceptance/main.go tests/extra_acceptance_contract_test.go tests/test_cmp_enrollment_transaction_test.go)"
  if [[ -n "$UNFORMATTED" ]]; then
    echo "unformatted files: $UNFORMATTED"
    exit 1
  fi
  echo "gofmt OK"

  echo "== go vet =="
  go vet ./...

  echo "== official + extra tests, count=20 =="
  go test ./... -count=20

  echo "== race tests =="
  go test -race ./... -count=1

  echo "== build acceptance CLI =="
  go build -o /tmp/uid74275-cmpacceptance ./cmd/cmpacceptance

  echo "== quantitative acceptance run =="
  /tmp/uid74275-cmpacceptance \
    --rounds=1000 \
    --storm-workers=1000 \
    --poll-limit=64 \
    --slot-limit=4096 \
    --registrations=5000 \
    --chaos=3s \
    --report artifacts/cmp-acceptance-latest.json \
    --trace artifacts/cmp-trace-latest.jsonl \
    --snapshot artifacts/cmp-state-latest.snapshot \
    --cpu-profile artifacts/uid74275-cmp-cpu-latest.prof \
    --runtime-trace artifacts/uid74275-cmp-trace-latest.out

  echo "== fresh-process restart verification =="
  /tmp/uid74275-cmpacceptance --verify-snapshot artifacts/cmp-state-latest.snapshot

  echo "== race-enabled acceptance CLI =="
  go build -race -o /tmp/uid74275-cmpacceptance-race ./cmd/cmpacceptance
  /tmp/uid74275-cmpacceptance-race \
    --rounds=200 \
    --storm-workers=256 \
    --poll-limit=64 \
    --slot-limit=4096 \
    --registrations=2000 \
    --chaos=1s \
    --report artifacts/cmp-acceptance-race.json \
    --trace artifacts/cmp-trace-race.jsonl \
    --snapshot artifacts/cmp-state-race.snapshot

  echo "== race CLI fresh-process restart =="
  /tmp/uid74275-cmpacceptance-race --verify-snapshot artifacts/cmp-state-race.snapshot

  echo "== CPU profile top =="
  go tool pprof -top -nodecount=20 artifacts/uid74275-cmp-cpu-latest.prof || true

  echo "== validation PASS $(date -Is) =="
} 2>&1 | tee "$LOG" artifacts/validation-latest.log

echo "Wrote $LOG and artifacts/validation-latest.log"
