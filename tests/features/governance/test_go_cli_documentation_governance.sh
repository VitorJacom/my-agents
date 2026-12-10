#!/usr/bin/env bash
# =============================================================================
# test_go_cli_documentation_governance.sh
# =============================================================================
# Acceptance & Governance Test Suite for Issue #99 (ADR-0020):
#   - Validates ADR-0020 consolidation in docs/ARCHITECTURE.md and
#     docs/System-Architecture.md (including header/ADR range consistency)
#   - Validates Go CLI topology (`go.mod`, `cmd/aidd/`, `internal/`,
#     `scripts/lib/`) in PROJECT_CONTEXT.md
#   - Validates `scripts/lib/aidd-bootstrap.sh` and `aidd` CLI documentation
#     in scripts/README.md and docs/Scripts-Catalog.md
#   - Validates Strangler Fig thin wrapper + Go engine documentation for the
#     3 migrated scripts in docs/scripts/Script-pipeline.md
#   - Enforces Domain Neutrality negative invariant in rules/AGENTS.md
#     (absence of `go.mod` and `cmd/aidd`)
#   - Runs tests/features/wiki/test_wiki_structure_and_links.sh with timeout
#   - Validates Edge Cases & Failure Modes via isolated mktemp -d fixtures
# =============================================================================

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../../.." && pwd)"

PASSED=0
FAILED=0

TMP_DIR="$(mktemp -d)"
cleanup() {
  rm -rf "$TMP_DIR"
}
trap cleanup EXIT

pass() {
  echo "  [PASS] $1"
  PASSED=$((PASSED + 1))
}

fail() {
  echo "  [FAIL] $1" >&2
  FAILED=$((FAILED + 1))
}

# -----------------------------------------------------------------------------
# Reusable Governance Validator Functions
# -----------------------------------------------------------------------------

validate_architecture_adr_0020() {
  local arch_file="$1"

  if [[ ! -f "$arch_file" ]]; then
    echo "Architecture file not found: $arch_file" >&2
    return 1
  fi

  # 1. Header must declare ADRs (0001–0020) or ADRs (0001-0020)
  local header_upper
  header_upper="$(grep -oE 'ADRs \(0001[–-]00[0-9]{2}\)' "$arch_file" | head -n 1 | grep -oE '00[0-9]{2}\)$' | tr -d ')' || true)"
  if [[ -z "$header_upper" ]]; then
    echo "Missing or malformed ADR range header in $arch_file" >&2
    return 1
  fi

  # 2. Highest Decisão NNNN must match header upper bound and include 0020
  local max_adr
  max_adr="$(grep -oE '^### Decisão [0-9]{4}' "$arch_file" | awk '{print $3}' | sort | tail -n 1 || true)"
  if [[ "$max_adr" != "0020" ]]; then
    echo "Expected highest ADR to be 0020 in $arch_file, got '${max_adr:-none}'" >&2
    return 1
  fi
  if [[ "$header_upper" != "$max_adr" ]]; then
    echo "Inconsistent ADR header upper bound ($header_upper) vs highest ADR ($max_adr) in $arch_file" >&2
    return 1
  fi

  # 3. Extract ADR-0020 section and verify mandatory markers
  local adr_section
  adr_section="$(awk '/^### Decisão 0020/{flag=1} flag{print}' "$arch_file")"
  if [[ -z "$adr_section" ]]; then
    echo "Section '### Decisão 0020' not found in $arch_file" >&2
    return 1
  fi

  if ! printf '%s\n' "$adr_section" | grep -Eq '(\*\*Status\*\*|Status):[[:space:]]*Aprovada'; then
    echo "ADR-0020 missing 'Status: Aprovada' in $arch_file" >&2
    return 1
  fi
  if ! printf '%s\n' "$adr_section" | grep -q 'aidd'; then
    echo "ADR-0020 missing 'aidd' reference in $arch_file" >&2
    return 1
  fi
  if ! printf '%s\n' "$adr_section" | grep -q 'Strangler Fig'; then
    echo "ADR-0020 missing 'Strangler Fig' reference in $arch_file" >&2
    return 1
  fi

  return 0
}

validate_system_architecture_adr_table() {
  local sys_arch_file="$1"

  if [[ ! -f "$sys_arch_file" ]]; then
    echo "System-Architecture file not found: $sys_arch_file" >&2
    return 1
  fi

  if ! grep -Eq '^\|[[:space:]]*(\*\*0020\*\*|0020)[[:space:]]*\|.*aidd' "$sys_arch_file"; then
    echo "ADR-0020 entry missing in ADR index table of $sys_arch_file" >&2
    return 1
  fi

  return 0
}

validate_project_context_go_topology() {
  local ctx_file="$1"
  local token

  if [[ ! -f "$ctx_file" ]]; then
    echo "PROJECT_CONTEXT.md not found: $ctx_file" >&2
    return 1
  fi

  for token in "go.mod" "cmd/aidd/" "internal/" "scripts/lib/"; do
    if ! grep -Fq "$token" "$ctx_file"; then
      echo "PROJECT_CONTEXT.md missing required token '$token'" >&2
      return 1
    fi
  done

  return 0
}

validate_scripts_readme() {
  local readme_file="$1"

  if [[ ! -f "$readme_file" ]]; then
    echo "scripts/README.md not found: $readme_file" >&2
    return 1
  fi

  if ! grep -Fq "scripts/lib/aidd-bootstrap.sh" "$readme_file"; then
    echo "scripts/README.md missing 'scripts/lib/aidd-bootstrap.sh'" >&2
    return 1
  fi
  if ! grep -Fq "aidd" "$readme_file"; then
    echo "scripts/README.md missing 'aidd' CLI documentation" >&2
    return 1
  fi

  return 0
}

validate_scripts_catalog() {
  local catalog_file="$1"

  if [[ ! -f "$catalog_file" ]]; then
    echo "docs/Scripts-Catalog.md not found: $catalog_file" >&2
    return 1
  fi

  if ! grep -Fq "aidd" "$catalog_file"; then
    echo "docs/Scripts-Catalog.md missing 'aidd' reference" >&2
    return 1
  fi
  if ! grep -Fq "aidd-bootstrap.sh" "$catalog_file"; then
    echo "docs/Scripts-Catalog.md missing 'aidd-bootstrap.sh' reference" >&2
    return 1
  fi

  return 0
}

validate_script_pipeline_migrated_wrappers() {
  local pipeline_doc="$1"
  local script_name

  if [[ ! -f "$pipeline_doc" ]]; then
    echo "docs/scripts/Script-pipeline.md not found: $pipeline_doc" >&2
    return 1
  fi

  for script_name in "validate-interface-contract" "contract-integration-gate" "metrics-collector"; do
    if ! grep -E "${script_name}" "$pipeline_doc" | grep -qiE 'aidd'; then
      echo "docs/scripts/Script-pipeline.md missing Go engine ('aidd') note for $script_name" >&2
      return 1
    fi
    if ! grep -E "${script_name}" "$pipeline_doc" | grep -qiE 'wrapper'; then
      echo "docs/scripts/Script-pipeline.md missing thin wrapper note for $script_name" >&2
      return 1
    fi
  done

  return 0
}

validate_domain_neutrality() {
  local rules_file="$1"

  if [[ ! -f "$rules_file" ]]; then
    echo "rules/AGENTS.md not found: $rules_file" >&2
    return 1
  fi

  if grep -Fq "go.mod" "$rules_file"; then
    echo "DOMAIN NEUTRALITY VIOLATION: 'go.mod' found in $rules_file" >&2
    return 1
  fi
  if grep -Fq "cmd/aidd" "$rules_file"; then
    echo "DOMAIN NEUTRALITY VIOLATION: 'cmd/aidd' found in $rules_file" >&2
    return 1
  fi

  return 0
}

# =============================================================================
# EXECUTION
# =============================================================================

echo "========================================================================"
echo " [TEST] Issue #99: ADR-0020 & Go CLI Documentation Governance"
echo "========================================================================"

echo ""
echo "--- 1. [HAPPY PATH] Living Documentation & ADR-0020 Synchronization ---"

if validate_architecture_adr_0020 "$REPO_ROOT/docs/ARCHITECTURE.md"; then
  pass "docs/ARCHITECTURE.md declares ADRs (0001–0020) and complete Decisão 0020 (Status: Aprovada, aidd, Strangler Fig)"
else
  fail "docs/ARCHITECTURE.md failed ADR-0020 validation"
fi

if validate_system_architecture_adr_table "$REPO_ROOT/docs/System-Architecture.md"; then
  pass "docs/System-Architecture.md includes entry 0020 in ADR index table"
else
  fail "docs/System-Architecture.md missing ADR 0020 entry"
fi

if validate_project_context_go_topology "$REPO_ROOT/PROJECT_CONTEXT.md"; then
  pass "PROJECT_CONTEXT.md references go.mod, cmd/aidd/, internal/ and scripts/lib/"
else
  fail "PROJECT_CONTEXT.md missing required Go CLI topology references"
fi

if validate_scripts_readme "$REPO_ROOT/scripts/README.md"; then
  pass "scripts/README.md documents scripts/lib/aidd-bootstrap.sh and aidd CLI"
else
  fail "scripts/README.md missing aidd-bootstrap.sh or aidd documentation"
fi

if validate_scripts_catalog "$REPO_ROOT/docs/Scripts-Catalog.md"; then
  pass "docs/Scripts-Catalog.md documents Go CLI aidd and aidd-bootstrap.sh"
else
  fail "docs/Scripts-Catalog.md missing aidd or aidd-bootstrap.sh documentation"
fi

if validate_script_pipeline_migrated_wrappers "$REPO_ROOT/docs/scripts/Script-pipeline.md"; then
  pass "docs/scripts/Script-pipeline.md documents Go engine (aidd) + thin wrapper for all 3 migrated scripts"
else
  fail "docs/scripts/Script-pipeline.md missing Go engine + wrapper documentation for migrated scripts"
fi

if validate_domain_neutrality "$REPO_ROOT/rules/AGENTS.md"; then
  pass "rules/AGENTS.md preserves Domain Neutrality (no go.mod or cmd/aidd)"
else
  fail "rules/AGENTS.md violated Domain Neutrality"
fi

if timeout 60 "$REPO_ROOT/tests/features/wiki/test_wiki_structure_and_links.sh" >/dev/null 2>&1; then
  pass "tests/features/wiki/test_wiki_structure_and_links.sh passed 100% with zero dead links"
else
  fail "tests/features/wiki/test_wiki_structure_and_links.sh failed"
fi

echo ""
echo "--- 2. [EDGE CASES & FAILURE MODES] Negative Invariants & Drift Detection ---"

# Edge Case 1: Domain Neutrality violation with go.mod
BAD_RULES_GOMOD="$TMP_DIR/AGENTS_gomod.md"
cat <<'EOF' > "$BAD_RULES_GOMOD"
# Global Rules
Always verify go.mod dependencies.
EOF

if validate_domain_neutrality "$BAD_RULES_GOMOD" >/dev/null 2>&1; then
  fail "Domain Neutrality validator failed to block simulated 'go.mod' violation"
else
  pass "Domain Neutrality violation ('go.mod') detected and blocked with exit code 1"
fi

# Edge Case 2: Domain Neutrality violation with cmd/aidd
BAD_RULES_CMDAIDD="$TMP_DIR/AGENTS_cmdaidd.md"
cat <<'EOF' > "$BAD_RULES_CMDAIDD"
# Global Rules
Compile cmd/aidd before every PR.
EOF

if validate_domain_neutrality "$BAD_RULES_CMDAIDD" >/dev/null 2>&1; then
  fail "Domain Neutrality validator failed to block simulated 'cmd/aidd' violation"
else
  pass "Domain Neutrality violation ('cmd/aidd') detected and blocked with exit code 1"
fi

# Edge Case 3: Missing ADR-0020 in docs/ARCHITECTURE.md
BAD_ARCH_MISSING="$TMP_DIR/ARCHITECTURE_missing_0020.md"
cat <<'EOF' > "$BAD_ARCH_MISSING"
# Arquitetura
> **Escopo**: Arquitetura estrutural canônica e registro histórico de ADRs (0001–0019)

### Decisão 0019 (2026-12-10): Modernização do Modo Maestro
* **Status**: Aprovada
EOF

if validate_architecture_adr_0020 "$BAD_ARCH_MISSING" >/dev/null 2>&1; then
  fail "Architecture validator failed to block missing ADR-0020"
else
  pass "Missing ADR-0020 in simulated docs/ARCHITECTURE.md detected and blocked with exit code 1"
fi

# Edge Case 4: Inconsistent header count (0001–0019) when ADR-0020 exists
BAD_ARCH_HEADER="$TMP_DIR/ARCHITECTURE_bad_header.md"
cat <<'EOF' > "$BAD_ARCH_HEADER"
# Arquitetura
> **Escopo**: Arquitetura estrutural canônica e registro histórico de ADRs (0001–0019)

### Decisão 0020 (2026-12-10): Migração Incremental para aidd
* **Status**: Aprovada
* Estratégia Strangler Fig com CLI aidd.
EOF

if validate_architecture_adr_0020 "$BAD_ARCH_HEADER" >/dev/null 2>&1; then
  fail "Architecture validator failed to block inconsistent ADR header range (0001–0019 vs 0020)"
else
  pass "Inconsistent ADR header range in simulated docs/ARCHITECTURE.md detected and blocked with exit code 1"
fi

echo ""
echo "========================================================================"
echo " SUMMARY: $PASSED passed, $FAILED failed"
echo "========================================================================"

if [[ "$FAILED" -gt 0 ]]; then
  exit 1
fi
exit 0
