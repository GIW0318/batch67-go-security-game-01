#!/usr/bin/env bash
set -u

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

export GOCACHE="${GOCACHE:-/tmp/uid74302-gocache}"
export GOTMPDIR="${GOTMPDIR:-/tmp}"
mkdir -p "$GOCACHE" "$GOTMPDIR" artifacts/acceptance
OUT="artifacts/acceptance"
GOFILE="macos_tcc_consent_gate.go"
CORRECT_BACKUP="$(mktemp /tmp/uid74302-correct-gate.XXXXXX.go)"
cp "$GOFILE" "$CORRECT_BACKUP"

restore_correct() {
  cp "$CORRECT_BACKUP" "$ROOT/$GOFILE"
  rm -f "$CORRECT_BACKUP"
}
trap restore_correct EXIT

run_mutation() {
  local name="$1"
  local test_regex="$2"
  local mutate="$3"
  cp "$CORRECT_BACKUP" "$GOFILE"
  eval "$mutate"
  gofmt -w "$GOFILE"

  set +e
  go test ./tests/acceptance -run "$test_regex" -count=1 -v > "$OUT/mutation-$name.log" 2>&1
  local status=$?
  set -e

  echo "mutation=$name test=$test_regex caught_exit=$status"
  rg -n "false allow count|budget invariant violations|max records scanned|FAIL|panic:|DATA RACE" "$OUT/mutation-$name.log" | tail -12 || true
  if [ "$status" -eq 0 ]; then
    echo "ERROR: mutation $name was not caught" >&2
    exit 1
  fi
}

set -e

run_mutation \
  revocation-bypass \
  '^TestAcceptanceMixed100kZeroFalseAllow$' \
  "sed -i 's/if slot.Record.Revoked {/if false \&\& slot.Record.Revoked {/' '$GOFILE'"

run_mutation \
  requirement-change-allow \
  '^TestAcceptanceMixed100kZeroFalseAllow$' \
  "python3 - <<'PY'
from pathlib import Path
p = Path('$GOFILE')
s = p.read_text()
old = '''\tverdict.Decision = DecisionPending
\tverdict.Prompted = true
\tverdict.Reason = ReasonRequirementChanged
\treturn verdict, nil
'''
new = '''\tverdict.Decision = DecisionAllowed
\tverdict.Prompted = false
\tverdict.Reason = ReasonAllowed
\treturn verdict, nil
'''
if old not in s:
    raise SystemExit('mutation target block not found')
p.write_text(s.replace(old, new, 1))
PY"

run_mutation \
  pending-budget-bypass \
  '^TestAcceptancePendingBudgetHoldsUnder64Concurrent$' \
  "sed -i 's/if g.stats.Pending >= g.cfg.MaxPending {/if false \&\& g.stats.Pending >= g.cfg.MaxPending {/g' '$GOFILE'"

restore_correct
trap - EXIT

GOCACHE="$GOCACHE" GOTMPDIR="$GOTMPDIR" go test ./... -count=1 > "$OUT/mutation-restored.log" 2>&1
cat "$OUT/mutation-restored.log"
echo "mutation checks completed; correct implementation restored"
