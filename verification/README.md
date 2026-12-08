# Runtime verification harness

This package turns the task's two acceptance goals into executable,
repeatable checks driven through the public API of `gsb/batch67-go-safety-net-12`.

## What it checks

- `TestFixedGateMeetsAcceptanceThresholds` runs the same attack matrix used by
  the CLI at unit scale and asserts:
  - token replay: **0** scalar/element compute passes and **0** primitive ops
    in the replay phase, rejection rate `1.0`, zero PMK writes;
  - out-of-set group (`21`/`99`/`0`/`65535`): `ErrGroupRejected` for every
    input, peer reaches `aborted`, zero computation, zero PMK writes;
  - confirm mismatch: `ErrConfirmMismatch` for every input, exchange aborted
    with scalar/element wiped, and all three stale-commitment reuse probes
    (`DeriveConfirm`, stale `Confirm`, replayed commit frame) blocked;
  - per-address budget: with `MaxAttempts=4`, each address performs at most 4
    compute passes across 10 consecutive Begin+Submit cycles and the extra
    cycles receive `attempt-limit` verdicts;
  - happy path: every address still completes Begin → commit → DeriveConfirm
    → Confirm and caches exactly one PMK.
- `TestNaiveReferenceReproducesThreeDefects` drives `NaiveGate`, a deliberately
  vulnerable reference that replays everything, silently downgrades groups,
  and keeps the commitment after a confirm mismatch. It must exhibit all three
  defects, proving the measurements have teeth.
- `TestSampledReplayStorm` + `StartSampler` run concurrent replays under a
  1 ms counter sampler and assert every sampled window has zero new compute.
- `TestConcurrentInterleavingStable` runs 16 workers × 300 mixed operations on
  private address pools and 16 workers × 300 operations on one shared address
  under `go test -race`; no panics, map bounds hold, goroutine count stable.
- `TestBoundaryInputs` covers empty/blank addresses and tokens, nil/short/zero
  scalars and elements, group boundary values, nil/truncated confirms, unknown
  peers, duplicate Begin generations and atomic snapshot restore.
- `bench_test.go` provides `BenchmarkValidCommit`,
  `BenchmarkReplayZeroCompute`, `BenchmarkBadGroupReject` and
  `BenchmarkConcurrentMixed` for pprof sampling.

## CLI

```bash
go run ./cmd/sae-verify --mode fixed \
  --addresses 300 --replays 64 --workers 64 --soak-duration 20s \
  --cpuprofile artifacts/verification/cpu.prof \
  --trace artifacts/verification/trace.out \
  --samples artifacts/verification/samples.jsonl \
  --report artifacts/verification/report.json
```

Modes: `fixed` (production gate + load evidence; exits non-zero on any
threshold violation), `baseline` (vulnerable reference; self-checks that all
three defects reproduce), `both`.

## Full protocol

```bash
bash scripts/run_verification.sh
```

The script repeats the contract suite (`tests/` ×30), the harness tests ×10,
runs the race detector, benchmarks with pprof, and executes the CLI acceptance
and large-stress runs; logs and profiles land in `artifacts/verification/`.
