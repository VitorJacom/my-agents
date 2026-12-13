# my-agents (AIDD Engineering Harness v2)

Um **harness determinístico de engenharia para agentes de IA**, escrito em Go (`stdlib-only`), que envolve o agente com restrições executáveis, isolamento em `git worktree`, validação de contratos e telemetria — com superfície mínima de acoplamento para o plugin do Antigravity (AGY).

> O prompt diz **o que** o agente deve tentar fazer; o harness define as **condições mínimas verificáveis** (via exit code + diagnóstico curto) para avançar ou encerrar a tarefa.

---

## Quick Start (Prova Local em ~10s)

```bash
# 1. Compilar o binário e executar o loop de prova ponta a ponta (4 cenários)
make demo

# 2. Rodar toda a suíte Go com race detector e cobertura
make test
```

O comando `make demo` (`./bin/aidd verify`) cria um repositório Git temporário isolado, sem rede e sem `gh`, e prova 4 cenários em sequência:
1. **Isolamento de Sandbox (`aidd sandbox`)**: abre duas worktrees concorrentes (`task-a` e `task-b`) sem colisão de estado e sem tocar na `main`.
2. **Bloqueio PreToolUse (`aidd guard`)**: intercepta um payload destrutivo (`git push --force origin main`) e retorna `FAIL` antes da execução.
3. **Violação de Contrato & Golden Rule (`aidd contract` + `aidd guard`)**: rejeita um contrato incompleto e bloqueia adulteração em `internal/**/*_test.go`.
4. **Conformidade, Gate & Cleanup (`aidd gate` + `aidd sandbox`)**: reverte a violação, valida contrato + diff válido (`APPROVED`), limpa as worktrees e imprime o tempo real de execução.

---

## Subcomandos do `aidd`

| Subcomando | Responsabilidade |
| :--- | :--- |
| `aidd guard` | Hook `PreToolUse` (bloqueia comandos destrutivos/secrets/force-push) e `--golden-rule` (protege testes invariantes) |
| `aidd sandbox` | Gerencia worktrees Git isoladas (`create`, `list`, `clean`) |
| `aidd validate-interface-contract` | Valida os 5 pilares do `## Interface Contract` (Signatures, Types & Interfaces, Inputs, Outputs, Errors) |
| `aidd contract-integration-gate` | Executa testes com timeout rígido, valida cobertura mínima (`>= 85%`) e retorna veredito estruturado |
| `aidd context` | Hook `SessionStart`: carrega `PROJECT_CONTEXT.md` + estado volátil do Git |
| `aidd metrics-collector` | Coleta telemetria estruturada de execuções |
| `aidd verify` | Loop fechado de prova ponta a ponta (4 cenários auto-limpantes) |
| `aidd version` | Imprime versão e commit do binário |

---

## Superfície do Plugin AGY (4 Pontos de Acoplamento)

- `hooks.json` ➔ dispara `aidd guard` (`PreToolUse`) e `aidd context` (`SessionStart`) com política **fail-closed** (`./bin/aidd` ➔ `aidd` ➔ `go run ./cmd/aidd` ➔ erro explícito instruindo `make build`).
- `rules/AGENTS.md` ➔ fluxo cognitivo mínimo (~1.5 KB).
- `agents/` ➔ 5 papéis universais enxutos (`planner`, `system-architect`, `coder`, `qa-engineer`, `gatekeeper`).
- `skills/` ➔ 4 fluxos universais (`harness-loop`, `plan-feature`, `git-workflow`, `pr`).

---

## Histórico v1

Todo o conteúdo da v1 (UI/UX, Game Dev, GitHub Projects v2, Wiki e scripts legados) está preservado na tag Git `v1-legacy`:

```bash
git show v1-legacy:<caminho/do/arquivo>
```
