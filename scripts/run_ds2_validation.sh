#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${REPO_ROOT}"

export GOCACHE="${GOCACHE:-/tmp/ds2-gocache}"
export GOPATH="${GOPATH:-/tmp/ds2-gopath}"
export GOTMPDIR="${GOTMPDIR:-/tmp}"
mkdir -p "${GOCACHE}" "${GOPATH}" "${GOTMPDIR}"

RUN_DIR="${RUN_DIR:-artifacts/verification/fresh-$(date +%Y%m%d-%H%M%S)}"
mkdir -p "${RUN_DIR}"
exec > >(tee "${RUN_DIR}/validation.log") 2>&1

section() {
  printf '\n===== %s | %s =====\n' "$*" "$(date -Is)"
}

assert_mixed_report() {
  python3 - "$1/mixed-report.json" "$2" <<'PY'
import json
import sys

path, seed = sys.argv[1], sys.argv[2]
with open(path, encoding="utf-8") as handle:
    report = json.load(handle)
assert report["requests"] == 100000, report["requests"]
assert report["mixed_miss_count"] == 0, report["mixed_miss_count"]
assert report["unexpected_count"] == 0, report["unexpected_count"]
assert not report.get("audit_error"), report.get("audit_error")
assert report["pass"] is True, report
print(f"mixed seed={seed}: requests=100000 misses=0 unexpected=0 audit=clean p99_within={report['p99_within_limit']}")
PY
}

assert_latency_report() {
  python3 - "$1/latency-report.json" "$2" <<'PY'
import json
import sys

path, name = sys.argv[1], sys.argv[2]
with open(path, encoding="utf-8") as handle:
    report = json.load(handle)
p99 = report["issue_p99"]
assert report["pass"] is True, report
assert not report.get("audit_error"), report.get("audit_error")
assert p99 <= 20_000_000, p99
print(f"latency {name}: samples={report['total_samples']} issue_p99={p99 / 1_000_000:.3f}ms limit=20ms pass=True")
PY
}

section "environment"
go version
uname -a
printf 'CPUs=%s\n' "$(nproc)"
cat /sys/fs/cgroup/cpu.max 2>/dev/null || true
df -h "${REPO_ROOT}" /tmp | sed -n '1,3p'

section "gofmt"
unformatted="$(gofmt -l ds2_challenge_flow.go acceptance cmd tests scripts 2>/dev/null || true)"
if [[ -n "${unformatted}" ]]; then
  printf '%s\n' "${unformatted}"
  echo "gofmt: formatting issues found" >&2
  exit 1
fi
echo "gofmt clean"

section "go vet"
go vet ./...

section "official tests repeated ${OFFICIAL_COUNT:-20}"
go test ./tests -count="${OFFICIAL_COUNT:-20}"

section "all package tests"
go test ./... -count=1

section "race detector all packages"
go test -race ./... -count=1

section "256-goroutine storm race repeat ${STORM_COUNT:-20}"
go test -race ./tests \
  -run 'TestDS2Concurrent(SameChallengeAndAuthStorm|BindingMismatchStorm)' \
  -count="${STORM_COUNT:-20}"

section "build acceptance CLI"
go build -buildvcs=false -o "${RUN_DIR}/ds2accept" ./cmd/ds2accept

section "100k mixed requests per seed: ${MIXED_SEEDS:-42 74277 20261209}"
for seed in ${MIXED_SEEDS:-42 74277 20261209}; do
  mixed_dir="${RUN_DIR}/mixed-seed-${seed}"
  mkdir -p "${mixed_dir}"
  "${RUN_DIR}/ds2accept" \
    -mode=mixed \
    -requests=100000 \
    -workers=256 \
    -seed="${seed}" \
    -artifact-dir="${mixed_dir}" \
    -events="${mixed_dir}/events.jsonl" \
    >"${mixed_dir}/stdout.log" 2>&1
  assert_mixed_report "${mixed_dir}" "${seed}"
done

section "latency acceptance at 200 and 256 workers with profiles/trace"
latency_200="${RUN_DIR}/latency-200"
mkdir -p "${latency_200}"
"${RUN_DIR}/ds2accept" -mode=latency -workers=200 -latency-samples=500 \
  -artifact-dir="${latency_200}" \
  -cpu-profile="${latency_200}/cpu.prof" \
  -mutex-profile="${latency_200}/mutex.prof" \
  -trace="${latency_200}/lat.trace" \
  >"${latency_200}/stdout.log" 2>&1
assert_latency_report "${latency_200}" "200w-100k"

latency_256="${RUN_DIR}/latency-256"
mkdir -p "${latency_256}"
"${RUN_DIR}/ds2accept" -mode=latency -workers=256 -latency-samples=400 \
  -artifact-dir="${latency_256}" \
  -cpu-profile="${latency_256}/cpu.prof" \
  -mutex-profile="${latency_256}/mutex.prof" \
  -trace="${latency_256}/lat.trace" \
  >"${latency_256}/stdout.log" 2>&1
assert_latency_report "${latency_256}" "256w-102400"

section "200-worker latency repeats x${LATENCY_REPEAT:-5}"
for repeat in $(seq 1 "${LATENCY_REPEAT:-5}"); do
  repeat_dir="${RUN_DIR}/repeat-200-${repeat}"
  mkdir -p "${repeat_dir}"
  "${RUN_DIR}/ds2accept" -mode=latency -workers=200 -latency-samples=500 \
    -artifact-dir="${repeat_dir}" >"${repeat_dir}/stdout.log" 2>&1
  assert_latency_report "${repeat_dir}" "repeat-${repeat}"
done

section "soak ${SOAK_DURATION:-20s} at 256 workers"
soak_dir="${RUN_DIR}/soak"
mkdir -p "${soak_dir}"
"${RUN_DIR}/ds2accept" -mode=soak -workers=256 -soak="${SOAK_DURATION:-20s}" \
  -artifact-dir="${soak_dir}" >"${soak_dir}/stdout.log" 2>&1
python3 - "${soak_dir}/soak-report.json" <<'PY'
import json
import sys

with open(sys.argv[1], encoding="utf-8") as handle:
    report = json.load(handle)
assert report["pass"] is True, report
last = report.get("last_report") or {}
assert last.get("mixed_miss_count", 0) == 0, last
assert last.get("unexpected_count", 0) == 0, last
assert not last.get("audit_error"), last.get("audit_error")
print(f"soak: batches={report['batches']} requests={report['requests']} pass=True")
PY

section "write run summary"
python3 - "${RUN_DIR}" <<'PY'
import json
import pathlib
import sys

run = pathlib.Path(sys.argv[1])

def load(path):
    try:
        with path.open(encoding="utf-8") as handle:
            return json.load(handle)
    except FileNotFoundError:
        return None

mixed = []
for path in sorted((run / "mixed-seed-").parent.glob("mixed-seed-*/mixed-report.json")):
    report = load(path)
    mixed.append({
        "seed": report["seed"],
        "requests": report["requests"],
        "misses": report["mixed_miss_count"],
        "unexpected": report["unexpected_count"],
        "audit_error": report.get("audit_error", ""),
        "pass": report["pass"],
        "elapsed_ns": report["elapsed"],
    })

latency = []
for path in sorted(run.glob("latency-*/latency-report.json")) + sorted(run.glob("repeat-200-*/latency-report.json")):
    report = load(path)
    latency.append({
        "run": path.parent.name,
        "workers": report["workers"],
        "samples": report["total_samples"],
        "issue_p99_ns": report["issue_p99"],
        "pass": report["pass"],
        "audit_error": report.get("audit_error", ""),
    })

soak = load(run / "soak" / "soak-report.json")
mutations = load(run / "mutation-repro" / "summary.json")
summary = {"mixed": mixed, "latency": latency, "soak": soak, "mutation_repro": mutations}
(run / "summary.json").write_text(json.dumps(summary, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")

lines = ["# DS2 validation summary", ""]
lines.append("## Mixed acceptance")
lines.append("| seed | requests | misses | unexpected | audit | pass |")
lines.append("|---:|---:|---:|---:|---|---|")
for item in mixed:
    lines.append(f"| {item['seed']} | {item['requests']} | {item['misses']} | {item['unexpected']} | {item['audit_error'] or 'clean'} | {item['pass']} |")
lines.append("")
lines.append("## Issuance latency")
lines.append("| run | workers | samples | P99 ms | pass |")
lines.append("|---|---:|---:|---:|---|")
for item in latency:
    lines.append(f"| {item['run']} | {item['workers']} | {item['samples']} | {item['issue_p99_ns'] / 1e6:.3f} | {item['pass']} |")
lines.append("")
if soak:
    lines.append(f"## Soak\n\n- duration: `{soak['duration']}` ns\n- batches: `{soak['batches']}`\n- requests: `{soak['requests']}`\n- pass: `{soak['pass']}`\n")
if mutations:
    lines.append("## Mutation reproduction")
    for name, item in mutations.items():
        lines.append(f"- `{name}`: misses={item['mixed_miss_count']}, unexpected={item['unexpected_count']}, pass={item['pass']}")
    lines.append("")
(run / "SUMMARY.md").write_text("\n".join(lines), encoding="utf-8")
print(run / "SUMMARY.md")
PY

section "ALL VALIDATION STEPS PASSED"
echo "Run directory: ${RUN_DIR}"
echo "Summary: ${RUN_DIR}/SUMMARY.md"
