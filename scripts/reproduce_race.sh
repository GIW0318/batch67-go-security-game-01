#!/usr/bin/env bash
set -u

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$ROOT_DIR"

OUT="${1:-artifacts/validation/repro-$(date +%Y%m%d-%H%M%S)}"
mkdir -p "$OUT"
REPRO_DIR="$(mktemp -d "${TMPDIR:-/tmp}/otp-race-repro.XXXXXX")"
trap 'rm -rf "$REPRO_DIR"' EXIT
export GOCACHE="${GOCACHE:-/tmp/feedback-go-build}"
export GOTOOLCHAIN=local

cat > "$REPRO_DIR/main.go" <<'EOF'
package main

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
)

type splitCheckAndAdvance struct {
	counter int
}

func (v *splitCheckAndAdvance) accept(counter int) bool {
	current := v.counter
	if counter <= current {
		return false
	}
	runtime.Gosched()
	v.counter = counter
	return true
}

func main() {
	const workers = 64
	const rounds = 20
	multiAcceptRounds := 0
	totalAccepts := int64(0)

	for round := 0; round < rounds; round++ {
		verifier := &splitCheckAndAdvance{}
		start := make(chan struct{})
		var wg sync.WaitGroup
		var accepted int64

		for worker := 0; worker < workers; worker++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if verifier.accept(1) {
					atomic.AddInt64(&accepted, 1)
				}
			}()
		}
		close(start)
		wg.Wait()

		totalAccepts += accepted
		if accepted > 1 {
			multiAcceptRounds++
		}
		fmt.Printf("round=%02d same-counter submissions=%d accepted=%d high_water=%d\n", round+1, workers, accepted, verifier.counter)
	}

	fmt.Printf("NAIVE_CONTROL rounds=%d rounds_with_multiple_accepts=%d total_accepts=%d expected_one_per_round=%d\n", rounds, multiAcceptRounds, totalAccepts, rounds)
	if multiAcceptRounds == 0 {
		fmt.Println("NAIVE_CONTROL did not reproduce the split check/advance race")
	}
}
EOF
cp "$REPRO_DIR/main.go" "$OUT/naive-check-then-act.main.go.txt"

echo "[repro] Running deliberately split check-and-advance control..."
go run "$REPRO_DIR/main.go" 2>&1 | tee "$OUT/naive-check-then-act.log"

echo "[repro] Running the same control under the race detector..."
if go run -race "$REPRO_DIR/main.go" > "$OUT/naive-race.log" 2>&1; then
	echo "race control completed without a reported race" | tee "$OUT/naive-race-status.txt"
else
	raceStatus=$?
	echo "race detector reproduced unsynchronized state access (go run exit=$raceStatus)" | tee "$OUT/naive-race-status.txt"
	grep -E 'WARNING: DATA RACE|^---|^exit status|splitCheckAndAdvance' "$OUT/naive-race.log" | head -40 | tee -a "$OUT/naive-race-status.txt" || true
fi

echo "[repro] Secure production verifier: concurrent identical OTP..."
go test ./tests -run 'TestAcceptanceConcurrentSameOTPExactlyOneAccept|TestConcurrentVerifySameOtpSingleSuccess' -count=1 -v 2>&1 | tee "$OUT/secure-same-otp.log"

echo "[repro] Evidence directory: $OUT"
