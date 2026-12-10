#!/usr/bin/env bash
set -euo pipefail

# -----------------------------------------------------------------------------
# Teste de Aceitação (TDD): Optional /swarm Guide, Orchestration Decision Matrix
# and Non-Autonomous Policy (Issue #91)
#
# Valida:
# - Existência e conteúdo canônico de docs/Swarm-Guide.md
# - Matriz de decisão (invoke_subagent vs run_workflow vs /swarm)
# - Política estrita proibindo invocação autônoma de /swarm em skills determinísticas
# - Ausência de instruções de invocação autônoma de /swarm em:
#   skills/issue-pipeline/SKILL.md, skills/plan-feature/SKILL.md, skills/pr/SKILL.md
# - Edge Cases & Failure Modes (simulação em diretório temporário isolado)
# -----------------------------------------------------------------------------

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"

PASSED=0
FAILED=0

echo "========================================================================"
echo " [TEST] Issue #91: Optional /swarm Guide & Non-Autonomous Policy"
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

# -----------------------------------------------------------------------------
# Função reutilizável de validação da política /swarm contra qualquer root
# Retorna 0 em conformidade, 1 em caso de AUTONOMOUS_SWARM_VIOLATION
# -----------------------------------------------------------------------------
validate_swarm_policy() {
  local root_dir="$1"
  local guide="$root_dir/docs/Swarm-Guide.md"
  local det_skills=(
    "skills/issue-pipeline/SKILL.md"
    "skills/plan-feature/SKILL.md"
    "skills/pr/SKILL.md"
  )

  # 1. Guia obrigatório deve existir e não estar vazio
  if [ ! -s "$guide" ]; then
    echo "AUTONOMOUS_SWARM_VIOLATION: docs/Swarm-Guide.md ausente ou vazio" >&2
    return 1
  fi

  # 2. Matriz de decisão canônica deve cobrir as 3 primitivas
  if ! grep -q 'invoke_subagent' "$guide" || \
     ! grep -q 'run_workflow' "$guide" || \
     ! grep -q '/swarm' "$guide"; then
    echo "AUTONOMOUS_SWARM_VIOLATION: matriz de decisão incompleta em docs/Swarm-Guide.md" >&2
    return 1
  fi

  # 3. Matriz deve estar em formato tabular Markdown e diferenciar determinismo e gatilho
  if ! grep -qE '^\|.*invoke_subagent.*\|' "$guide" || \
     ! grep -qE '^\|.*run_workflow.*\|' "$guide" || \
     ! grep -qE '^\|.*/swarm.*\|' "$guide"; then
    echo "AUTONOMOUS_SWARM_VIOLATION: tabela da matriz de decisão ausente em docs/Swarm-Guide.md" >&2
    return 1
  fi

  # 4. Política explícita anti-autonomia citando as 3 skills determinísticas
  if ! grep -qiE '(proib|never|nunca|vedad).*(aut[oô]nom|unprompted)' "$guide" && \
     ! grep -qiE '(aut[oô]nom|unprompted).*(proib|never|nunca|vedad)' "$guide"; then
    echo "AUTONOMOUS_SWARM_VIOLATION: política anti-autonomia ausente em docs/Swarm-Guide.md" >&2
    return 1
  fi

  local skill_rel
  for skill_rel in "${det_skills[@]}"; do
    if ! grep -q "$skill_rel" "$guide"; then
      echo "AUTONOMOUS_SWARM_VIOLATION: $skill_rel não listada na política em docs/Swarm-Guide.md" >&2
      return 1
    fi
  done

  # 5. Verificação estrita: nenhuma skill determinística pode instruir invocação autônoma de /swarm ou tool swarm
  for skill_rel in "${det_skills[@]}"; do
    local skill_path="$root_dir/$skill_rel"
    if [ ! -f "$skill_path" ]; then
      echo "AUTONOMOUS_SWARM_VIOLATION: skill determinística ausente: $skill_rel" >&2
      return 1
    fi
    # Detecta qualquer instrução de invocação de /swarm ou chamada à tool swarm
    if grep -niE '(/swarm\b|\bswarm\s*\(|action["'\''[:space:]:=]+add.*swarm|swarm.*action["'\''[:space:]:=]+add|invoque\s+/swarm|chame\s+/swarm|execute\s+/swarm|use\s+/swarm)' "$skill_path" >/dev/null 2>&1; then
      echo "AUTONOMOUS_SWARM_VIOLATION: instrução de invocação autônoma de /swarm detectada em $skill_rel" >&2
      return 1
    fi
  done

  return 0
}

# =============================================================================
# SEÇÃO 1: HAPPY PATH - EXISTÊNCIA E CONTEÚDO DE docs/Swarm-Guide.md
# =============================================================================
echo ""
echo "--- 1. [HAPPY PATH] Existência e Estrutura Canônica de docs/Swarm-Guide.md ---"

SWARM_GUIDE="$REPO_ROOT/docs/Swarm-Guide.md"
check "docs/Swarm-Guide.md existe" test -f "$SWARM_GUIDE"
check "docs/Swarm-Guide.md não está vazio" test -s "$SWARM_GUIDE"
check "docs/Swarm-Guide.md contém matriz de decisão com invoke_subagent" \
  grep -qE '^\|.*invoke_subagent.*\|' "$SWARM_GUIDE"
check "docs/Swarm-Guide.md contém matriz de decisão com run_workflow" \
  grep -qE '^\|.*run_workflow.*\|' "$SWARM_GUIDE"
check "docs/Swarm-Guide.md contém matriz de decisão com /swarm" \
  grep -qE '^\|.*/swarm.*\|' "$SWARM_GUIDE"
check "docs/Swarm-Guide.md diferencia determinismo (strict/determinístico vs exploratory/exploratório)" \
  bash -c "grep -qiE '(strict|determin[ií]stico)' '$SWARM_GUIDE' && grep -qiE '(exploratory|explorat[oó]rio)' '$SWARM_GUIDE'"
check "docs/Swarm-Guide.md define gatilho (skill_controlled vs human_explicit_only)" \
  bash -c "grep -q 'skill_controlled' '$SWARM_GUIDE' && grep -q 'human_explicit_only' '$SWARM_GUIDE'"
check "docs/Swarm-Guide.md documenta cenários opcionais acionados explicitamente pelo usuário" \
  grep -qiE '(opcional|expl[ií]cit|acionad[oa] pelo usu[aá]rio|human_explicit_only)' "$SWARM_GUIDE"

# =============================================================================
# SEÇÃO 2: HAPPY PATH - POLÍTICA ANTI-AUTONOMIA E SKILLS DETERMINÍSTICAS
# =============================================================================
echo ""
echo "--- 2. [HAPPY PATH] Política Estrita Anti-Autonomia em Skills Determinísticas ---"

check "docs/Swarm-Guide.md declara proibição explícita de invocação autônoma de /swarm" \
  bash -c "grep -qiE '(proib|never|nunca|vedad).*(aut[oô]nom|unprompted)' '$SWARM_GUIDE' || grep -qiE '(aut[oô]nom|unprompted).*(proib|never|nunca|vedad)' '$SWARM_GUIDE'"
check "docs/Swarm-Guide.md lista skills/issue-pipeline/SKILL.md na política anti-autonomia" \
  grep -q 'skills/issue-pipeline/SKILL.md' "$SWARM_GUIDE"
check "docs/Swarm-Guide.md lista skills/plan-feature/SKILL.md na política anti-autonomia" \
  grep -q 'skills/plan-feature/SKILL.md' "$SWARM_GUIDE"
check "docs/Swarm-Guide.md lista skills/pr/SKILL.md na política anti-autonomia" \
  grep -q 'skills/pr/SKILL.md' "$SWARM_GUIDE"

check "Validação completa da política no repositório real (validate_swarm_policy)" \
  validate_swarm_policy "$REPO_ROOT"

for skill_file in "skills/issue-pipeline/SKILL.md" "skills/plan-feature/SKILL.md" "skills/pr/SKILL.md"; do
  check "$skill_file NÃO contém instrução de invocação autônoma de /swarm" \
    bash -c "! grep -niE '(/swarm\b|\bswarm\s*\(|invoque\s+/swarm|chame\s+/swarm|execute\s+/swarm|use\s+/swarm)' '$REPO_ROOT/$skill_file'"
done

# =============================================================================
# SEÇÃO 3: HAPPY PATH - INTEGRAÇÃO NA NAVEGAÇÃO DA WIKI
# =============================================================================
echo ""
echo "--- 3. [HAPPY PATH] Integração de Swarm-Guide na Navegação da Wiki ---"

check "docs/_Sidebar.md referencia Swarm-Guide" grep -q 'Swarm-Guide' "$REPO_ROOT/docs/_Sidebar.md"
check "docs/Home.md referencia Swarm-Guide" grep -q 'Swarm-Guide' "$REPO_ROOT/docs/Home.md"
check "docs/System-Architecture.md referencia Swarm-Guide" grep -q 'Swarm-Guide' "$REPO_ROOT/docs/System-Architecture.md"

# =============================================================================
# SEÇÃO 4: EDGE CASES & FAILURE MODES (SIMULAÇÃO EM SANDBOX TEMPORÁRIO)
# =============================================================================
echo ""
echo "--- 4. [EDGE CASES & FAILURE MODES] Detecção de Violações em Diretório Temporário ---"

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

setup_mock_repo() {
  local dir="$1"
  rm -rf "$dir"
  mkdir -p "$dir/docs" \
           "$dir/skills/issue-pipeline" \
           "$dir/skills/plan-feature" \
           "$dir/skills/pr"

  cat > "$dir/docs/Swarm-Guide.md" << 'EOF'
# Swarm Guide

| Primitiva | Determinismo | Gatilho | Caso de Uso |
| :--- | :--- | :--- | :--- |
| `invoke_subagent` | `strict` | `skill_controlled` | Delegação determinística |
| `run_workflow` | `strict` | `skill_controlled` | Fan-out/pipeline em código |
| `/swarm` | `exploratory` | `human_explicit_only` | Exploração sob demanda |

Política estrita: é estritamente proibido invocar `/swarm` de forma autônoma em:
- `skills/issue-pipeline/SKILL.md`
- `skills/plan-feature/SKILL.md`
- `skills/pr/SKILL.md`
EOF

  echo "# Issue Pipeline Skill" > "$dir/skills/issue-pipeline/SKILL.md"
  echo "# Plan Feature Skill" > "$dir/skills/plan-feature/SKILL.md"
  echo "# PR Review Skill" > "$dir/skills/pr/SKILL.md"
}

# EC-01: Fixture válida passa
setup_mock_repo "$TMP_DIR/valid"
check "EC-01: Fixture válida passa na validação de política (exit 0)" \
  validate_swarm_policy "$TMP_DIR/valid"

# EC-02: Violação de invocação autônoma em skills/issue-pipeline/SKILL.md -> exit 1
setup_mock_repo "$TMP_DIR/violation_skill"
echo "Execute /swarm automaticamente para resolver múltiplas issues." >> "$TMP_DIR/violation_skill/skills/issue-pipeline/SKILL.md"
check "EC-02: Detecta violação de invocação autônoma em skills/issue-pipeline/SKILL.md (exit 1)" \
  bash -c "$(declare -f validate_swarm_policy); ! validate_swarm_policy '$TMP_DIR/violation_skill'"

# EC-03: Violação em skills/plan-feature/SKILL.md -> exit 1
setup_mock_repo "$TMP_DIR/violation_plan"
echo "Use /swarm para fazer brainstorming autônomo." >> "$TMP_DIR/violation_plan/skills/plan-feature/SKILL.md"
check "EC-03: Detecta violação de invocação autônoma em skills/plan-feature/SKILL.md (exit 1)" \
  bash -c "$(declare -f validate_swarm_policy); ! validate_swarm_policy '$TMP_DIR/violation_plan'"

# EC-04: Matriz de decisão ausente/incompleta em docs/Swarm-Guide.md -> exit 1
setup_mock_repo "$TMP_DIR/missing_matrix"
cat > "$TMP_DIR/missing_matrix/docs/Swarm-Guide.md" << 'EOF'
# Swarm Guide
Apenas texto sem tabela de matriz de decisão.
Proibido uso autônomo em skills/issue-pipeline/SKILL.md, skills/plan-feature/SKILL.md, skills/pr/SKILL.md.
EOF
check "EC-04: Detecta ausência de matriz de decisão em docs/Swarm-Guide.md (exit 1)" \
  bash -c "$(declare -f validate_swarm_policy); ! validate_swarm_policy '$TMP_DIR/missing_matrix'"

# EC-05: docs/Swarm-Guide.md ausente -> exit 1
setup_mock_repo "$TMP_DIR/missing_guide"
rm -f "$TMP_DIR/missing_guide/docs/Swarm-Guide.md"
check "EC-05: Detecta ausência de docs/Swarm-Guide.md (exit 1)" \
  bash -c "$(declare -f validate_swarm_policy); ! validate_swarm_policy '$TMP_DIR/missing_guide'"

# EC-06: Política anti-autonomia omitindo skill determinística -> exit 1
setup_mock_repo "$TMP_DIR/missing_policy_skill"
sed -i '/skills\/pr\/SKILL\.md/d' "$TMP_DIR/missing_policy_skill/docs/Swarm-Guide.md"
check "EC-06: Detecta omissão de skills/pr/SKILL.md na política anti-autonomia (exit 1)" \
  bash -c "$(declare -f validate_swarm_policy); ! validate_swarm_policy '$TMP_DIR/missing_policy_skill'"

# =============================================================================
# RESUMO FINAL DOS TESTES
# =============================================================================
echo ""
echo "========================================================================"
echo " RESUMO DO TESTE: $PASSED passou, $FAILED falhou"
echo "========================================================================"

if [ "$FAILED" -gt 0 ]; then
  echo "❌ TESTE FALHOU com $FAILED falha(s)!"
  exit 1
fi

echo "✅ TODOS OS TESTES PASSARAM COM SUCESSO!"
exit 0
