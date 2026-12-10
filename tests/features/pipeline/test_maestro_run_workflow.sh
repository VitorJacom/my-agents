#!/usr/bin/env bash
# =============================================================================
# tests/features/pipeline/test_maestro_run_workflow.sh
# =============================================================================
# Suíte de Testes de Aceitação TDD para a Issue #92:
# Modernize Maestro Mode with run_workflow parallel/pipeline and Workspace policy
#
# Valida:
# 1. Happy Path:
#    - Fluxo 2 (Modo Maestro) em skills/issue-pipeline/SKILL.md adota run_workflow
#      com parallel() para Execution Waves (teto <= 3 workers) e pipeline() para
#      Merge Queue sequencial (rebase_sync, run_accumulated_suite, ff_merge, cleanup_worktree)
#    - Política explícita dos 3 modos reais de Workspace no invoke_subagent:
#      "inherit" (leitura/auditoria), "share" (escrita/build concorrente compartilhando
#      storage Git) e "branch" (isolamento total clonado/ramificado)
#    - Compatibilidade e fallback determinístico com scripts/pipeline/worktree-manager.sh
#      sob WORKFLOW_RUNTIME_UNAVAILABLE
#    - Registro do ADR consolidado em docs/ARCHITECTURE.md
# 2. Edge Cases & Failure Modes (simulação em diretório temporário isolado):
#    - Emissão de MAESTRO_CONTRACT_VIOLATION (exit 1) quando faltar parallel(),
#      pipeline(), algum modo de Workspace, fallback worktree-manager.sh ou ADR
#    - Validação de CONCURRENCY_CAP_EXCEEDED para ondas com > 3 workers
# =============================================================================

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
ISSUE_PIPELINE_SKILL="$REPO_ROOT/skills/issue-pipeline/SKILL.md"
ARCHITECTURE_DOC="$REPO_ROOT/docs/ARCHITECTURE.md"

PASSED=0
FAILED=0

echo "========================================================================"
echo " [TEST] Issue #92: Maestro run_workflow (parallel/pipeline) & Workspace"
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

# Extrai exclusivamente a seção Fluxo 2 (Modo Maestro) de skills/issue-pipeline/SKILL.md
# até o próximo heading H2 ('^## ') ou EOF.
extract_maestro_section() {
  local file="$1"
  awk '
    /^## .*Fluxo 2: Modo Maestro/ { in_sec=1; print; next }
    in_sec && /^## / { exit }
    in_sec { print }
  ' "$file"
}

# Validador determinístico do teto de concorrência (<= 3 workers por onda)
validate_wave_concurrency() {
  local worker_count="$1"
  if [ "$worker_count" -gt 3 ] || [ "$worker_count" -lt 1 ]; then
    echo "CONCURRENCY_CAP_EXCEEDED: wave worker count ($worker_count) violates cap (1..3)" >&2
    return 1
  fi
  return 0
}

# Validador determinístico do contrato do Modo Maestro contra qualquer root_dir.
# Retorna 0 em conformidade; 1 emitindo MAESTRO_CONTRACT_VIOLATION no stderr caso contrário.
validate_maestro_contract() {
  local root_dir="$1"
  local skill_file="$root_dir/skills/issue-pipeline/SKILL.md"
  local arch_file="$root_dir/docs/ARCHITECTURE.md"

  if [ ! -f "$skill_file" ]; then
    echo "MAESTRO_CONTRACT_VIOLATION: missing skills/issue-pipeline/SKILL.md" >&2
    return 1
  fi

  if [ ! -f "$arch_file" ]; then
    echo "MAESTRO_CONTRACT_VIOLATION: missing docs/ARCHITECTURE.md" >&2
    return 1
  fi

  local maestro_sec
  maestro_sec="$(extract_maestro_section "$skill_file")"

  if [ -z "$maestro_sec" ]; then
    echo "MAESTRO_CONTRACT_VIOLATION: missing Fluxo 2 (Modo Maestro) section" >&2
    return 1
  fi

  # 1. run_workflow + parallel() para Execution Waves com teto <= 3
  if ! printf '%s\n' "$maestro_sec" | grep -q 'run_workflow'; then
    echo "MAESTRO_CONTRACT_VIOLATION: missing run_workflow in Fluxo 2" >&2
    return 1
  fi

  if ! printf '%s\n' "$maestro_sec" | grep -qE 'parallel\('; then
    echo "MAESTRO_CONTRACT_VIOLATION: missing parallel() for Execution Waves in Fluxo 2" >&2
    return 1
  fi

  if ! printf '%s\n' "$maestro_sec" | grep -qiE '(<= 3|teto.*3|max_concurrency.*3)'; then
    echo "MAESTRO_CONTRACT_VIOLATION: missing concurrency cap <= 3 in Fluxo 2" >&2
    return 1
  fi

  # 2. pipeline() para Merge Queue sequencial
  if ! printf '%s\n' "$maestro_sec" | grep -qE 'pipeline\('; then
    echo "MAESTRO_CONTRACT_VIOLATION: missing pipeline() for Merge Queue in Fluxo 2" >&2
    return 1
  fi

  if ! printf '%s\n' "$maestro_sec" | grep -q 'rebase_sync' || \
     ! printf '%s\n' "$maestro_sec" | grep -q 'run_accumulated_suite' || \
     ! printf '%s\n' "$maestro_sec" | grep -q 'ff_merge' || \
     ! printf '%s\n' "$maestro_sec" | grep -q 'cleanup_worktree'; then
    echo "MAESTRO_CONTRACT_VIOLATION: missing Merge Queue pipeline stages in Fluxo 2" >&2
    return 1
  fi

  # 3. Política explícita dos 3 modos reais de Workspace no invoke_subagent
  if ! printf '%s\n' "$maestro_sec" | grep -q '"inherit"'; then
    echo "MAESTRO_CONTRACT_VIOLATION: missing Workspace mode \"inherit\" in Fluxo 2" >&2
    return 1
  fi

  if ! printf '%s\n' "$maestro_sec" | grep -q '"share"'; then
    echo "MAESTRO_CONTRACT_VIOLATION: missing Workspace mode \"share\" in Fluxo 2" >&2
    return 1
  fi

  if ! printf '%s\n' "$maestro_sec" | grep -q '"branch"'; then
    echo "MAESTRO_CONTRACT_VIOLATION: missing Workspace mode \"branch\" in Fluxo 2" >&2
    return 1
  fi

  # 4. Preservação de compatibilidade e fallback determinístico com worktree-manager.sh
  if ! printf '%s\n' "$maestro_sec" | grep -q 'worktree-manager\.sh' || \
     ! printf '%s\n' "$maestro_sec" | grep -q 'WORKFLOW_RUNTIME_UNAVAILABLE'; then
    echo "MAESTRO_CONTRACT_VIOLATION: missing worktree-manager.sh fallback or WORKFLOW_RUNTIME_UNAVAILABLE in Fluxo 2" >&2
    return 1
  fi

  # 5. ADR consolidado em docs/ARCHITECTURE.md
  if ! grep -q 'run_workflow' "$arch_file" || \
     ! grep -qE 'parallel\(' "$arch_file" || \
     ! grep -qE 'pipeline\(' "$arch_file" || \
     ! grep -q '"inherit"' "$arch_file" || \
     ! grep -q '"share"' "$arch_file" || \
     ! grep -q '"branch"' "$arch_file" || \
     ! grep -q 'worktree-manager\.sh' "$arch_file"; then
    echo "MAESTRO_CONTRACT_VIOLATION: missing consolidated ADR in docs/ARCHITECTURE.md" >&2
    return 1
  fi

  return 0
}

# =============================================================================
# SEÇÃO 1: HAPPY PATH - CONTRATO NO REPOSITÓRIO REAL
# =============================================================================
echo ""
echo "--- 1. [HAPPY PATH] Contrato run_workflow & Workspace Policy ---"

check "skills/issue-pipeline/SKILL.md existe" test -f "$ISSUE_PIPELINE_SKILL"
check "docs/ARCHITECTURE.md existe" test -f "$ARCHITECTURE_DOC"

check "HP-01: Fluxo 2 documenta run_workflow com parallel() para Execution Waves (teto <= 3)" \
  bash -c "$(declare -f extract_maestro_section); sec=\$(extract_maestro_section '$ISSUE_PIPELINE_SKILL'); printf '%s\n' \"\$sec\" | grep -q 'run_workflow' && printf '%s\n' \"\$sec\" | grep -qE 'parallel\(' && printf '%s\n' \"\$sec\" | grep -qiE '(<= 3|max_concurrency.*3)'"

check "HP-02: Fluxo 2 documenta pipeline() para Merge Queue sequencial com os 4 estágios canônicos" \
  bash -c "$(declare -f extract_maestro_section); sec=\$(extract_maestro_section '$ISSUE_PIPELINE_SKILL'); printf '%s\n' \"\$sec\" | grep -qE 'pipeline\(' && printf '%s\n' \"\$sec\" | grep -q 'rebase_sync' && printf '%s\n' \"\$sec\" | grep -q 'run_accumulated_suite' && printf '%s\n' \"\$sec\" | grep -q 'ff_merge' && printf '%s\n' \"\$sec\" | grep -q 'cleanup_worktree'"

check "HP-03: Fluxo 2 define explicitamente Workspace \"inherit\" para leitura/auditoria" \
  bash -c "$(declare -f extract_maestro_section); sec=\$(extract_maestro_section '$ISSUE_PIPELINE_SKILL'); printf '%s\n' \"\$sec\" | grep -q '\"inherit\"' && printf '%s\n' \"\$sec\" | grep -qiE 'inherit.*(leitura|auditoria|pesquisa)'"

check "HP-04: Fluxo 2 define explicitamente Workspace \"share\" para escrita/build concorrente compartilhando storage Git" \
  bash -c "$(declare -f extract_maestro_section); sec=\$(extract_maestro_section '$ISSUE_PIPELINE_SKILL'); printf '%s\n' \"\$sec\" | grep -q '\"share\"' && printf '%s\n' \"\$sec\" | grep -qiE 'share.*(escrita|build|storage|worktree)'"

check "HP-05: Fluxo 2 define explicitamente Workspace \"branch\" para isolamento total clonado/ramificado" \
  bash -c "$(declare -f extract_maestro_section); sec=\$(extract_maestro_section '$ISSUE_PIPELINE_SKILL'); printf '%s\n' \"\$sec\" | grep -q '\"branch\"' && printf '%s\n' \"\$sec\" | grep -qiE 'branch.*(isolamento total|clonado|ramificado)'"

check "HP-06: Fluxo 2 preserva compatibilidade e fallback determinístico com worktree-manager.sh (WORKFLOW_RUNTIME_UNAVAILABLE)" \
  bash -c "$(declare -f extract_maestro_section); sec=\$(extract_maestro_section '$ISSUE_PIPELINE_SKILL'); printf '%s\n' \"\$sec\" | grep -q 'worktree-manager\.sh' && printf '%s\n' \"\$sec\" | grep -q 'WORKFLOW_RUNTIME_UNAVAILABLE' && printf '%s\n' \"\$sec\" | grep -q 'CONCURRENCY_CAP_EXCEEDED'"

check "HP-07: docs/ARCHITECTURE.md registra ADR consolidado cobrindo run_workflow, Workspace policy e fallback worktree-manager.sh" \
  bash -c "grep -q 'run_workflow' '$ARCHITECTURE_DOC' && grep -qE 'parallel\(' '$ARCHITECTURE_DOC' && grep -qE 'pipeline\(' '$ARCHITECTURE_DOC' && grep -q '\"inherit\"' '$ARCHITECTURE_DOC' && grep -q '\"share\"' '$ARCHITECTURE_DOC' && grep -q '\"branch\"' '$ARCHITECTURE_DOC' && grep -q 'worktree-manager\.sh' '$ARCHITECTURE_DOC'"

check "HP-08: Validação integral do contrato no repositório real (validate_maestro_contract)" \
  validate_maestro_contract "$REPO_ROOT"

check "HP-09: Teto de concorrência aceita ondas válidas (1, 2 e 3 workers)" \
  bash -c "$(declare -f validate_wave_concurrency); validate_wave_concurrency 1 && validate_wave_concurrency 2 && validate_wave_concurrency 3"

# =============================================================================
# SEÇÃO 2: EDGE CASES & FAILURE MODES (SIMULAÇÃO EM DIRETÓRIO TEMPORÁRIO)
# =============================================================================
echo ""
echo "--- 2. [EDGE CASES & FAILURE MODES] Detecção Determinística de Violações ---"

TMP_DIR="$(mktemp -d)"
cleanup() {
  rm -rf "$TMP_DIR"
}
trap cleanup EXIT

setup_valid_fixture() {
  local dir="$1"
  rm -rf "$dir"
  mkdir -p "$dir/skills/issue-pipeline" "$dir/docs"

  cat > "$dir/skills/issue-pipeline/SKILL.md" << 'EOF'
# Issue Pipeline

## 🚀 Fluxo 2: Modo Maestro (Multi-Issue Orchestration)

Backend `run_workflow` com teto <= 3 (`max_concurrency: 3`, `CONCURRENCY_CAP_EXCEEDED`):
- Execution Waves: `parallel(*wave_worker_tasks)`
- Merge Queue: `pipeline(rebase_sync, run_accumulated_suite, ff_merge, cleanup_worktree)`
- Política de `Workspace` no `invoke_subagent`:
  - `"inherit"`: leitura/auditoria
  - `"share"`: escrita/build concorrente compartilhando storage Git
  - `"branch"`: isolamento total clonado/ramificado
- Fallback `WORKFLOW_RUNTIME_UNAVAILABLE`: `./scripts/pipeline/worktree-manager.sh`
EOF

  cat > "$dir/docs/ARCHITECTURE.md" << 'EOF'
# Arquitetura

### Decisão 0019: Modernização do Modo Maestro com `run_workflow` e Política de `Workspace`
- `run_workflow` com `parallel()` e `pipeline()`
- `Workspace`: `"inherit"`, `"share"`, `"branch"`
- Fallback: `scripts/pipeline/worktree-manager.sh`
EOF
}

# EC-01: Fixture válida passa com exit 0
setup_valid_fixture "$TMP_DIR/valid"
check "EC-01: Fixture mínima válida passa na validação integral (exit 0)" \
  validate_maestro_contract "$TMP_DIR/valid"

# EC-02: Ausência de parallel() falha com MAESTRO_CONTRACT_VIOLATION (exit 1)
setup_valid_fixture "$TMP_DIR/missing_parallel"
sed -i '/parallel(/d' "$TMP_DIR/missing_parallel/skills/issue-pipeline/SKILL.md"
check "EC-02: Ausência de parallel() falha com MAESTRO_CONTRACT_VIOLATION (exit 1)" \
  bash -c "$(declare -f extract_maestro_section validate_maestro_contract); out=\$(validate_maestro_contract '$TMP_DIR/missing_parallel' 2>&1 || true); echo \"\$out\" | grep -q 'MAESTRO_CONTRACT_VIOLATION' && ! validate_maestro_contract '$TMP_DIR/missing_parallel' 2>/dev/null"

# EC-03: Ausência de pipeline() falha com MAESTRO_CONTRACT_VIOLATION (exit 1)
setup_valid_fixture "$TMP_DIR/missing_pipeline"
sed -i '/pipeline(/d' "$TMP_DIR/missing_pipeline/skills/issue-pipeline/SKILL.md"
check "EC-03: Ausência de pipeline() falha com MAESTRO_CONTRACT_VIOLATION (exit 1)" \
  bash -c "$(declare -f extract_maestro_section validate_maestro_contract); out=\$(validate_maestro_contract '$TMP_DIR/missing_pipeline' 2>&1 || true); echo \"\$out\" | grep -q 'MAESTRO_CONTRACT_VIOLATION' && ! validate_maestro_contract '$TMP_DIR/missing_pipeline' 2>/dev/null"

# EC-04: Omissão de modo de Workspace ("share") falha com MAESTRO_CONTRACT_VIOLATION (exit 1)
setup_valid_fixture "$TMP_DIR/missing_workspace_share"
sed -i '/"share"/d' "$TMP_DIR/missing_workspace_share/skills/issue-pipeline/SKILL.md"
check "EC-04: Omissão do modo Workspace \"share\" falha com MAESTRO_CONTRACT_VIOLATION (exit 1)" \
  bash -c "$(declare -f extract_maestro_section validate_maestro_contract); out=\$(validate_maestro_contract '$TMP_DIR/missing_workspace_share' 2>&1 || true); echo \"\$out\" | grep -q 'MAESTRO_CONTRACT_VIOLATION' && ! validate_maestro_contract '$TMP_DIR/missing_workspace_share' 2>/dev/null"

# EC-05: Omissão de modo de Workspace ("branch") falha com MAESTRO_CONTRACT_VIOLATION (exit 1)
setup_valid_fixture "$TMP_DIR/missing_workspace_branch"
sed -i '/"branch"/d' "$TMP_DIR/missing_workspace_branch/skills/issue-pipeline/SKILL.md"
check "EC-05: Omissão do modo Workspace \"branch\" falha com MAESTRO_CONTRACT_VIOLATION (exit 1)" \
  bash -c "$(declare -f extract_maestro_section validate_maestro_contract); out=\$(validate_maestro_contract '$TMP_DIR/missing_workspace_branch' 2>&1 || true); echo \"\$out\" | grep -q 'MAESTRO_CONTRACT_VIOLATION' && ! validate_maestro_contract '$TMP_DIR/missing_workspace_branch' 2>/dev/null"

# EC-06: Remoção do fallback worktree-manager.sh / WORKFLOW_RUNTIME_UNAVAILABLE falha com MAESTRO_CONTRACT_VIOLATION (exit 1)
setup_valid_fixture "$TMP_DIR/missing_fallback"
sed -i '/worktree-manager\.sh/d' "$TMP_DIR/missing_fallback/skills/issue-pipeline/SKILL.md"
check "EC-06: Ausência do fallback worktree-manager.sh falha com MAESTRO_CONTRACT_VIOLATION (exit 1)" \
  bash -c "$(declare -f extract_maestro_section validate_maestro_contract); out=\$(validate_maestro_contract '$TMP_DIR/missing_fallback' 2>&1 || true); echo \"\$out\" | grep -q 'MAESTRO_CONTRACT_VIOLATION' && ! validate_maestro_contract '$TMP_DIR/missing_fallback' 2>/dev/null"

# EC-07: Ausência de ADR consolidado em docs/ARCHITECTURE.md falha com MAESTRO_CONTRACT_VIOLATION (exit 1)
setup_valid_fixture "$TMP_DIR/missing_adr"
echo "# Arquitetura sem ADR do Maestro" > "$TMP_DIR/missing_adr/docs/ARCHITECTURE.md"
check "EC-07: Ausência do ADR em docs/ARCHITECTURE.md falha com MAESTRO_CONTRACT_VIOLATION (exit 1)" \
  bash -c "$(declare -f extract_maestro_section validate_maestro_contract); out=\$(validate_maestro_contract '$TMP_DIR/missing_adr' 2>&1 || true); echo \"\$out\" | grep -q 'MAESTRO_CONTRACT_VIOLATION' && ! validate_maestro_contract '$TMP_DIR/missing_adr' 2>/dev/null"

# EC-08: Onda com > 3 workers falha com CONCURRENCY_CAP_EXCEEDED (exit 1)
check "EC-08: Onda com 4 workers é rejeitada com CONCURRENCY_CAP_EXCEEDED (exit 1)" \
  bash -c "$(declare -f validate_wave_concurrency); out=\$(validate_wave_concurrency 4 2>&1 || true); echo \"\$out\" | grep -q 'CONCURRENCY_CAP_EXCEEDED' && ! validate_wave_concurrency 4 2>/dev/null"

# =============================================================================
# RESUMO FINAL
# =============================================================================
echo ""
echo "========================================================================"
echo " RESULTADO: $PASSED passed, $FAILED failed"
echo "========================================================================"

if [ "$FAILED" -gt 0 ]; then
  exit 1
fi
exit 0
