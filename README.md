# my-agents (AIDD Engineering Harness v2)

Um **harness determinístico de engenharia para agentes de IA**, escrito em Go (`stdlib-only`), projetado para envolver agentes com restrições executáveis, isolamento de ambiente, validação de contratos e telemetria — com superfície mínima de configuração para o plugin do Antigravity (AGY).

> O prompt diz **o que** o agente deve tentar fazer; o harness define as **condições mínimas verificáveis** (via exit code + diagnóstico curto) para avançar ou encerrar a tarefa.

---

## Princípios Arquiteturais

1. **Código executável > Markdown**: Regras verificáveis mecanicamente vivem no binário `aidd` (Go), não em paredes de texto que LLMs ignoram quando o contexto enche.
2. **Agnóstico de domínio**: O harness valida invariantes universais de engenharia (contratos, testes, cobertura, proteção de `tests/core/`, isolamento em worktree) sem acoplamento a UI/UX, frameworks ou boards pessoais do GitHub.
3. **100% local e auto-contido**: Compila e roda localmente com Go `>= 1.22` (zero dependências externas, sem `gh` ou rede).
4. **Superfície fina de plugin (4 pontos de acoplamento)**:
   - `hooks.json` ➔ intercepta eventos do AGY e dispara `aidd` (política *fail-closed*).
   - `rules/AGENTS.md` ➔ fluxo cognitivo mínimo (~1.5 KB).
   - `agents/` ➔ papéis universais (`planner`, `system-architect`, `coder`, `qa-engineer`, `gatekeeper`).
   - `skills/` ➔ fluxos universais (`plan-feature`, `pr`, `git-workflow`).

---

## Quick Start

```bash
# Rodar a suíte de testes Go com race detector e cobertura
go test -race -cover ./...

# Compilar o binário do harness
go build -o bin/aidd ./cmd/aidd

# Verificar versão e subcomandos disponíveis
./bin/aidd version
```

---

## Subcomandos do `aidd`

| Subcomando | Status | Responsabilidade |
| :--- | :--- | :--- |
| `validate-interface-contract` | Disponível | Valida os 5 pilares do `## Interface Contract` (Signatures, Types & Interfaces, Inputs, Outputs, Errors) |
| `contract-integration-gate` | Disponível | Executa testes com timeout rígido, valida cobertura mínima e retorna veredito estruturado (`PASS`/`FAIL`) |
| `metrics-collector` | Disponível | Coleta telemetria estruturada de execuções |
| `guard` | Bloco 2 | Hook `PreToolUse` (bloqueio de comandos destrutivos + *Golden Rule* em `tests/core/`) |
| `sandbox` | Bloco 2 | Gerenciamento determinístico de `git worktree` isolado (`create` / `list` / `clean`) |
| `verify` | Bloco 3 | Entrypoint de prova local (alvo ~10s): testa diff inválido (`FAIL`) e diff válido (`PASS`) |

---

## Histórico v1

O estado anterior ao corte v2 (incluindo skills de UI/UX, Game Dev, automações de GitHub Projects v2 e Wiki) está preservado imutavelmente na tag Git `v1-legacy`:

```bash
git show v1-legacy:<caminho/do/arquivo>
```
