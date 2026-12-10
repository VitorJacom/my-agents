# Contexto Canônico do Projeto (`PROJECT_CONTEXT.md`)

## 🛠️ Stack Tecnológica & Dependências
- **CLI Unificado em Go (`aidd`)**: Definido em `go.mod` (Go $\ge$ 1.22, stdlib-only — **zero dependências externas**).
- **Automação & Wrappers**: Bash (`set -euo pipefail`) e Python 3 (stdlib) para hooks, bootstrap (`scripts/lib/aidd-bootstrap.sh`) e wrappers Strangler Fig.
- **Invariante**: Proibido adicionar ou supor dependências externas sem aprovação explícita.

## 📂 Estrutura Canônica de Diretórios
- `go.mod`, `cmd/aidd/`, `internal/`: Manifesto Go, entrypoint do CLI `aidd` e pacotes de domínio (`cli/`, `contract/`, `gate/`, `metrics/`, cobertura $\ge$ 85%).
- `src/`: Código-fonte de produção.
- `scripts/`: Automação modular em `scripts/lib/` (`aidd-bootstrap.sh`), `hooks/`, `pipeline/`, `statusline/` e `migrations/`.
- `tests/`: Suíte via `tests/run.sh` (`tests/core/` imutável; `tests/features/` em `pipeline/`, `governance/`, `ui-ux/`, `wiki/` e `statusline/`).
- `docs/`: Documentação viva e GitHub Wiki sincronizada via `.github/workflows/wiki-sync.yml` (validada em `tests/features/wiki/test_wiki_structure_and_links.sh`):
  - **Estrutura Wiki**: `Home.md`, `_Sidebar.md`, `_Footer.md`, `Getting-Started.md`, `AIDD-Manifesto.md`, `System-Architecture.md`, `Troubleshooting.md`, `ARCHITECTURE.md`.
  - **Catálogos & Subpastas**: `Subagents.md` (`agents/Agent-*.md`), `Skills-Catalog.md` (`skills/Skill-*.md`), `Scripts-Catalog.md` (`scripts/Script-*.md`), `Tests-Catalog.md` (`tests/Test-*.md`).

## 🛑 Regras e Invariantes Estritas (Anti-Alucinação)
1. **Grounding Mandatório**: Não invente diretórios ou convenções de nomenclatura fora do padrão declarado acima.
2. **Duplo Gate**: Nenhuma alteração é comitada sem passar pela auditoria de conformidade do Gatekeeper.

## 🎯 Rastreamento & GitHub Governance
- **Active Epic (Milestone)**: "Epic: AIDD Core & Engineering Governance" # Active Milestone / Épico padrão ou 'None'
- **GitHub Project v2**:
  - **Owner**: "VitorJacom"
  - **Project Number**: 1 # Defina o número do projeto ou 'None'
  - **Status Field**: "Status"
  - **Release Field**: "Release" # Campo customizado de versão (v1.0.0, v1.1.0, v1.2.0, Backlog / Future)
  - **Default Release**: "v1.1.0"


