#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="${MUTATION_OUT:-$ROOT/artifacts/verification/mutation-run-$(date +%Y%m%d-%H%M%S)}"
mkdir -p "$OUT"
export GOCACHE="${GOCACHE:-/tmp/uid74327-go-cache}"
export GOPATH="${GOPATH:-/tmp/uid74327-go-path}"

copy_project() {
  local dir="$1"
  mkdir -p "$dir/cmd/jumpverify" "$dir/tests"
  cp "$ROOT/go.mod" "$ROOT/README.md" "$dir/"
  cp "$ROOT/jump_intent_buffer.go" \
     "$ROOT/jump_acceptance_test.go" \
     "$ROOT/jump_extra_acceptance_test.go" "$dir/"
  cp "$ROOT/cmd/jumpverify/main.go" "$dir/cmd/jumpverify/main.go"
  cp "$ROOT/tests/test_jump_intent_buffer_test.go" "$dir/tests/test_jump_intent_buffer_test.go"
}

mutate_source() {
  local case_name="$1"
  local source="$2"
  python3 - "$case_name" "$source" <<'PY'
import sys

case_name, source_path = sys.argv[1], sys.argv[2]
text = open(source_path, encoding="utf-8").read()

replacements = {
    "landing-order": (
        """\tif !j.stunned && !j.climbing && j.bufferRemainingLocked() > 0 {
\t\tj.clearBufferLocked()
\t\tj.startGroundJumpLocked(j.frame)
\t\treturn
\t}
\tj.clearBufferLocked()
""",
        """\tj.clearBufferLocked()
""",
    ),
    "cut": (
        "j.velocity = j.velocity * cutPercent / 100",
        "j.velocity = j.velocity",
    ),
    "coyote-reopen": (
        "\tj.stats.AirJumps++\n",
        "\tj.stats.AirJumps++\n\tj.coyoteDeadline = deadlineForFrame(frame, j.cfg.CoyoteFrames)\n",
    ),
    "air-reset": (
        "\tj.airJumpsUsed = 0\n\tj.coyoteDeadline = 0\n",
        "\tj.coyoteDeadline = 0\n",
    ),
    "forbidden-queue": (
        """\tif j.stunned || j.climbing {
\t\tj.stats.Rejected++
\t\treturn fallback, ErrJumpForbidden
\t}
""",
        """\tif j.stunned || j.climbing {
\t\tj.bufferDeadline = deadlineForFrame(req.Frame, j.cfg.BufferFrames)
\t\tj.bufferRequestID = req.RequestID
\t\tj.stats.Buffered++
\t\treturn j.adjudicationResultLocked(req, false, true, 0), nil
\t}
""",
    ),
}

old, new = replacements[case_name]
count = text.count(old)
if count != 1:
    raise SystemExit(f"mutation {case_name} pattern count={count}, want 1")
open(source_path, "w", encoding="utf-8").write(text.replace(old, new))
PY
}

check_case() {
  local name="$1"
  local mutation="$2"
  local package="$3"
  local regex="$4"
  local marker="$5"
  local dir
  dir="$(mktemp -d /tmp/uid74327-mutation-XXXXXX)"
  copy_project "$dir"
  mutate_source "$mutation" "$dir/jump_intent_buffer.go"

  set +e
  (cd "$dir" && go test "$package" -run "$regex" -count=1 -v) >"$OUT/$name.log" 2>&1
  local status=$?
  set -e

  rm -rf "$dir"
  if [[ "$status" -eq 0 ]]; then
    echo "MUTATION NOT DETECTED: $name" >&2
    tail -80 "$OUT/$name.log" >&2
    exit 1
  fi
  if ! grep -Eq "$marker" "$OUT/$name.log"; then
    echo "MUTATION FAILURE DID NOT MATCH EXPECTED SYMPTOM: $name" >&2
    cat "$OUT/$name.log" >&2
    exit 1
  fi
  echo "DETECTED $name: $OUT/$name.log"
}

check_case landing-order landing-order . \
  '^TestLandingFrameConsumesBufferReceivedTwoFramesEarly$' \
  'landing-frame pose|FAIL'
check_case cut cut ./tests \
  '^TestReleaseJumpCutsRiseOnlyOnce$' \
  'velocity after cut = 16, want 6'
check_case coyote-reopen coyote-reopen . \
  '^TestAirJumpDoesNotReopenCoyoteAndResetsOnLanding$' \
  'coyote=5, want left 0 velocity16 coyote closed'
check_case air-reset air-reset . \
  '^TestAirJumpDoesNotReopenCoyoteAndResetsOnLanding$' \
  'air-left=0 coyote=0, want true/1/0'
check_case forbidden-queue forbidden-queue . \
  '^TestForbiddenStatesDoNotDeferRequests$' \
  'request 0 error = <nil>, want ErrJumpForbidden'
check_case forbidden-queue-stress forbidden-queue . \
  '^TestMixedRequestAcceptanceTenThousand$' \
  'IllegalBufferedState:[1-9]|ForbiddenDeferred:[1-9]'

echo "ALL MUTATION CHECKS DETECTED: $OUT"
