#!/usr/bin/env bash
set -euo pipefail

# =============================================================================
# Acceptance Test Suite (TDD): Issue #98
# metrics-collector Go subcommand & Strangler Fig Python wrapper
# =============================================================================
# Validates Happy Path and Edge Cases / Failure Modes in isolated mktemp -d
# environments with deterministic fixtures.
# =============================================================================

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
WRAPPER="$REPO_ROOT/scripts/pipeline/metrics-collector.py"

PASSED=0
FAILED=0

pass() {
  echo "  [PASS] $1"
  PASSED=$((PASSED + 1))
}

fail() {
  echo "  [FAIL] $1"
  FAILED=$((FAILED + 1))
}

TMP_ROOT="$(mktemp -d)"
trap 'rm -rf "$TMP_ROOT"' EXIT

export AIDD_REPO_ROOT="$REPO_ROOT"
export AIDD_CACHE_DIR="${AIDD_CACHE_DIR:-$TMP_ROOT/cache}"
export AIDD_PREFER_LOCAL_BUILD="${AIDD_PREFER_LOCAL_BUILD:-1}"

BRAIN_DIR="$TMP_ROOT/brain"
mkdir -p "$BRAIN_DIR"

create_transcript() {
  local cid="$1"
  local content="$2"
  local dir="$BRAIN_DIR/$cid/.system_generated/logs"
  mkdir -p "$dir"
  printf '%s\n' "$content" > "$dir/transcript.jsonl"
}

echo "========================================================================"
echo " [TEST] Issue #98: aidd metrics-collector & metrics-collector.py wrapper"
echo "========================================================================"

# =============================================================================
# SECTION 1: HAPPY PATH
# =============================================================================
echo ""
echo "--- 1. [HAPPY PATH] Terminal, Markdown, Ordering, Thousands & Duration ---"

# 1.1 Wrapper exists and is executable
if [[ -x "$WRAPPER" ]]; then
  pass "scripts/pipeline/metrics-collector.py exists and is executable"
else
  fail "scripts/pipeline/metrics-collector.py is missing or not executable"
fi

# Create deterministic transcript fixtures
create_transcript "cid-zeta" \
'{"created_at":"2026-01-10T10:00:00Z","input_tokens":1000,"output_tokens":250,"cache_read_tokens":500}
{"created_at":"2026-01-10T10:00:45.0Z","input_tokens":250,"output_tokens":100,"cache_read_tokens":200}'

create_transcript "cid-planner" \
'{"created_at":"2026-01-10T11:00:00Z","input_tokens":10000,"output_tokens":2000,"cache_read_tokens":3500}
{"created_at":"2026-01-10T11:01:30.5Z","input_tokens":2500,"output_tokens":500,"cache_read_tokens":1500}'

create_transcript "cid-coder" \
'{"created_at":"2026-01-10T12:00:00Z","input_tokens":500,"output_tokens":150,"cache_read_tokens":100}
{"created_at":"2026-01-10T12:00:12.5Z","input_tokens":500,"output_tokens":100,"cache_read_tokens":50}'

# 1.2 Terminal mode with --issue 42 and deterministic order (Zeta -> Planner -> Coder)
# First invocation triggers local build into AIDD_CACHE_DIR when AIDD_PREFER_LOCAL_BUILD=1
set +e
TERM_OUT="$("$WRAPPER" --agents '{"Zeta":"cid-zeta","Planner":"cid-planner","Coder":"cid-coder"}' --issue 42 --brain-dir "$BRAIN_DIR" 2>&1)"
TERM_RC=$?
set -e

# Reuse the binary cached in AIDD_CACHE_DIR for subsequent calls to keep tests fast
export AIDD_PREFER_LOCAL_BUILD=0

if [[ $TERM_RC -eq 0 ]]; then
  pass "Terminal mode exited with 0"
else
  fail "Terminal mode failed with rc=$TERM_RC: $TERM_OUT"
fi

BORDER_82="$(printf '=%.0s' $(seq 1 82))"
if grep -Fq "$BORDER_82" <<< "$TERM_OUT" \
  && grep -Fq "📊 RELATÓRIO DE TELEMETRIA DA ESTEIRA (ISSUE #42)" <<< "$TERM_OUT" \
  && grep -Fq "│" <<< "$TERM_OUT" \
  && grep -Fq "┼" <<< "$TERM_OUT" \
  && grep -Fq "TOTAL ESTEIRA" <<< "$TERM_OUT"; then
  pass "Terminal table renders 82-char borders, Unicode separators, header and TOTAL ESTEIRA"
else
  fail "Terminal table formatting mismatch: $TERM_OUT"
fi

# Verify deterministic ordering: Zeta line < Planner line < Coder line
ZETA_LINE="$(grep -n "Zeta" <<< "$TERM_OUT" | head -n1 | cut -d: -f1)"
PLANNER_LINE="$(grep -n "Planner" <<< "$TERM_OUT" | head -n1 | cut -d: -f1)"
CODER_LINE="$(grep -n "Coder" <<< "$TERM_OUT" | head -n1 | cut -d: -f1)"
if [[ -n "$ZETA_LINE" && -n "$PLANNER_LINE" && -n "$CODER_LINE" ]] \
  && (( ZETA_LINE < PLANNER_LINE && PLANNER_LINE < CODER_LINE )); then
  pass "Deterministic JSON key order preserved (Zeta -> Planner -> Coder)"
else
  fail "Agent ordering not preserved (Zeta=$ZETA_LINE, Planner=$PLANNER_LINE, Coder=$CODER_LINE)"
fi

# Verify thousands separator and duration formatting (<60s and >=60s)
if grep -Fq "1,250" <<< "$TERM_OUT" \
  && grep -Fq "12,500" <<< "$TERM_OUT" \
  && grep -Fq "14,750" <<< "$TERM_OUT" \
  && grep -Fq "45.0s" <<< "$TERM_OUT" \
  && grep -Fq "1m 30.5s" <<< "$TERM_OUT" \
  && grep -Fq "2m 28.0s" <<< "$TERM_OUT"; then
  pass "Thousands separator (,) and duration formats (Y.Ys and Xm Y.Ys) verified"
else
  fail "Numbers or duration formatting mismatch in terminal output: $TERM_OUT"
fi

# 1.3 Markdown mode with AIDD_BRAIN_DIR fallback
set +e
MD_OUT="$(AIDD_BRAIN_DIR="$BRAIN_DIR" "$WRAPPER" --agents '{"Zeta":"cid-zeta","Planner":"cid-planner"}' --issue 42 --markdown 2>&1)"
MD_RC=$?
set -e

if [[ $MD_RC -eq 0 ]] \
  && grep -Fq "### 📊 Telemetria de Execução dos Agentes - Issue #42" <<< "$MD_OUT" \
  && grep -Fq "| Agente | Duração | Input Tokens | Output Tokens | Cache Read | Total Tokens |" <<< "$MD_OUT" \
  && grep -Fq "| **Zeta** | 45.0s | 1,250 | 350 | 700 | 1,600 |" <<< "$MD_OUT" \
  && grep -Fq "| **Planner** | 1m 30.5s | 12,500 | 2,500 | 5,000 | 15,000 |" <<< "$MD_OUT" \
  && grep -Fq "| **TOTAL** | **2m 15.5s** | **13,750** | **2,850** | **5,700** | **16,600** |" <<< "$MD_OUT"; then
  pass "Markdown mode and AIDD_BRAIN_DIR fallback produce exact GFM table"
else
  fail "Markdown mode failed (rc=$MD_RC): $MD_OUT"
fi

# =============================================================================
# SECTION 2: EDGE CASES & FAILURE MODES
# =============================================================================
echo ""
echo "--- 2. [EDGE CASES] Invalid --agents, Corrupt Transcripts, 0/1 Timestamps, Missing CID ---"

# 2.1 Missing --agents
set +e
ERR_OUT="$("$WRAPPER" --issue 42 2>&1)"
ERR_RC=$?
set -e
if [[ $ERR_RC -eq 1 ]] && grep -Fq -- "--agents" <<< "$ERR_OUT"; then
  pass "Missing --agents exits 1 with diagnostic"
else
  fail "Missing --agents expected rc=1, got rc=$ERR_RC: $ERR_OUT"
fi

# 2.2 Malformed JSON --agents '{bad'
set +e
ERR_OUT="$("$WRAPPER" --agents '{bad' 2>&1)"
ERR_RC=$?
set -e
if [[ $ERR_RC -eq 1 ]] && grep -Fq "Erro ao parsear --agents JSON:" <<< "$ERR_OUT"; then
  pass "Malformed --agents '{bad' exits 1 with diagnostic"
else
  fail "Malformed --agents expected rc=1, got rc=$ERR_RC: $ERR_OUT"
fi

# 2.3 Array JSON --agents '[]'
set +e
ERR_OUT="$("$WRAPPER" --agents '[]' 2>&1)"
ERR_RC=$?
set -e
if [[ $ERR_RC -eq 1 ]] && grep -Fq "Erro ao parsear --agents JSON:" <<< "$ERR_OUT"; then
  pass "Array --agents '[]' exits 1 with diagnostic"
else
  fail "Array --agents expected rc=1, got rc=$ERR_RC: $ERR_OUT"
fi

# 2.4 Non-string value --agents '{"Planner": 123}'
set +e
ERR_OUT="$("$WRAPPER" --agents '{"Planner": 123}' 2>&1)"
ERR_RC=$?
set -e
if [[ $ERR_RC -eq 1 ]] && grep -Fq "Erro ao parsear --agents JSON:" <<< "$ERR_OUT"; then
  pass "Non-string value --agents '{\"Planner\": 123}' exits 1 with diagnostic"
else
  fail "Non-string value --agents expected rc=1, got rc=$ERR_RC: $ERR_OUT"
fi

# 2.5 Corrupted lines mixed with valid lines in transcript.jsonl
create_transcript "cid-corrupt" \
'not-json-at-all
{"created_at":"2026-01-10T10:00:00Z","input_tokens":100,"output_tokens":50,"cache_read_tokens":25}
{broken json line
{"created_at":"not-a-timestamp","input_tokens":9999,"output_tokens":9999}
{"created_at":"2026-01-10T10:00:20Z","input_tokens":200,"output_tokens":75,"cache_read_tokens":50}'

set +e
CORRUPT_OUT="$("$WRAPPER" --agents '{"Resilient":"cid-corrupt"}' --brain-dir "$BRAIN_DIR" --markdown 2>&1)"
CORRUPT_RC=$?
set -e
if [[ $CORRUPT_RC -eq 0 ]] && grep -Fq "| **Resilient** | 20.0s | 300 | 125 | 75 | 425 |" <<< "$CORRUPT_OUT"; then
  pass "Corrupted lines in transcript.jsonl are skipped without aborting aggregation"
else
  fail "Corrupted transcript handling failed (rc=$CORRUPT_RC): $CORRUPT_OUT"
fi

# 2.6 Transcript with 0 timestamps and 1 timestamp -> 0.0s
create_transcript "cid-zero-ts" '{"input_tokens":150,"output_tokens":50,"cache_read_tokens":10}'
create_transcript "cid-one-ts" '{"created_at":"2026-01-10T10:00:00Z","input_tokens":250,"output_tokens":50,"cache_read_tokens":20}'

set +e
TS_OUT="$("$WRAPPER" --agents '{"ZeroTS":"cid-zero-ts","OneTS":"cid-one-ts"}' --brain-dir "$BRAIN_DIR" --markdown 2>&1)"
TS_RC=$?
set -e
if [[ $TS_RC -eq 0 ]] \
  && grep -Fq "| **ZeroTS** | 0.0s | 150 | 50 | 10 | 200 |" <<< "$TS_OUT" \
  && grep -Fq "| **OneTS** | 0.0s | 250 | 50 | 20 | 300 |" <<< "$TS_OUT"; then
  pass "Transcripts with 0 or 1 timestamp compute 0.0s duration safely"
else
  fail "0/1 timestamp handling failed (rc=$TS_RC): $TS_OUT"
fi

# 2.7 CID without transcript.jsonl on disk -> graceful zeroed totals
set +e
MISSING_OUT="$("$WRAPPER" --agents '{"Ghost":"cid-does-not-exist"}' --brain-dir "$BRAIN_DIR" --markdown 2>&1)"
MISSING_RC=$?
set -e
if [[ $MISSING_RC -eq 0 ]] \
  && ! grep -Fq "Ghost" <<< "$MISSING_OUT" \
  && grep -Fq "| **TOTAL** | **0.0s** | **0** | **0** | **0** | **0** |" <<< "$MISSING_OUT"; then
  pass "Missing transcript.jsonl is ignored gracefully with zeroed totals"
else
  fail "Missing transcript handling failed (rc=$MISSING_RC): $MISSING_OUT"
fi

echo ""
echo "========================================================================"
echo " Summary: $PASSED passed, $FAILED failed"
echo "========================================================================"

if [[ $FAILED -gt 0 ]]; then
  exit 1
fi
exit 0
