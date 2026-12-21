# Workflow Local, Gate de Cobertura e E2E Live

Este documento concentra a referência operacional avançada do `my-agents` (`mya`) para desenvolvimento local, gerenciamento de workflows encadeados, gate de cobertura e execução dos testes E2E com CLIs autenticados.

---

## Instalação Local a partir de Checkout (`git clone`)

Para desenvolvimento ou customização do binário e dos assets do plugin:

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

Para atualizar o binário canônico (`~/.local/bin/mya`) e remover duplicatas executáveis (`mya` ou `aidd`) presentes no `$PATH` ou em `~/go/bin`:

```bash
mya install --runtime agy --clean-duplicates
# ou
mya install --runtime codex --clean-duplicates
```

### Política de Resolução Fail-Closed dos Hooks

Os hooks em `hooks.json` operam em modo **fail-closed** e resolvem o binário nesta ordem estrita:

1. `$root/bin/mya`
2. `go run ./cmd/mya` (quando o checkout atual contém `go.mod` e `cmd/mya`)
3. `~/.local/bin/mya`
4. `mya` no `$PATH`

Se nenhuma fonte estiver disponível, o hook encerra com erro explícito em vez de liberar a ação silenciosamente.

---

## Gate de Integração e Cobertura Real (Go)

Para projetos Go, o gate executa a suíte de testes com timeout rígido e extrai a cobertura agregada diretamente do perfil de `go test`:

```bash
mya contract-integration-gate \
  --repo . \
  --go-test-packages './...' \
  --go-cover-packages './internal/...' \
  --min-coverage 85 \
  --json
```

- `--go-test-packages`: seleciona os pacotes testados.
- `--go-cover-packages`: seleciona os pacotes instrumentados (por padrão, herda `--go-test-packages`).
- O perfil temporário é gravado fora do repositório; esse modo rejeita `--coverage` informado manualmente.
- O modo genérico `--test-cmd` continua disponível para outras stacks, sem extração automática de cobertura.

---

## Workflow Local (`mya workflow`)

Cada workflow persiste estado, artefatos e eventos em `.mya/workflows/` e pode ser retomado entre sessões:

```bash
mya workflow start --scope quick --intent "Corrigir o cálculo de arredondamento" --json
mya workflow list
mya workflow status --json <workflow-id>
mya workflow next <workflow-id>
cat stage-result.json | mya workflow report <workflow-id>
cat human-decision.json | mya workflow approve <workflow-id>
```

### Garantias do Engine

- **Entrada estruturada:** `report` e `approve` leem exatamente um objeto JSON de `stdin`.
- **Integridade de artefatos:** artefatos de especificação ficam em `.mya/workflows/<workflow-id>/artifacts/`; o engine calcula e valida seus hashes SHA-256 antes de aceitar reports ou aprovações.
- **Vínculo ao snapshot:** evidências de qualidade ficam vinculadas ao snapshot real da worktree. Se o snapshot ou o commit mudar durante a execução, o gate rejeita a evidência como *stale*.
- **Aprovação humana obrigatória:** o hook `PreToolUse` bloqueia `mya workflow approve` quando invocado por ferramentas do agente; o desenvolvedor confirma a transição no próprio terminal após revisar o gate (ou conforme `approval_mode` em `.mya.json`).
- **Agenda em ondas (`execution_waves`):** Bolts dependentes ou com arquivos-alvo sobrepostos são agrupados em ondas distintas. O MVP executa um Bolt por vez; a onda representa uma agenda validada, não despacho paralelo habilitado.
- **Gate vinculado ao workflow:** usando `--workflow-id`, `--workflow-repo` e `--repo` apontando para a worktree aprovada, o gate aplica automaticamente os arquivos-alvo do Bolt e o commit-base na checagem de higiene, exigindo `--go-test-packages` e rejeitando cobertura manual, saídas simuladas e `--skip-hygiene`.

---

## Testes E2E Live (Perfis Autenticados)

```bash
# 1. Suíte Go completa com detector de race e cobertura mínima de 85% em internal/
make test

# 2. E2E live por perfil, utilizando as sessões de plano já autenticadas nos CLIs
make e2e-live PROFILE=runtime-hooks
make e2e-live PROFILE=agent-workflow
```

- Compila e utiliza somente `./bin/mya` da worktree atual, criando fixtures temporárias e apagando-as ao final.
- **Codex:** copia apenas `auth.json` para um `CODEX_HOME` temporário (origem configurável via `MYA_E2E_CODEX_SOURCE_HOME`).
- **AGY:** utiliza `HOME`/`XDG` temporários mantendo a sessão de plano do keyring do sistema operacional.
- Variáveis de API key herdadas são removidas do processo live para impedir troca silenciosa para cobrança por API; configurações e binários globais não são alterados.
- **`runtime-hooks`**: valida injeção de contexto (`SessionStart`) e bloqueios de hooks (`PreToolUse`).
- **`agent-workflow`**: conduz os CLIs por Initialization e Inception até a aprovação humana pendente, exigindo delegação real a subagente.
- O workflow de CI [CLI Version and Install Smoke](../.github/workflows/cli-install-smoke.yml) valida versões e `mya install --dry-run` em diretórios temporários sem autenticar sessões nem chamar modelos; ele não substitui `make e2e-live`.
- Detalhes de propósito, limites e fontes oficiais estão em [docs/testing/live-cli-plan-usage.md](testing/live-cli-plan-usage.md).

---

## Superfície de Acoplamento do Plugin (AGY e Codex)

O `mya` mantém uma superfície de acoplamento mínima e auditável:

- `hooks.json` / `adapters/codex/hooks.json` — dispara `mya guard` (`PreToolUse`) e `mya context` (`SessionStart`) em modo **fail-closed**.
- `rules/AGENTS.md` — fluxo cognitivo enxuto (~1.5 KB).
- `agents/` — 6 papéis especialistas (`researcher`, `software-architect`, `planner`, `implementer`, `quality-engineer`, `reviewer`). No Codex, o instalador projeta as definições para `.toml` a partir do Markdown canônico.
- `skills/` — 4 fluxos universais (`orchestrate-development`, `specify-change`, `implement-change`, `review-change`).
