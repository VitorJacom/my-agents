# Workflow, integração e execução

`mya workflow` persiste estado, artefatos e eventos em `.mya/workflows/`, permitindo retomar o processo. O fluxo reúne cinco fases e nove stages:

```mermaid
flowchart TD
  A["Initialization: initialize"] --> B{"Ideation: ideate (opcional)"}
  B --> C["Inception: specify"]
  C --> D["Construction: approve_bolt_plan"]
  D --> E["prepare_sandbox"]
  E --> F["implement"]
  F --> G["verify"]
  G --> H["review"]
  H -->|mais Bolts| D
  H --> I["Operation: operation_summary"]
  I --> J["complete"]
```

## Escopo, gates e integridade

| Escopo | Comportamento |
|---|---|
| `quick` | Exige exatamente um Bolt. |
| `feature` | Exige ao menos um Bolt, sem limite de quantidade definido pelo engine. |
| `deep` | Exige ao menos um Bolt e ativa Ideation automaticamente. |

Sem `--two-decisions`, qualquer escopo pode solicitar Ideation. Gates humanos cobrem direção da Ideation (se usada), especificação, plano de Bolts, resultado revisado de cada Bolt e resultado da operação. A revisão retorna ao stage correspondente; rejeição é terminal. `workflow approve` aceita `--yes`, `--revise`, `--reject`, prompt interativo ou objeto JSON. Na aprovação ergonômica de `quick`, aprovar Inception também aprova o plano; a entrada JSON não usa esse atalho.

Para optar por duas decisões, inicie `mya workflow start --scope quick --two-decisions --intent "resultado desejado"` (ou `--scope feature` para múltiplos Bolts sem Ideation). O modo persiste na retomada e exclui Ideation. Sem a flag, inclusive em estados antigos, seguem os gates habituais.

Também é possível definir padrões globais por runtime em `~/.config/mya/config.json` (respeitando `XDG_CONFIG_HOME`) com `runtime_defaults.<runtime>.two_decisions` (por exemplo, `codex: { "two_decisions": true }`). A seleção usa `--runtime`, depois `MYA_RUNTIME` e, por fim, heurística de ambiente do Codex (`CODEX_THREAD_ID`, `CODEX_CI`, `CODEX_SANDBOX`); flags explícitas `--two-decisions=true|false` sempre prevalecem, e `deep` ou `--ideation` ignoram o padrão global silenciosamente.

1. Em Inception, aprove a especificação e o plano completo do Bolt em uma decisão explícita, inclusive por JSON. A aprovação libera a preparação do sandbox.
2. Antes de QA, registre a implementação no sandbox do Bolt com `git add -- <alvos>` e `git commit -m "mensagem" -- <alvos>`. Liste explicitamente os arquivos alterados entre os alvos aprovados em ambos os comandos.
3. Após QA, gate de integração e revisão, registre o `operation_summary` do sandbox do Bolt. A aprovação final em Operation exige o snapshot verificado e a worktree limpa. O engine revalida plano, diff, evidências e resumo.

Se o resumo mudar após o pedido de aprovação, `--yes` falha e o usuário ainda pode escolher `--revise` ou `--reject`. Uma revisão do resultado devolve o Bolt à implementação. Alterações de plano ou alvos exigem nova aprovação do plano. Repita as verificações e solicite nova aprovação do resultado atualizado.

Artefatos são verificados por fingerprints SHA-256. Os fingerprints de especificação/gate e Bolt derivam de entradas normalizadas serializadas em JSON; o fingerprint de implementação representa snapshot Git, diff binário e arquivos-alvo/não rastreados, incluindo conteúdo ou link simbólico. Mudança de snapshot invalida evidência stale. `approval_mode` padrão é `terminal`; o guard bloqueia aprovação iniciada por agente. Com `chat`, libera comando de aprovação isolado após confirmação explícita do usuário.

`workflow cancel` cancela qualquer estado não terminal, limpa aprovação pendente e preserva worktrees e eventos; `canceled` é terminal. `workflow amend-targets` aplica-se à Construction em implement/verify/review: adiciona alvos seguros, limpa o fingerprint de implementação do Bolt e pede nova aprovação do plano.

## Por que criar múltiplos workflows no mesmo repositório?

Workflows distintos permitem que Dev A e Dev B trabalhem em objetivos independentes no mesmo clone, cada um com ID, estado e worktree próprios.

```mermaid
flowchart LR
  subgraph Repo[Mesmo repositório]
    A[Dev A · Terminal 1] --> WA[Workflow A]
    B[Dev B · Terminal 2] --> WB[Workflow B]
    WA --> WTA[(Worktree A · alvos A)]
    WB --> WTB[(Worktree B · alvos B)]
    WA -. OverlappingWorkflowTargets advisory .-> WB
    WTA --> OR[Ownership routing]
    WTB --> OR
    OR --> Guard[Guard confere workflow, Bolt, etapa, cwd e alvo]
  end
```

O roteamento de ownership em `internal/workflow/write_policy.go` atribui escritas aos artefatos ou alvos da worktree proprietária, validando workflow, Bolt, etapa, caminho e diretório corrente. `StatusCanceled` é terminal e deixa de reservar escrita ou sandbox. `OverlappingWorkflowTargets` detecta alvos iguais ou pai/filho e acrescenta um advisory não bloqueante às diretivas.

## Paralelismo dentro de um workflow

`BuildExecutionWaves` cria ondas em ordem topológica estável: só Bolts com dependências prontas entram, e alvos iguais ou pai/filho ficam em ondas separadas. O limite padrão é de dois Bolts por wave. Por exemplo, B1 altera `internal/parser/`, B2 altera `docs/` e B3 depende de ambos: B1 e B2 podem rodar em paralelo; B3 aguarda.

Cada worker recebe contrato, sandbox e `(workflow_id, bolt_id, cwd, target)` próprios, com isolamento de escrita. Durante `implement`, `verify` e `review`, comandos dentro de um sandbox aprovado da wave ativa continuam permitidos mesmo após o reporte de implementação daquele Bolt enquanto irmãos finalizam. No Unix, gravações de estado usam `flock` exclusivo. Sequência obsoleta retorna `ErrConcurrentUpdate`; `Report` recarrega e tenta novamente até cinco vezes, com atrasos crescentes a partir de 10 ms.

## Ownership de sessão e DX de relatório

Workflows podem vincular um proprietário de sessão (`owner_session` / `MYA_SESSION_ID`):

- `mya workflow start --owner <id>` registra `owner_session`.
- Quando `owner_session` está definido, mutações via `report`, `cancel` e `amend-targets` retornam `ErrOwnerMismatch` se a sessão chamadora divergir (evitando que um terminal encerre o workflow de outro). Chamadas humanas de terminal sem sessão divergente continuam permitidas.

`mya workflow report --help` e erros de validação de entrada/outcome exibem os valores aceitos (`complete`, `needs-revision`, `failed`) e um exemplo mínimo de JSON.

## Integração serial, sincronização e conflitos

`mya sandbox create|list|clean|sync|integrate` gerencia worktrees. `IntegrateSerial` integra branches uma a uma numa worktree de integração, conferindo limpeza e ancestralidade da base.

```sh
mya sandbox create bolt-parser --repo . --base main
mya sandbox create bolt-docs --repo . --base main
mya sandbox list --repo .
mya sandbox sync --repo . --base main bolt-docs
mya sandbox integrate --repo . --base main --target int-release bolt-parser bolt-docs
mya sandbox clean --repo . bolt-parser
```

`--base main` define a base da integração. `--target int-release` seleciona a branch `sandbox/int-release` na worktree de integração. Para novas integrações, use um nome como `integration`. Em projetos com `sandbox/main` ou `sandbox/master` legados, confira a branch efetivamente revisada.

### Aprovação e fast-forward

1. Em Operation, registre no `operation_summary` de cada workflow a branch e o SHA completo do sandbox revisado (Bolt em `--two-decisions` ou integração), o diff e as evidências. Apresente esse resultado para aprovação humana com `main` ainda na base.
2. Se o guard bloquear `git merge --ff-only sandbox/int-release`, consulte os IDs e as etapas indicados. Para cada aprovação pendente, apresente o gate ao usuário. Para os demais workflows, siga `mya workflow next <workflow-id>`.
3. Confirme com `mya workflow list` que todos os workflows terminaram. Obtenha autorização explícita para o merge da branch local com o SHA aprovado.
4. No checkout de destino, confira a branch atual e preserve as edições locais identificadas por `git status --short`. Compare `git rev-parse <sandbox>` com o SHA aprovado e confirme que `git merge-base --is-ancestor HEAD <SHA-aprovado>` retorna zero. Se houver divergência, pause. Com as verificações concluídas, use `git merge --ff-only <SHA-aprovado>`.

`mya sandbox sync [--repo <dir>] [--base <ref>] [--keep-conflict] [--json] <sandbox>` faz merge de `--base` (padrão `main`) dentro de `sandbox/<name>` sem alterar `main`. Em caso de conflito, retorna `ErrSyncConflict` com `ConflictFiles`, `BaseCommit` e `SandboxCommitBefore`; por padrão aborta o merge para manter o sandbox limpo. Com `--keep-conflict`, preserva os marcadores de conflito apenas dentro do sandbox para resolução explícita. `RollbackSync` aborta merge em andamento e restaura `SandboxCommitBefore`, recusando worktrees sujas fora de um merge ativo.

`IntegrateSerial` rejeita nomes reservados (`main`, `master`) em `--target` com `ErrReservedTargetName` (pois `--target` cria `sandbox/<name>`). `ErrIntegrationStaleBase` ocorre quando uma worktree de integração reutilizada não contém o commit-base atual; `ErrIntegrationDirty` diagnostica `.mya/` ou `.mya.json` residuais. Um conflito retorna `ErrIntegrationConflict` com `ConflictFiles` ordenados; o merge corrente é abortado e merges anteriores e worktrees de origem ficam intactos. `RollbackIntegration` aborta merge em curso e reseta a worktree de integração ao commit informado, recusando worktrees sujas fora de um merge ativo e sem alterar checkout principal nem sandboxes de origem.

### Worktree Hygiene

Antes de remover uma worktree antiga em `.worktrees/`, confira `mya workflow list` e `git worktree list` para identificar sandboxes ainda associados a workflows ativos. Remova somente worktrees comprovadamente obsoletas, usando `mya sandbox clean <sandbox>` ou `git worktree remove <caminho>`; depois, `git worktree prune` limpa referências já ausentes. Nunca remova nem altere a worktree principal (`main`), sandboxes de workflows ativos ou `.mya.json`.


## Instalação, gate, E2E e superfície do plugin

A partir de clone: `git clone https://github.com/VitorJacom/my-agents.git`, `cd my-agents`, `make build`; opcionalmente copie `bin/mya` para `~/.local/bin/mya` e execute `mya install --runtime agy` ou `mya install --runtime codex`. Veja [skills e agentes](skills-and-agents.md) e [guardrails e auditoria](guardrails-and-audit.md).

Para Go, `contract-integration-gate --go-test-packages './...' --go-cover-packages './internal/...' --min-coverage 85` executa testes com race e calcula cobertura agregada de perfil temporário. Para outras stacks, `--test-cmd '<cmd>'` executa o comando real com higiene e `coverage: null`. O gate integrado ao workflow usa sandbox e contrato aprovados.

`make e2e-live PROFILE=runtime-hooks` e `make e2e-live PROFILE=agent-workflow` usam sessões autenticadas locais e produzem evidências distintas. O smoke de instalação no CI não autentica sessões nem chama modelos; consulte [uso dos perfis live](testing/live-cli-plan-usage.md).

A superfície do plugin inclui hooks AGY/Codex para `mya guard` (`PreToolUse`) e `mya context` (`SessionStart`), `rules/AGENTS.md`, seis agentes e quatro skills. Os assets estão incorporados em `assets.go`.

## Comandos do ciclo

Os exemplos usam `mya workflow`; `--repo` aponta à raiz do repositório. `start` devolve o ID usado nas ações seguintes. `report` lê um objeto `StageResult` JSON pela entrada padrão.

```sh
mya workflow start --repo . --scope feature --intent "Adicionar exportação CSV"
mya workflow status --repo . <workflow-id>
mya workflow next --repo . <workflow-id>
cat result.json | mya workflow report --repo . <workflow-id>
mya workflow approve --repo . --yes <workflow-id>
mya workflow approve --repo . --revise --comment "Explicitar tratamento de erro" <workflow-id>
mya workflow approve --repo . --reject --comment "Escopo não aprovado" <workflow-id>
mya workflow cancel --repo . --comment "Trabalho interrompido" <workflow-id>
mya workflow amend-targets --repo . --bolt <bolt-id> --add internal/export.go <workflow-id>
```
