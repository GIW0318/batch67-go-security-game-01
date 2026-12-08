#!/usr/bin/env bash
# Mutation verification: inject the two reported incident classes into a
# throwaway copy of the implementation and confirm the acceptance harness
# detects them (the targeted tests MUST fail). Logs land in artifacts/acceptance.
set -u
cd "$(dirname "$0")/.."
export GOCACHE="${GOCACHE:-/tmp/gsb-aspa-go-cache}"
export GOPATH="${GOPATH:-/tmp/gsb-aspa-go-path}"
mkdir -p "$GOCACHE" "$GOPATH" artifacts/acceptance
ART="artifacts/acceptance"
SRC="$(pwd)"
PY="${PYTHON:-python3}"

make_copy() {
  local name="$1"
  local dst="/tmp/aspa-mut-${name}-$$"
  rm -rf "$dst"
  mkdir -p "$dst"
  # Copy source without VCS/cache/evidence noise.
  tar --exclude='./.git' --exclude='./artifacts' --exclude='./.gocache' \
      -C "$SRC" -cf - . | tar -C "$dst" -xf -
  echo "$dst"
}

# ---- Mutation A: terminal-source-only adjudication (skip interior hops) ----
DST_A="$(make_copy terminal)"
"$PY" - "$DST_A/aspa_route_leak_gate.go" <<'PY'
import sys
p = sys.argv[1]
s = open(p).read()
old = """		hop := HopVerdict{DownstreamAS: downstreamAS, UpstreamAS: upstreamAS}
		scope, scopePublished := table[downstreamAS]"""
new = """		hop := HopVerdict{DownstreamAS: downstreamAS, UpstreamAS: upstreamAS}
		if index+1 < len(path)-1 { // MUTATION-A: only the terminal hop is judged
			hops = append(hops, HopVerdict{DownstreamAS: downstreamAS, UpstreamAS: upstreamAS, Authorized: true})
			continue
		}
		scope, scopePublished := table[downstreamAS]"""
assert old in s, "mutation A anchor not found"
open(p, "w").write(s.replace(old, new, 1))
print("mutation A applied")
PY
( cd "$DST_A" && go test ./verify -run 'TestHeadlineAdversarial100k' -count=1 -v -timeout 120s ) > "$ART/mutation-terminal.log" 2>&1
A_RC=$?
( cd "$DST_A" && go test . -run 'TestAcceptanceMiddleHopCheckedAcrossGenerations' -count=1 -v ) >> "$ART/mutation-terminal.log" 2>&1
A_RC2=$?
rm -rf "$DST_A"
if grep -q 'FALSE ACCEPTS=[1-9]' "$ART/mutation-terminal.log" && { [ "$A_RC" -ne 0 ] || [ "$A_RC2" -ne 0 ]; }; then
  echo "MUTATION_A_DETECTED: terminal-only hop skip caught (headline/test failures logged)"
else
  echo "MUTATION_A_MISSED" >&2; exit 1
fi

# ---- Mutation B: generation swap keeps pinned stale verdicts ----
DST_B="$(make_copy stale-pin)"
"$PY" - "$DST_B/aspa_route_leak_gate.go" <<'PY'
import sys
p = sys.argv[1]
s = open(p).read()
old = """	g.fallback = false
	g.pinned = make(map[string]PrefixVerdict)
	g.stats.Generation = generation"""
new = """	g.fallback = false
	// MUTATION-B: pinned conclusions survive the generation swap
	g.stats.Generation = generation"""
assert old in s, "mutation B anchor not found"
open(p, "w").write(s.replace(old, new, 1))
print("mutation B applied")
PY
( cd "$DST_B" && go test ./tests -run 'TestGenerationSwapInvalidatesPinnedResults' -count=1 -v ) > "$ART/mutation-stale-pin.log" 2>&1
B_RC=$?
( cd "$DST_B" && go test ./verify -run 'TestGenerationChurnAndRollback' -count=1 -v ) >> "$ART/mutation-stale-pin.log" 2>&1
B_RC2=$?
rm -rf "$DST_B"
if { [ "$B_RC" -ne 0 ] || [ "$B_RC2" -ne 0 ]; } && grep -Eq 'FAIL|pinned result survived|pin_survived_swap=[1-9]' "$ART/mutation-stale-pin.log"; then
  echo "MUTATION_B_DETECTED: stale pinned generation caught by contract + churn harness"
else
  echo "MUTATION_B_MISSED" >&2; exit 1
fi

echo "MUTATION_CHECK_OK"
