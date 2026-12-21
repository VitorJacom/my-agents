# my-agents (MYA Engineering Harness v2)

Um **harness determinístico de engenharia para agentes de IA**, escrito em Go (`stdlib-only`), que envolve o agente com restrições executáveis, isolamento em `git worktree`, validação de contratos e telemetria — com superfície mínima de acoplamento para o plugin do Antigravity (AGY).

> O prompt diz **o que** o agente deve tentar fazer; o harness define as **condições mínimas verificáveis** (via exit code + diagnóstico curto) para avançar ou encerrar a tarefa.

---

## Quick Start (Prova Local em < 1s)

```bash
# 1. Compilar o binário e executar o loop de prova ponta a ponta (4 cenários)
make demo

# 2. Rodar toda a suíte Go e impor 85% agregado em internal/
make test

# 3. E2E live por perfil, com Codex/AGY e as sessões de plano já autenticadas
make e2e-live PROFILE=runtime-hooks
make e2e-live PROFILE=agent-workflow
```

O E2E live compila e usa somente `./bin/mya` desta worktree. Cria hooks de projeto em fixtures temporárias e apaga os diretórios ao terminar. No Codex, copia apenas `auth.json` para um `CODEX_HOME` temporário (pode-se escolher a origem com `MYA_E2E_CODEX_SOURCE_HOME`); no AGY, usa `HOME`/`XDG` temporários com a sessão de plano já guardada no keyring do sistema operacional. Assim, valida os CLIs com as cotas de assinatura, sem exigir API keys nem usar cobrança por API. Plugins e configurações globais não são carregados nem modificados; o keyring do AGY continua sendo o mesmo do usuário. Variáveis de API key herdadas são removidas do processo live para impedir uma troca silenciosa do tipo de cobrança. O binário global e as configurações globais não são alterados.

`runtime-hooks` verifica contexto e bloqueios dos hooks; `agent-workflow` conduz os CLIs por Initialization e Inception até a aprovação humana pendente, exigindo delegação real a um subagente. Cada perfil tem evidência local independente vinculada ao mesmo commit e árvore. O gate de push pede todos os perfis exigidos pelos caminhos alterados.

O propósito, os limites de uso e as fontes oficiais consultadas estão registrados em [docs/testing/live-cli-plan-usage.md](docs/testing/live-cli-plan-usage.md). Essa nota registra a intenção do projeto; não substitui nem altera os termos dos provedores.

O workflow hospedado [CLI Version and Install Smoke](.github/workflows/cli-install-smoke.yml) instala/verifica o Codex CLI, verifica o AGY quando disponível e executa `mya install --dry-run` em diretórios temporários. Ele valida versões e integração de instalação sem autenticar em sessões de plano e sem chamar modelos. Portanto, esse smoke não substitui `make e2e-live`, que é uma validação local separada com CLIs autenticados.

Saída real medida de `make demo` (`./bin/mya verify`):

```text
=== MYA Harness Verification Loop ===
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

O comando `make demo` (`./bin/mya verify`) cria um repositório Git temporário isolado, sem rede e sem `gh`, e prova 4 cenários em sequência:
1. **Isolamento de Sandbox (`mya sandbox`)**: abre duas worktrees concorrentes (`task-a` e `task-b`) sem colisão de estado e sem tocar na `main`.
2. **Bloqueio PreToolUse (`mya guard`)**: intercepta um payload destrutivo (`git push --force origin main`) e retorna `FAIL` antes da execução.
3. **Violação de Contrato & Golden Rule (`mya contract` + `mya guard`)**: rejeita um contrato incompleto e bloqueia adulteração em `internal/**/*_test.go`.
4. **Conformidade, Gate & Cleanup (`mya gate` + `mya sandbox`)**: reverte a violação, valida contrato + diff válido (`APPROVED`), limpa as worktrees e imprime o tempo real de execução.

---

## Instalação (Antigravity AGY e OpenAI Codex CLI)

Pré-requisitos: Go `>= 1.22` e Git.

### Opção 1 — Instalação Online (Recomendada, sem `git clone`)

O binário `mya` embute os assets canônicos (`hooks.json`, `plugin.json`, `rules/AGENTS.md`, `skills/*/SKILL.md`, `agents/*/agent.md` e `adapters/codex/hooks.json`) via `//go:embed`, permitindo instalar o harness em qualquer máquina sem clonar o repositório:

```bash
go install github.com/VitorJacom/my-agents/cmd/mya@latest

# Instalar no Antigravity (AGY) — cria plugin global em ~/.gemini/config/plugins/my-agents
mya install --runtime agy

# Instalar no OpenAI Codex CLI — faz merge idempotente em ~/.codex (preservando hooks existentes)
mya install --runtime codex
```

> **Notas:**
> - Certifique-se de que `$(go env GOPATH)/bin` esteja no seu `$PATH`.
> - No **AGY**, o comando registra os assets como plugin nativo global (`~/.gemini/config/plugins/my-agents`). No **Codex CLI**, faz merge idempotente em `~/.codex/hooks.json` preservando hooks de terceiros (aceite o prompt de confiança de hooks uma vez na TUI interativa do `codex`).
> - O instalador global mantém o binário canônico em `~/.local/bin/mya`. Para atualizar esse binário e remover duplicatas executáveis chamadas `mya` ou `aidd` encontradas no `$PATH` e em `~/go/bin`, use `mya install --runtime agy --clean-duplicates` (ou `--runtime codex`).
> - Todo novo terminal em qualquer projeto herda automaticamente `SessionStart` (`mya context`) e `PreToolUse` (`mya guard` + `--golden-rule`).

### Opção 2 — Instalação Local via `git clone` (Desenvolvimento / Customização)

```bash
# 1. Clonar o repositório e compilar o binário do harness
git clone https://github.com/VitorJacom/my-agents.git
cd my-agents
make build

# 2. (Opcional) Instalar o binário mya no PATH para uso em qualquer projeto
cp bin/mya ~/.local/bin/mya

# 3. Registrar o plugin no Antigravity (AGY) ou instalar a partir do checkout local
agy plugin install "$(pwd)"
agy plugin list

# Ou instalar explicitamente a partir do diretório local:
./bin/mya install --runtime agy --source . --target ~/.gemini/config/plugins/my-agents
./bin/mya install --runtime codex --source . --target ~/.codex
```

> Os hooks em `hooks.json` operam em modo **fail-closed** e resolvem nesta ordem: `$root/bin/mya` ➔ `go run ./cmd/mya` (se o checkout do projeto tiver `go.mod` e `cmd/mya`) ➔ `~/.local/bin/mya` ➔ `mya` no `PATH`. Falham explicitamente caso o harness não esteja disponível.

---

## Subcomandos do `mya`

| Subcomando | Responsabilidade |
| :--- | :--- |
| `mya guard` | Hook `PreToolUse` (bloqueia comandos destrutivos/secrets/force-push) e `--golden-rule` (protege testes invariantes) |
| `mya init` | Cria `.mya.json` e prepara o `.gitignore` para estado local do workflow |
| `mya sandbox` | Gerencia worktrees Git isoladas (`create`, `list`, `clean`) |
| `mya validate-interface-contract` | Valida os 5 pilares do `## Interface Contract` (Signatures, Types & Interfaces, Inputs, Outputs, Errors) |
| `mya contract-integration-gate` | Executa testes com timeout rígido, valida cobertura mínima (`>= 85%`) e retorna veredito estruturado |
| `mya context` | Hook `SessionStart`: carrega `PROJECT_CONTEXT.md` + estado volátil do Git |
| `mya metrics-collector` | Coleta telemetria estruturada de execuções |
| `mya verify` | Loop fechado de prova ponta a ponta (4 cenários auto-limpantes) |
| `mya install` | Instala e faz merge idempotente de hooks, regras e skills para `agy` ou `codex` (usando assets embutidos ou `--source`) |
| `mya trace` | Inspeciona o log de rastreamento de execuções do harness (Dev Mode) |
| `mya workflow` | Mantém lifecycle local, diretivas, aprovações humanas e evidências por tarefa |
| `mya version` | Imprime versão e commit do binário |

Para projetos Go, o gate roda os testes e mede cobertura agregada diretamente do perfil de `go test`:

```bash
mya contract-integration-gate --repo . --go-test-packages './...' --go-cover-packages './internal/...' --min-coverage 85 --json
```

`--go-test-packages` escolhe os pacotes testados; `--go-cover-packages` escolhe os pacotes instrumentados e, por padrão, herda os pacotes testados. O perfil temporário fica fora do repositório, e esse modo rejeita `--coverage` manual. O modo genérico `--test-cmd` continua disponível para outras stacks, mas ainda não tem extração automática de cobertura.

### Workflow local

Cada workflow persiste estado e eventos em `.mya/workflows/` e pode ser retomado em outra sessão:

```bash
mya workflow start --scope quick --intent "Corrigir o cálculo de arredondamento" --json
mya workflow list
mya workflow status --json <workflow-id>
mya workflow next <workflow-id>
cat stage-result.json | mya workflow report <workflow-id>
cat human-decision.json | mya workflow approve <workflow-id>
```

`report` e `approve` leem exatamente um objeto JSON de `stdin`. Artefatos de especificação ficam em `.mya/workflows/<workflow-id>/artifacts/`; o engine calcula e confere seus SHA-256 antes de aceitar o report ou a aprovação. O engine também vincula a evidência de qualidade ao snapshot da worktree, sem exigir que um agente invente fingerprints. Aprovações precisam referenciar o evento pendente e o fingerprint apresentado pelo workflow. O hook bloqueia `approve` em chamadas de ferramenta do agente; o desenvolvedor executa essa confirmação no próprio terminal depois de revisar o gate.

O estado do workflow calcula e armazena `execution_waves`: Bolts dependentes ou com arquivos-alvo sobrepostos ficam em ondas diferentes. O MVP ainda executa um Bolt por vez; a wave é uma agenda validada, não um despacho paralelo habilitado.

O `SessionStart` mostra um resumo curto dos workflows ativos e da próxima ação. O gate pode vincular e persistir um resultado ao Bolt e ao snapshot atual usando `--workflow-id`, `--workflow-repo` e `--repo` apontando para a worktree aprovada. Nessa modalidade, o gate usa os arquivos-alvo do Bolt e o commit-base capturado ao criar a worktree para rodar a higiene. Hoje, o gate vinculado exige `--go-test-packages` para medir cobertura automaticamente e rejeita percentuais manuais, saídas simuladas e `--skip-hygiene`. Os adapters de cobertura para outras stacks ainda precisam ser implementados; até lá, o gate de workflow bloqueia essas stacks em vez de confiar em percentual informado por agente. Se o snapshot ou o commit mudar durante a execução, o gate rejeita a evidência como stale. O runtime conduz a delegação em contextos separados; se não puder fazê-lo, Construction fica bloqueada.

---

## Configuração por Projeto (`.mya.json`) & Bypass Controlado

Cada repositório pode customizar os padrões de testes protegidos pela Golden Rule criando um arquivo `.mya.json` na raiz do projeto:

```json
{
  "approval_mode": "terminal",
  "protected_tests": [
    "**/*.test.ts",
    "**/*.spec.ts",
    "tests/**/test_*.py",
    "internal/**/*_test.go"
  ],
  "allowed_commands": [],
  "disable_golden_rule": false
}
```

- `approval_mode`: `terminal` (padrão) ou `chat`, define onde aprovações humanas do workflow podem ser registradas.
- `protected_tests`: lista de padrões glob para os testes protegidos da stack do projeto (TypeScript, Python, Go, etc.).
- `allowed_commands`: executáveis permitidos pelo sandbox endurecido para stacks não-Go.
- `disable_golden_rule`: quando `true`, desativa a checagem da Golden Rule neste repositório.
- **Bypass explícito para refatorações intencionais de testes**: defina `MYA_ALLOW_TEST_EDIT=1` no ambiente ao executar edições planejadas de testes (ex.: `MYA_ALLOW_TEST_EDIT=1 mya guard --golden-rule --base main`).

Os arquivos legados `.aidd/` e `.aidd.json` são ignorados pelo `mya` e podem ser removidos com segurança.

---

## Superfície do Plugin AGY (4 Pontos de Acoplamento)

- `hooks.json` ➔ dispara `mya guard` (`PreToolUse`) e `mya context` (`SessionStart`) com política **fail-closed** (`$root/bin/mya` ➔ `go run ./cmd/mya` no checkout ➔ `~/.local/bin/mya` ➔ `mya` no `PATH`).
- `rules/AGENTS.md` ➔ fluxo cognitivo mínimo (~1.5 KB).
- `agents/` ➔ 6 papéis universais (`researcher`, `software-architect`, `planner`, `implementer`, `quality-engineer`, `reviewer`). O instalador Codex projeta definições marcadas como subagentes para TOML a partir do Markdown canônico.
- `skills/` ➔ 4 fluxos universais (`orchestrate-development`, `specify-change`, `implement-change`, `review-change`).

---

## Histórico v1

Todo o conteúdo da v1 (UI/UX, Game Dev, GitHub Projects v2, Wiki e scripts legados) está preservado na tag Git `v1-legacy`:

```bash
git show v1-legacy:<caminho/do/arquivo>
```
