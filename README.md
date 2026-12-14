# my-agents (AIDD Engineering Harness v2)

Um **harness determinístico de engenharia para agentes de IA**, escrito em Go (`stdlib-only`), que envolve o agente com restrições executáveis, isolamento em `git worktree`, validação de contratos e telemetria — com superfície mínima de acoplamento para o plugin do Antigravity (AGY).

> O prompt diz **o que** o agente deve tentar fazer; o harness define as **condições mínimas verificáveis** (via exit code + diagnóstico curto) para avançar ou encerrar a tarefa.

---

## Quick Start (Prova Local em < 1s)

```bash
# 1. Compilar o binário e executar o loop de prova ponta a ponta (4 cenários)
make demo

# 2. Rodar toda a suíte Go com race detector e cobertura
make test

# 3. (Opcional) Rodar a suíte E2E live contra os runtimes reais (agy + codex) com asserções via AIDD_DEV_MODE=1
make e2e-live
```

Saída real medida de `make demo` (`./bin/aidd verify`):

```text
=== AIDD Harness Verification Loop ===
[PASS] 1. Sandbox Isolation (concurrent worktrees) (33ms)
    created isolated worktrees sandbox/task-a and sandbox/task-b without state collision
[PASS] 2. PreToolUse Guardrail (destructive command block) (0ms)
    blocked "git push --force origin main" under rule [git-force-push]
[PASS] 3. Contract, Golden Rule & Hygiene Violation (deterministic FAIL) (24ms)
    rejected invalid contract (5 errors), blocked tampering of internal/demo/demo_test.go, and caught 3 hygiene violations (FORBIDDEN_SUFFIX/ORPHAN)
[PASS] 4. Compliance, Integration Gate, Telemetry & Sandbox Cleanup (PASS) (349ms)
    contract valid, golden-rule clean, hygiene clean, gate=APPROVED (real cov=100.0%), telemetry=280 tokens, 2 worktrees cleaned
=== Verdict: PASS (total: 426ms) ===
```

O comando `make demo` (`./bin/aidd verify`) cria um repositório Git temporário isolado, sem rede e sem `gh`, e prova 4 cenários em sequência:
1. **Isolamento de Sandbox (`aidd sandbox`)**: abre duas worktrees concorrentes (`task-a` e `task-b`) sem colisão de estado e sem tocar na `main`.
2. **Bloqueio PreToolUse (`aidd guard`)**: intercepta um payload destrutivo (`git push --force origin main`) e retorna `FAIL` antes da execução.
3. **Violação de Contrato & Golden Rule (`aidd contract` + `aidd guard`)**: rejeita um contrato incompleto e bloqueia adulteração em `internal/**/*_test.go`.
4. **Conformidade, Gate & Cleanup (`aidd gate` + `aidd sandbox`)**: reverte a violação, valida contrato + diff válido (`APPROVED`), limpa as worktrees e imprime o tempo real de execução.

---

## Instalação (Antigravity AGY e OpenAI Codex CLI)

Pré-requisitos: Go `>= 1.22` e Git.

### Opção 1 — Instalação Online (Recomendada, sem `git clone`)

O binário `aidd` embute os assets canônicos (`hooks.json`, `plugin.json`, `rules/AGENTS.md`, `skills/*/SKILL.md` e `adapters/codex/hooks.json`) via `//go:embed`, permitindo instalar o harness em qualquer máquina sem clonar o repositório:

```bash
go install github.com/VitorJacom/my-agents/cmd/aidd@latest

# Instalar no Antigravity (AGY) — cria plugin global em ~/.gemini/config/plugins/my-agents
aidd install --runtime agy

# Instalar no OpenAI Codex CLI — faz merge idempotente em ~/.codex (preservando hooks existentes)
aidd install --runtime codex
```

> **Notas:**
> - Certifique-se de que `$(go env GOPATH)/bin` esteja no seu `$PATH`.
> - No **AGY**, o comando registra os assets como plugin nativo global (`~/.gemini/config/plugins/my-agents`). No **Codex CLI**, faz merge idempotente em `~/.codex/hooks.json` preservando hooks de terceiros (aceite o prompt de confiança de hooks uma vez na TUI interativa do `codex`).
> - Todo novo terminal em qualquer projeto herda automaticamente `SessionStart` (`aidd context`) e `PreToolUse` (`aidd guard` + `--golden-rule`).

### Opção 2 — Instalação Local via `git clone` (Desenvolvimento / Customização)

```bash
# 1. Clonar o repositório e compilar o binário do harness
git clone https://github.com/VitorJacom/my-agents.git
cd my-agents
make build

# 2. (Opcional) Instalar o binário aidd no PATH para uso em qualquer projeto
cp bin/aidd ~/.local/bin/aidd

# 3. Registrar o plugin no Antigravity (AGY) ou instalar a partir do checkout local
agy plugin install "$(pwd)"
agy plugin list

# Ou instalar explicitamente a partir do diretório local:
./bin/aidd install --runtime agy --source . --target ~/.gemini/config/plugins/my-agents
./bin/aidd install --runtime codex --source . --target ~/.codex
```

> Os hooks em `hooks.json` operam em modo **fail-closed**: resolvem `./bin/aidd` ➔ `aidd` no `PATH` ➔ `go run ./cmd/aidd`, falhando explicitamente caso o harness não esteja disponível.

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
| `aidd install` | Instala e faz merge idempotente de hooks, regras e skills para `agy` ou `codex` (usando assets embutidos ou `--source`) |
| `aidd trace` | Inspeciona o log de rastreamento de execuções do harness (Dev Mode) |
| `aidd version` | Imprime versão e commit do binário |

---

## Configuração por Projeto (`.aidd.json`) & Bypass Controlado

Cada repositório pode customizar os padrões de testes protegidos pela Golden Rule criando um arquivo `.aidd.json` na raiz do projeto:

```json
{
  "protected_tests": [
    "**/*.test.ts",
    "**/*.spec.ts",
    "tests/**/test_*.py",
    "internal/**/*_test.go"
  ],
  "disable_golden_rule": false
}
```

- `protected_tests`: lista de padrões glob para os testes protegidos da stack do projeto (TypeScript, Python, Go, etc.).
- `disable_golden_rule`: quando `true`, desativa a checagem da Golden Rule neste repositório.
- **Bypass explícito para refatorações intencionais de testes**: defina `AIDD_ALLOW_TEST_EDIT=1` no ambiente ao executar edições planejadas de testes (ex.: `AIDD_ALLOW_TEST_EDIT=1 aidd guard --golden-rule --base main`).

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
