# my-agents (`mya`)

Harness determinístico de engenharia para agentes de IA, escrito em Go (`stdlib-only`, sem dependências externas). Integra-se ao **OpenAI Codex CLI** e ao **Antigravity (AGY)** via hooks `SessionStart` e `PreToolUse`, isolamento por `git worktree` e gates locais com política **fail-closed**.

![Terminal demo of mya verify and mya guard](docs/assets/demo.gif)

## O que o `mya` faz na prática

O binário `mya` aplica verificações locais por código de saída (`exit != 0`) sem depender de prompts extensos:

- **Guardrails `PreToolUse` (`mya guard`):** intercepta `git push --force`, exposição de segredos em comandos, SQL destrutivo (`DROP TABLE`, `TRUNCATE`, `DELETE FROM` sem `WHERE`), remoção recursiva de diretórios de estado (`data/`, `db/`, `migrations/`, `prisma/`, `supabase/`) e `docker volume rm` / `docker compose down -v` fora de diretórios temporários.
- **Proteção de testes invariantes (`--golden-rule`):** bloqueia alterações não autorizadas em arquivos de teste definidos em `.mya.json` (por padrão `internal/**/*_test.go`). Refatorações intencionais exigem bypass explícito (`MYA_ALLOW_TEST_EDIT=1`).
- **Isolamento por tarefa (`mya sandbox`):** cria, lista e limpa `git worktree` dedicadas para manter a branch principal limpa durante a implementação.
- **Gate de integração e higiene (`mya gate`):** executa testes com timeout, calcula cobertura agregada em projetos Go e verifica violações estruturais no diff (arquivos fora do contrato, sufixos proibidos como `*_v2`, símbolos órfãos e deriva de documentação).

## Instalação

Pré-requisitos: Go `>= 1.22` e Git. O binário embute os assets de runtime (`hooks.json`, `plugin.json`, `rules/`, `skills/`, `agents/`, `adapters/codex/hooks.json`) via `//go:embed`.

```bash
# 1. Instalar o binário (garanta que $(go env GOPATH)/bin esteja no PATH)
go install github.com/VitorJacom/my-agents/cmd/mya@latest

# 2. Registrar os hooks no seu CLI (merge idempotente; preserva hooks existentes)
mya install --runtime codex   # grava em ~/.codex/hooks.json e projeta subagentes .toml
mya install --runtime agy     # grava plugin global em ~/.gemini/config/plugins/my-agents

# 3. Inicializar configuração local no repositório alvo (.mya.json + .gitignore)
mya init
```

## Verificar localmente (sem API keys, sem rede)

```bash
git clone https://github.com/VitorJacom/my-agents.git
cd my-agents

# Compila ./bin/mya e executa 4 cenários em um repo Git temporário isolado
make demo

# Roda a suíte Go completa (-race) e valida cobertura agregada >= 85% em internal/
make test
```

Você também pode testar o parser de hooks diretamente via `stdin`:

```bash
# Deve retornar decision=block e exit status 2
printf '{"tool_name":"Bash","tool_input":{"command":"git push --force origin main"}}\n' \
  | ./bin/mya guard --runtime codex

# Verifica integridade dos testes protegidos contra origin/main
./bin/mya guard --golden-rule --repo . --base origin/main
```

## Configuração por repositório (`.mya.json`)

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

- `approval_mode`: `terminal` (padrão) ou `chat` — define onde aprovações humanas de workflow são aceitas.
- `protected_tests`: padrões glob protegidos pela Golden Rule neste repositório.
- `allowed_commands`: lista de executáveis permitidos no sandbox endurecido para stacks não-Go.
- `disable_golden_rule`: desativa a Golden Rule neste repositório quando `true`.
- **Bypass explícito:** `MYA_ALLOW_TEST_EDIT=1 mya guard --golden-rule --base main`.

## Subcomandos

| Subcomando | Função |
| :--- | :--- |
| `mya guard` | Hook `PreToolUse` (comandos destrutivos, segredos, fronteiras de workflow) e `--golden-rule` |
| `mya gate` (`contract-integration-gate`) | Executa testes com timeout, mede cobertura real (Go) e roda o Hygiene Gate |
| `mya sandbox` | Gerencia `git worktree` isoladas (`create`, `list`, `clean`) |
| `mya context` | Hook `SessionStart`: injeta `PROJECT_CONTEXT.md`, estado Git e workflows ativos |
| `mya workflow` | Gerencia estado local em `.mya/workflows/`, hashes SHA-256 de artefatos e aprovações |
| `mya validate-interface-contract` | Valida a estrutura de contratos de interface |
| `mya install` / `init` / `verify` | Instalação multi-runtime, bootstrap de `.mya.json` e verificação local |
| `mya trace` / `metrics` / `version` | Inspeciona logs do `MYA_DEV_MODE=1`, telemetria local e versão do binário |

## Escopo e limitações conhecidas

- **Camada determinística, não corretor de modelo:** o `mya` aplica invariantes verificáveis por exit code (hooks, worktrees, contratos e cobertura); ele não substitui bons testes nem garante correção lógica além do que a suíte verifica.
- **Interceptação no Codex CLI:** nas versões atuais do Codex CLI, o hook `PreToolUse` dispara em chamadas de shell (`Bash`), mas ainda não intercepta o `apply_patch` nativo antes da escrita em disco. Nesse runtime, a `--golden-rule` bloqueia o avanço na próxima chamada de shell (ex.: `go test`) e no `mya gate`.
- **Cobertura automática:** a extração automática de cobertura (`--go-test-packages` / `--go-cover-packages`) suporta apenas projetos Go; outras stacks usam `--test-cmd` sem extração automática de cobertura.
- **Testes E2E live:** `make e2e-live` executa `codex` e `agy` reais usando as sessões autenticadas da máquina e é estritamente manual/opcional (não integra `make test` nem o CI).

## Documentação adicional

- [docs/workflow.md](docs/workflow.md) — Instalação a partir de clone, workflow local (`mya workflow`), gate de cobertura Go, testes E2E live e superfície do plugin.
- [docs/testing/live-cli-plan-usage.md](docs/testing/live-cli-plan-usage.md) — Escopo, isolamento de credenciais e limites de uso dos testes E2E live.
