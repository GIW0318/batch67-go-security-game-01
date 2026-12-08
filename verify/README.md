# Ladder climb arbiter — verification harness

Black-box acceptance harness for `gsb/batch67-go-game-dev-04`
(`ladder_climb_arbiter.go`). It drives the public API exactly like the
acceptance simulation would, samples every state transition, writes a JSONL
trace and runs concurrency pressure.

## Run

```bash
# Unit + race tests + all harness scenarios (uses a writable GOCACHE fallback)
./scripts/verify.sh

# Just the sampled target scenarios with a trace
GOCACHE=/tmp/gocache go run ./verify -mode=targets \
  -trace=artifacts/ladder_trace.jsonl

# Long race-enabled pressure run
GOCACHE=/tmp/gocache go run -race ./verify -mode=stress \
  -workers=48 -seconds=25

# Quota contention only / bug-model detector self-check
GOCACHE=/tmp/gocache go run ./verify -mode=contention
GOCACHE=/tmp/gocache go run ./verify -mode=bugdemo

# Repeatable Go-level checks (also executed by `go test ./...`)
GOCACHE=/tmp/gocache go test ./... -count=1
GOCACHE=/tmp/gocache go test -race ./... -count=1
```

Note: in the feedback container the default `GOCACHE` under the relay HOME is
read-only; export `GOCACHE=/tmp/gocache` (the script does this automatically).

## Threshold mapping

| Acceptance threshold | Harness check | Measured |
| --- | --- | --- |
| Segment quota adjudicated by cap, never > 2 | `quota-adjudicated-to-ceiling`, `quota-never-exceeds-two`, contention audit | `Quota=3 -> 2`; 64 concurrent entries: 1 claim / 63 queued |
| Waiters snap 0 times while full | `waiters-snapped-zero-times` (per-sample `PhaseWaiting && X==center`) | `waiter_snap_while_waiting = 0` |
| Waiters do not move before a slot frees | `waiters-no-early-position-change` | `waiter_position_changes_while_waiting = 0` |
| Replacement delay 0 frames | `promotion-zero-delay-snap`, `frame-slot-release-zero-delay`, contention drain | `max_promotion_delay_frames = 0` |
| Single-frame advance <= 4 | `per-frame-step-le-4` over randomized + clamped probes | `efficiency_max_step_units = 4` |
| Progress always in `[0, segment height]` | `progress-within-segment` + stress monitor/audit | `0` violations |
| Top mantle <= 6 frames | `mantle-completes-within-6-frames`, blocked recovery | clear exit `1` frame; blocked top->free `3` |
| Online stability (no crash/deadlock/leak) | `concurrent-online-stress` under `-race` | final code: 291,079 ops / 48 workers / 20s, plus 64,000-op/32-worker campaign: 0 panics, 0 races, 0 invariant errors, goroutines 3->1; `go test ./... -count=20` clean |
| Edge cases (nil/dup/out-of-range/interleaving) | `snapshot-restore-continuity`, `boundary-error-matrix`, `quota-entry-contention` | all pass; malformed snapshots -> `ErrBadSnapshot` atomically |

## Trace analysis

`artifacts/ladder_trace.jsonl` is one JSON object per sampled event/state.
Independent checks, e.g.:

```bash
jq -r 'select(.kind=="sample" and .phase=="waiting") | [.frame,.entity,.x] | @tsv' \
  artifacts/ladder_trace.jsonl
jq -r 'select(.op=="eff-climb") | .note' artifacts/ladder_trace.jsonl \
  | sed -n 's/.*delta=\([0-9-]*\).*/\1/p' | sort -n | tail -1
```

## Bug-model self-check

`-mode=bugdemo` runs a small naive model containing the seven described
defects (missing centre snap, quota over-admit, early waiter drift, mantle
without exit space, VY zeroed on Leave, unbounded step, progress reset after
restore) and confirms the same sampling predicates detect all seven classes.
This validates that the verification approach can actually reproduce the
brief's symptoms; the real arbiter then measures clean against them.
