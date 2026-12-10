#!/usr/bin/env bash
# =============================================================================
# tests/features/pipeline/test_update_steps_mirroring.sh
# =============================================================================
# Suíte de Testes de Aceitação TDD para a Issue #90:
# Integrate native update_steps mirroring task.md in core skills
#
# Valida o contrato de espelhamento em tempo real (update_steps <-> task.md) nas
# 3 skills principais (issue-pipeline, plan-feature, pr):
# - Seção padronizada: ## 🔄 Espelhamento de Progresso (update_steps <-> task.md)
# - Primazia de task.md como fonte de verdade persistente em disco
# - Mapeamento determinístico: [ ] -> pending, [/] -> in_progress, [x] -> done
# - Enum completo da tool update_steps: pending | in_progress | done | skipped | failed
# - Degradação graciosa não-bloqueante (no-op silencioso) para TOOL_UNAVAILABLE
# =============================================================================

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
ISSUE_PIPELINE_SKILL="$REPO_ROOT/skills/issue-pipeline/SKILL.md"
PLAN_FEATURE_SKILL="$REPO_ROOT/skills/plan-feature/SKILL.md"
PR_SKILL="$REPO_ROOT/skills/pr/SKILL.md"

PASSED=0
FAILED=0

echo "========================================================================"
echo " [TEST] Issue #90: Native update_steps Mirroring Contract in Core Skills"
echo "========================================================================"

check() {
  local desc="$1"
  shift
  if "$@" >/dev/null 2>&1; then
    echo "  [PASS] $desc"
    PASSED=$((PASSED + 1))
  else
    echo "  [FAIL] $desc"
    FAILED=$((FAILED + 1))
  fi
}

# Extrai exclusivamente o bloco da seção '## 🔄 Espelhamento de Progresso (update_steps <-> task.md)'
# até o próximo heading H2 ('^## ') ou EOF, evitando falsos positivos de outras seções.
extract_mirroring_section() {
  local file="$1"
  awk '
    /^## 🔄 Espelhamento de Progresso \(update_steps <-> task\.md\)[[:space:]]*$/ { in_sec=1; print; next }
    in_sec && /^## / { exit }
    in_sec { print }
  ' "$file"
}

# Validador determinístico do contrato de espelhamento em um arquivo SKILL.md.
# Retorna 0 se todos os pilares do Interface Contract estiverem presentes na seção;
# Retorna 1 emitindo CONTRACT_MISSING no stderr caso contrário.
validate_mirroring_contract() {
  local file="$1"
  if [ ! -f "$file" ]; then
    echo "CONTRACT_MISSING: file not found: $file" >&2
    return 1
  fi

  local section
  section="$(extract_mirroring_section "$file")"

  # 1. Seção padronizada
  if [ -z "$section" ]; then
    echo "CONTRACT_MISSING: missing section header in $file" >&2
    return 1
  fi

  # 2. Primazia de task.md como fonte de verdade persistente
  if ! printf '%s\n' "$section" | grep -E -q -i "task\.md.*fonte de verdade persistente|fonte de verdade persistente.*task\.md"; then
    echo "CONTRACT_MISSING: missing task.md source-of-truth declaration in $file" >&2
    return 1
  fi

  # 3. Mapeamento determinístico completo ([ ] -> pending, [/] -> in_progress, [x] -> done)
  if ! printf '%s\n' "$section" | grep -E -q '`?\[ \]`?[[:space:]]*->[[:space:]]*`?pending`?'; then
    echo "CONTRACT_MISSING: missing '[ ] -> pending' mapping in $file" >&2
    return 1
  fi
  if ! printf '%s\n' "$section" | grep -E -q '`?\[/\]`?[[:space:]]*->[[:space:]]*`?in_progress`?'; then
    echo "CONTRACT_MISSING: missing '[/] -> in_progress' mapping in $file" >&2
    return 1
  fi
  if ! printf '%s\n' "$section" | grep -E -q '`?\[x\]`?[[:space:]]*->[[:space:]]*`?done`?'; then
    echo "CONTRACT_MISSING: missing '[x] -> done' mapping in $file" >&2
    return 1
  fi

  # 4. Enum completo real da tool update_steps
  if ! printf '%s\n' "$section" | grep -E -q 'pending.*in_progress.*done.*skipped.*failed'; then
    echo "CONTRACT_MISSING: missing full update_steps enum (pending | in_progress | done | skipped | failed) in $file" >&2
    return 1
  fi

  # 5. Cláusula de degradação graciosa não-bloqueante (no-op silencioso / TOOL_UNAVAILABLE)
  if ! printf '%s\n' "$section" | grep -E -q -i "(degradação graciosa|graceful degradation)"; then
    echo "CONTRACT_MISSING: missing graceful degradation clause in $file" >&2
    return 1
  fi
  if ! printf '%s\n' "$section" | grep -E -q -i "(no-op|noop_non_blocking)"; then
    echo "CONTRACT_MISSING: missing non-blocking no-op behavior in $file" >&2
    return 1
  fi
  if ! printf '%s\n' "$section" | grep -E -q -i "(não-bloqueante|non-blocking|noop_non_blocking)"; then
    echo "CONTRACT_MISSING: missing explicit non-blocking guarantee in $file" >&2
    return 1
  fi

  return 0
}

# =============================================================================
# SEÇÃO 1: HAPPY PATH - CONTRATO NAS 3 SKILLS PRINCIPAIS
# =============================================================================
echo ""
echo "--- 1. [HAPPY PATH] Contrato de Espelhamento nas 3 Skills Core ---"

for skill_entry in \
  "skills/issue-pipeline/SKILL.md|$ISSUE_PIPELINE_SKILL" \
  "skills/plan-feature/SKILL.md|$PLAN_FEATURE_SKILL" \
  "skills/pr/SKILL.md|$PR_SKILL"; do
  label="${skill_entry%%|*}"
  path="${skill_entry#*|}"

  check "$label existe" test -f "$path"
  check "$label contém a seção '## 🔄 Espelhamento de Progresso (update_steps <-> task.md)'" \
    bash -c "test -n \"\$($(declare -f extract_mirroring_section); extract_mirroring_section \"\$1\")\"" _ "$path"
  check "$label declara task.md como fonte de verdade persistente na seção" \
    bash -c "$(declare -f extract_mirroring_section); extract_mirroring_section \"\$1\" | grep -E -q -i 'task\.md.*fonte de verdade persistente|fonte de verdade persistente.*task\.md'" _ "$path"
  check "$label especifica mapeamento [ ] -> pending na seção" \
    bash -c "$(declare -f extract_mirroring_section); extract_mirroring_section \"\$1\" | grep -E -q '\`?\[ \]\`?[[:space:]]*->[[:space:]]*\`?pending\`?'" _ "$path"
  check "$label especifica mapeamento [/] -> in_progress na seção" \
    bash -c "$(declare -f extract_mirroring_section); extract_mirroring_section \"\$1\" | grep -E -q '\`?\[/\]\`?[[:space:]]*->[[:space:]]*\`?in_progress\`?'" _ "$path"
  check "$label especifica mapeamento [x] -> done na seção" \
    bash -c "$(declare -f extract_mirroring_section); extract_mirroring_section \"\$1\" | grep -E -q '\`?\[x\]\`?[[:space:]]*->[[:space:]]*\`?done\`?'" _ "$path"
  check "$label declara enum completo da tool update_steps (pending | in_progress | done | skipped | failed)" \
    bash -c "$(declare -f extract_mirroring_section); extract_mirroring_section \"\$1\" | grep -E -q 'pending.*in_progress.*done.*skipped.*failed'" _ "$path"
  check "$label especifica degradação graciosa não-bloqueante (no-op silencioso) na seção" \
    bash -c "$(declare -f extract_mirroring_section); sec=\$(extract_mirroring_section \"\$1\"); printf '%s\n' \"\$sec\" | grep -E -q -i 'degradação graciosa' && printf '%s\n' \"\$sec\" | grep -E -q -i 'no-op|noop_non_blocking' && printf '%s\n' \"\$sec\" | grep -E -q -i 'não-bloqueante|non-blocking'" _ "$path"
  check "$label passa na validação integral do contrato (validate_mirroring_contract)" \
    validate_mirroring_contract "$path"
done

# =============================================================================
# SEÇÃO 2: EDGE CASES & FAILURE MODES (ANTI-TRIVIALITY & CONTRACT_MISSING)
# =============================================================================
echo ""
echo "--- 2. [EDGE CASES & FAILURE MODES] Detecção Determinística de Violações ---"

TMP_DIR="$(mktemp -d)"
cleanup() {
  rm -rf "$TMP_DIR"
}
trap cleanup EXIT

# EC-01: Arquivo inexistente deve falhar com CONTRACT_MISSING
check "EC-01: arquivo inexistente falha com CONTRACT_MISSING" \
  bash -c "$(declare -f extract_mirroring_section validate_mirroring_contract); out=\$(validate_mirroring_contract '$TMP_DIR/nonexistent.md' 2>&1 || true); echo \"\$out\" | grep -q 'CONTRACT_MISSING' && ! validate_mirroring_contract '$TMP_DIR/nonexistent.md' 2>/dev/null"

# EC-02: Skill sem a seção padronizada deve falhar com CONTRACT_MISSING
cat << 'EOF' > "$TMP_DIR/missing_section.md"
# Some Skill
Sem a seção de espelhamento.
EOF
check "EC-02: skill sem seção padronizada é rejeitada" \
  bash -c "$(declare -f extract_mirroring_section validate_mirroring_contract); ! validate_mirroring_contract '$TMP_DIR/missing_section.md'"

# EC-03: Skill com status errado ('completed' em vez de 'done') deve falhar
cat << 'EOF' > "$TMP_DIR/wrong_enum.md"
## 🔄 Espelhamento de Progresso (update_steps <-> task.md)
O arquivo `task.md` é a fonte de verdade persistente em disco.
- `[ ]` -> `pending`
- `[/]` -> `in_progress`
- `[x]` -> `completed`
Enum: `pending | in_progress | completed | skipped | failed`
Degradação graciosa: no-op silencioso não-bloqueante.
EOF
check "EC-03: skill com status inválido ('completed' em vez de 'done') é rejeitada" \
  bash -c "$(declare -f extract_mirroring_section validate_mirroring_contract); ! validate_mirroring_contract '$TMP_DIR/wrong_enum.md'"

# EC-04: Skill sem primazia de task.md deve falhar
cat << 'EOF' > "$TMP_DIR/missing_sot.md"
## 🔄 Espelhamento de Progresso (update_steps <-> task.md)
- `[ ]` -> `pending`
- `[/]` -> `in_progress`
- `[x]` -> `done`
Enum: `pending | in_progress | done | skipped | failed`
Degradação graciosa: no-op silencioso não-bloqueante.
EOF
check "EC-04: skill omitindo primazia de task.md como fonte de verdade persistente é rejeitada" \
  bash -c "$(declare -f extract_mirroring_section validate_mirroring_contract); ! validate_mirroring_contract '$TMP_DIR/missing_sot.md'"

# EC-05: Skill sem cláusula de degradação graciosa na seção (mesmo existindo em outra seção) deve falhar
cat << 'EOF' > "$TMP_DIR/missing_fallback.md"
## 🔄 Espelhamento de Progresso (update_steps <-> task.md)
O arquivo `task.md` permanece como fonte de verdade persistente em disco.
- `[ ]` -> `pending`
- `[/]` -> `in_progress`
- `[x]` -> `done`
Enum: `pending | in_progress | done | skipped | failed`

## Outra Seção
Degradação graciosa não-bloqueante com no-op.
EOF
check "EC-05: skill omitindo cláusula de degradação graciosa dentro da seção de espelhamento é rejeitada" \
  bash -c "$(declare -f extract_mirroring_section validate_mirroring_contract); ! validate_mirroring_contract '$TMP_DIR/missing_fallback.md'"

# EC-06: Fixture mínima válida deve passar integralmente
cat << 'EOF' > "$TMP_DIR/valid_fixture.md"
## 🔄 Espelhamento de Progresso (update_steps <-> task.md)
O arquivo `task.md` permanece como fonte de verdade persistente em disco.
- `[ ]` -> `pending`
- `[/]` -> `in_progress`
- `[x]` -> `done`
Enum completo: `pending | in_progress | done | skipped | failed`.
Degradação graciosa: quando `update_steps` retornar `TOOL_UNAVAILABLE`, executar no-op silencioso e não-bloqueante.
EOF
check "EC-06: fixture mínima válida passa na validação integral do contrato" \
  validate_mirroring_contract "$TMP_DIR/valid_fixture.md"

echo ""
echo "========================================================================"
echo " RESULTADO: $PASSED passed, $FAILED failed"
echo "========================================================================"

if [ "$FAILED" -gt 0 ]; then
  exit 1
fi
exit 0
