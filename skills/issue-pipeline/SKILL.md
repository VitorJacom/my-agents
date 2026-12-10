---
name: issue-pipeline
description: >-
  Orquestra o ciclo completo e determinístico de desenvolvimento de uma ou múltiplas Issues do GitHub:
  Modo Unitário e Modo Maestro Multi-Issue (Pre-flight, Execution Waves, Merge Queue e Auto-Reconciliação).
---

# Issue Pipeline Orchestrator (`/run-issue`)

Esta Skill gerencia a execução da máquina de estados do pipeline determinístico multiagente para implementar requisitos e Issues do GitHub com garantia estrita de integridade, TDD e arquitetura limpa.

Suporta operação em dois modos de trabalho:
1. **Modo Unitário**: Processamento focado e atômico de 1 única Issue com branch de feature direta para a branch principal.
2. **Modo Maestro**: Orquestração multi-issue concorrente com particionamento em ondas de execução (Execution Waves), branch intermediária de integração, isolamento em Git worktrees, Merge Queue sequencial e Auto-Reconciliação.

---

## 🚀 Como Invocar

### 1. Modo Unitário (1 Issue)
O usuário dispara o comando informando o número ou URL de uma única Issue:
```text
/run-issue #12
# ou
/run-issue 12
# ou
/run-issue https://github.com/org/repo/issues/12
```

### 2. Modo Maestro (Multi-Issue & Épicos)
O usuário dispara a esteira informando múltiplas issues ou a flag de épico:
```text
# Multi-issue explícito com múltiplos identificadores:
/run-issue #12 #13 #14
# ou múltiplos números:
/run-issue 12 13 14

# Modo Maestro via Épico:
/run-issue --epic #10
# ou
/run-issue --epic 10
```

---

## 🔄 Visão Geral dos Estados (Modo Unitário e Modo Maestro)

```mermaid
flowchart TD %% Orquestrador: Modo Unitário e Modo Maestro com Merge Queue e Ondas (Waves)
    Start["[Entrada: /run-issue]"] --> CheckMode{"Modo de Execução?"}
    
    %% Modo Unitário
    CheckMode -- "Modo Unitário (1 Issue)" --> E1["1. PLANNING<br/>(planner: implementation_plan.md & task.md)"]
    E1 --> CheckContract{"Interface Visual?<br/>(UI_UX_REQUIRED: true) e<br/>sem Contrato Prévio?"}
    CheckContract -- "Sim" --> E1Fallback["1.1 Fallback UI/UX<br/>(uiux-designer: Modo 1 Mockup-as-Code)"]
    CheckContract -- "Não" --> E2["2. CONCURRENT FORK<br/>(qa-engineer & coder paralelos sob Interface Contract)"]
    E1Fallback --> E2
    E2 --> E3["3. CONTRACT INTEGRATION GATE (JOIN POINT)<br/>(Validação da suíte & Loop de Reconciliação <= 2 iterações)"]
    E3 --> CheckJoin{"Suíte GREEN &<br/>Cobertura >= 85%?"}
    CheckJoin -- "Sim" --> CheckVisualGate{"Interface Visual?<br/>(UI_UX_REQUIRED)"}
    CheckJoin -- "Falha após 2 iterações" --> EFailJoin["[ FAILED_CONTRACT_INTEGRATION ]"]
    CheckVisualGate -- "true" --> E35["3.5. UI/UX VISUAL AUDIT GATE<br/>(uiux-designer: Modo 2 Inspeção Headless)"]
    CheckVisualGate -- "false (Bypass)" --> E4["4. GATEKEEPING & HANDOFF<br/>(gatekeeper: Golden Rule, walkthrough & PR)"]
    E35 --> VisualVerdict{"Veredito Visual?"}
    VisualVerdict -- "VISUAL_AUDIT: REJECTED" --> E3Reconcile["Reconciliação Visual (coder)"]
    E3Reconcile --> E35
    VisualVerdict -- "VISUAL_AUDIT: APPROVED" --> E4
    E4 --> EndUnit["[ Pull Request Criado & Handoff ]"]

    %% Modo Maestro
    CheckMode -- "Modo Maestro (Multi-Issue / --epic)" --> MPre["M1. Pre-flight & Wave Partitioning<br/>(Análise de Target Files & Precedências)"]
    MPre --> MBranch["M2. Criação da Branch Intermediária<br/>(integration/batch-* ou epic/*)"]
    MBranch --> MWave["M3. Despacho Concorrente da Onda (Wave)<br/>(invoke_subagent 'self' em worktrees isoladas)"]
    MWave --> MMQ["M4. Merge Queue Sequencial<br/>(worktree-manager.sh rebase-sync --base)"]
    MMQ --> MCheckSync{"Rebase & Suíte Acumulada GREEN?"}
    MCheckSync -- "Sim" --> MAutoMerge["M5. Auto-Merge na Branch Intermediária<br/>& Cleanup da Worktree"]
    MCheckSync -- "Não (RED / Conflito)" --> MReconcile["M6. Auto-Reconciliação<br/>(Até 2 tentativas com coder em worktree)"]
    MReconcile --> MReconcileVerdict{"Sucesso na Reconciliação?"}
    MReconcileVerdict -- "GREEN" --> MAutoMerge
    MReconcileVerdict -- "Esgotou 2 tentativas" --> MFailSafe["M7. Fail-Safe: Marca FAILED_RECONCILIATION<br/>(Preserva branch intermediária e avança fila)"]
    MAutoMerge --> MMoreWaves{"Mais Ondas / Issues?"}
    MFailSafe --> MMoreWaves
    MMoreWaves -- "Sim" --> MWave
    MMoreWaves -- "Não" --> MPR["M8. Gatekeeper Final & PR Consolidado<br/>(PR consolidado para main)"]
    MPR --> EndMaestro["[ Pull Request Consolidado Criado ]"]
```

> [!IMPORTANT]
> **Execução Concorrente e Isolada:**
> Cada estado do pipeline DEVE invocar o subagente correspondente usando `invoke_subagent`. O orquestrador nunca executa o código ou os testes diretamente; ele delega, aguarda a mensagem com o resultado e audita a transição.

---

## 🏛️ Fluxo 1: Modo Unitário (1 Issue)

O agente orquestrador guia a execução estado por estado, chamando os subagentes dedicados via `invoke_subagent` e validando os critérios de transição:

### 📍 ESTADO 1: PLANNING
1. Identifique o número da Issue e seu contexto.
2. Atualize o status da Issue no GitHub Projects v2 para 'In Progress' via script utilitário desacoplado (com auto-inclusão idempotente e normalização de taxonomia canônica):
   ```bash
   ./scripts/pipeline/project-status-sync.sh "<numero_ou_url>" "In Progress"
   ```
3. Invoque o subagente `planner`:
   - Envie a tarefa para ler a Issue e inspecionar a arquitetura existente.
   - Solicite a classificação explícita de impacto visual (`UI_UX_REQUIRED: true` ou `UI_UX_REQUIRED: false`).
   - Solicite a definição mandatória da seção `## Interface Contract` padronizada (Signatures, Types & Interfaces, Inputs, Outputs, Errors) com tipagens explícitas.
   - Solicite a geração de `implementation_plan.md` e `task.md`.
4. **Validação dos Portões de Planejamento (Atomicity & Interface Contract Gate)**:
   - **Atomicity Gate**: O plano possui mais de 3 passos ou atinge domínios desconexos?
   - **Interface Contract Gate**: O plano carece da seção `## Interface Contract`, possui interfaces técnicas ambíguas, ausentes ou campos com placeholders ("TODO", "TBD", etc.)? Execute a validação determinística:
     ```bash
     ./scripts/pipeline/validate-interface-contract.sh implementation_plan.md
     ```
   - **Se REJEITADO por violação de atomicidade ou falha no Interface Contract**: Pare a execução imediatamente. Informe ao usuário o erro reportado e interrompa o planejamento.
   - **Se APROVADO**: Avance para a resolução de contrato visual.
5. **Resolução de Contrato Visual e Living Spec UI/UX**:
   - Se `UI_UX_REQUIRED: true`:
     - **Carregamento de Living Spec Pré-existente**: Verifique se já existe a especificação viva em `docs/mockups/<slug>.md`. Caso exista, instrua o subagente a carregar a living spec em `docs/mockups/<slug>.md` e seu asset de mockup em `docs/assets/mockups/<slug>.png`, integrando os Design Tokens e o Spatial Blueprint aprovados diretamente no `implementation_plan.md`.
     - **Fallback Condicional de Concepção UI/UX (Modo 1)**: Se a Issue ainda **não possuir** um `## Visual & UI/UX Contract` consolidado e a living spec em `docs/mockups/<slug>.md` não existir:
       - Invoque o subagente `uiux-designer` em **Modo 1 (Concepção & Mockup-as-Code)**.
       - O designer gera o Spatial Blueprint (Wireframe ASCII), Design Tokens e protótipo efêmero com captura `.mockup-preview.png`, persistindo a especificação em `docs/mockups/<slug>.md` e o asset em `docs/assets/mockups/<slug>.png`.
       - Injeta a seção `## Visual & UI/UX Contract` no `implementation_plan.md`.
   - Se `UI_UX_REQUIRED: false` ou se o contrato visual já estiver presente: avance diretamente para o **ESTADO 2**.

---

### 📍 ESTADO 2: CONCURRENT FORK (QA & CODER SOB INTERFACE CONTRACT)
Com a seção `## Interface Contract` congelada e validada no ESTADO 1, o orquestrador desacopla a criação dos testes e a codificação de produção, eliminando a dependência sequencial direta entre QA e Coder (ADR-0005):

1. Crie uma branch de trabalho dedicada seguindo o padrão de branches:
   ```bash
   git checkout -b feature/issue-<numero>-<slug>
   ```
2. Dispare em paralelo (fork concorrente via `invoke_subagent`) os subagentes `qa-engineer` e `coder`:
   - **`qa-engineer` (Engenharia de Testes TDD)**:
     - Lê o `implementation_plan.md` e a seção congelada `## Interface Contract`.
     - Inicia a escrita dos testes de critérios de aceite estritamente na subpasta de domínio de `tests/features/<categoria>/` (`pipeline/`, `governance/`, `ui-ux/`, `wiki/`, `statusline/`).
     - Estrutura os testes discriminando explicitamente cenários de **Happy Path** e cenários de **Edge Cases / Failure Modes** (cenários de borda e falha).
     - Executa o runner `./tests/run.sh` e comprova o estado inicial de falha (**RED**) ou validação estrita das interfaces por ausência do código de produção.
     - Respeita o confinamento: proibido tocar em `src/` e `tests/core/`.
   - **`coder` (Implementação Contract-Driven)**:
     - Lê o `implementation_plan.md`, a seção congelada `## Interface Contract` e, para tarefas visuais, consome os Design Tokens e o Spatial Blueprint da seção `## Visual & UI/UX Contract`.
     - Inicia imediatamente a implementação em `src/` orientado exclusivamente pelo contrato técnico congelado, **sem aguardar passivamente a criação prévia dos testes pelo QA**.
     - Garante que assinaturas, tipagens, parâmetros, retornos e tratamento de erros reflitam com fidelidade o contrato congelado.
     - Respeita o confinamento e a Trava Anti-Fraude: proibido tocar em arquivos de `tests/`.
3. **Ponto de Junção (Fork Join)**:
   - O orquestrador aguarda a conclusão das entregas de ambos os subagentes e transita para o **ESTADO 3**.

---

### 📍 ESTADO 3: CONTRACT INTEGRATION GATE (JOIN POINT) & RECONCILIATION LOOP
No ponto de integração (Join Point), o orquestrador unifica os testes construídos em `tests/features/` e a implementação em `src/`, executando a suíte para validar a convergência sob o contrato:

1. **Execução do Portão de Integração**:
   - O orquestrador executa o utilitário determinístico do Join Point com comando explícito e timeout rígido:
     ```bash
     ./scripts/pipeline/contract-integration-gate.sh --iteration 1 --test-cmd "./tests/run.sh"
     ```
     (o utilitário executa o runner `./tests/run.sh` com timeout anti-hang de 60s, valida a conformidade das interfaces, audita a cobertura mínima $\ge 85\%$ e checa o confinamento anti-fraude).
2. **Avaliação do Join Point**:
   - **Cenário A: Sucesso Imediato (GREEN & Cobertura >= 85%)**:
     - Se todos os testes passarem (**GREEN**) e a cobertura de código for $\ge 85\%$:
       - O script emite `[JOIN_POINT: APPROVED]`.
       - Se `UI_UX_REQUIRED: true`: avance para o **ESTADO 3.5**.
       - Se `UI_UX_REQUIRED: false`: faça bypass direto para o **ESTADO 4** (Zero Token Waste).
   - **Cenário B: Discrepâncias de Implementação & Loop de Reconciliação (<= 2 iterações)**:
     - Se houver testes quebrando ou se a cobertura for inferior a 85% (< 85%), o script sinaliza `[JOIN_POINT: RECONCILE_REQUIRED]` (Exit Code 1).
     - O orquestrador inicia o **Loop de Reconciliação** concedendo um teto de **até 2 iterações curtas de ajuste** (duas tentativas) para o subagente `coder`.
     - Em cada iteração de reconciliação:
       - O `coder` é invocado com as falhas reportadas pela suíte para ajustar a implementação em `src/`, mantendo aderência estrita ao `## Interface Contract` congelado.
       - A **Trava Anti-Fraude** permanece inviolável: o `coder` é proibido de editar ou afrouxar arquivos da pasta `tests/`.
       - O orquestrador reexecuta `./scripts/pipeline/contract-integration-gate.sh --iteration 2 --test-cmd "./tests/run.sh"`.
     - Se os testes passarem (**GREEN**) e a cobertura for $\ge 85\%$ dentro do teto de 2 iterações: o portão é aprovado e a esteira avança imediatamente (para ESTADO 3.5 se visual, ou ESTADO 4 se não).
     - **Fail-Safe em Esgotamento**: Se após as 2 iterações a suíte não ficar 100% verde ou a cobertura permanecer abaixo de 85% (< 85%), o script emite `[JOIN_POINT: FAILED_CONTRACT_INTEGRATION]` (Exit Code 2). Interrompa a esteira imediatamente com status de falha, apresentando o log de discrepâncias para auditoria humana.

---

### 📍 ESTADO 3.5: UI/UX VISUAL AUDIT GATE (Condicional)
> [!NOTE]
> Este portão condicional só é ativado quando `UI_UX_REQUIRED: true`. Demandas puramente lógicas ou backend realizam bypass automático direto para o ESTADO 4.

1. Invoque o subagente `uiux-designer` operando em **Modo 2 (Auditoria Visual Headless)**:
   - Instrua o subagente a capturar a tela renderizada da UI/componente implementado via navegador headless (`chromium --headless` ou canvas/headless), salvando a captura oficial em `docs/screenshots/<slug>-preview.png`.
   - O designer audita o resultado confrontando a imagem da implementação contra o mockup aprovado em `docs/assets/mockups/<slug>.png` e com o Spatial Blueprint e os Design Tokens acordados no `implementation_plan.md` (hierarquia tipográfica, contraste de luminância, affordance e espaçamentos).
   - Quando aprovado, o designer documenta a tela implementada em `docs/screenshots/<slug>.md` e atualiza o catálogo `docs/screenshots/README.md` (espelhado na GitHub Wiki como `Implemented-Screens-Catalog`).
2. **Avaliação do Veredito Visual**:
   - Se o parecer for `VISUAL_AUDIT: REJECTED`:
     - Retorne imediatamente ao **ESTADO 3 (Coder)** fornecendo o relatório detalhado de desvios visuais para correção no código em `src/`.
   - Se o parecer for `VISUAL_AUDIT: APPROVED`:
     - Armazene o parecer aprovado e a evidência visual (screenshot) para o relatório final.
     - Avance para o **ESTADO 4**.

---

### 📍 ESTADO 4: GATEKEEPING & HANDOFF
1. Invoque o subagente `gatekeeper`:
   - Envie os IDs de conversa de todos os subagentes que participaram da rodada (`planner`, `qa-engineer`, `coder` e, quando aplicável, `uiux-designer`).
   - Executar auditoria de integridade com `git diff --stat origin/main` (ou branch base).
   - Validar que nenhum teste fora da nova feature foi modificado ou relaxado (Golden Rule).
   - **Auditoria do Duplo Gate**: Comprovar conformidade estrutural contra o `PROJECT_CONTEXT.md` (zero alucinação de padrões).
   - **Auditoria de Cobertura e Casos**: Auditar que a cobertura de código é $\ge 85\%$ e que a suíte contempla separadamente cenários de Happy Path e Edge Cases / cenários de borda. Se a cobertura for inferior a 85% (< 85%), aborte e bloqueie a finalização.
   - **Auditoria Visual Mandatória**: Para issues com `UI_UX_REQUIRED: true`, exigir obrigatoriamente a auditoria visual aprovada com `VISUAL_AUDIT: APPROVED`, o registro atualizado no catálogo de telas implementadas (`docs/screenshots/README.md` ➔ `Implemented-Screens-Catalog`, com `docs/screenshots/<slug>.md` e `docs/screenshots/<slug>-preview.png`) e anexar a prova visual irrefutável (screenshot headless) no `walkthrough.md`.
   - **Auditoria Visual Comparativa (Living Mockup Side-by-Side)**: Para issues com `UI_UX_REQUIRED: true`, embutir obrigatoriamente a seção `## 👁️ Visual Comparison Audit` no `walkthrough.md` e corpo do PR contendo a tabela comparativa. É estritamente proibido o uso de caminhos relativos (`docs/assets/mockups/...`) no corpo do PR e walkthrough; deve-se utilizar URLs canônicas absolutas raw do GitHub (`https://raw.githubusercontent.com/<owner>/<repo>/<branch_or_commit>/<path>`) ou tags `<img src="https://raw.githubusercontent.com/..." width="560" />` para garantir renderização lado a lado responsiva:
     ```markdown
     ## 👁️ Visual Comparison Audit
     | Mockup Original Aprovado | Implementação Renderizada |
     | :---: | :---: |
     | <img src="https://raw.githubusercontent.com/<owner>/<repo>/<branch_or_commit>/docs/assets/mockups/<slug>.png" width="560" /> | <img src="https://raw.githubusercontent.com/<owner>/<repo>/<branch_or_commit>/<caminho_ou_screenshot>" width="560" /> |
     ```
   - **Provas Demonstrativas Universais**: Exigir provas demonstrativas no `walkthrough.md` para todos os domínios (screenshots para UI; saídas reais formatadas de terminal, logs estruturados ou CLI para backend/infra).
   - **Promoção Segura de Testes Core (Invariantes)**:
     - Executar `./scripts/pipeline/promote-core-test.sh --list-candidates` para identificar testes de aceitação candidatos à suíte core (com marcadores `@core` ou metadados de `CORE_RULE: true`).
     - Quando a issue indicar `CORE_RULE: true` ou quando houver testes candidatos identificados:
       - Consultar interativamente o desenvolvedor antes da promoção (`ask_question` ou interação direta), discriminando cada teste individualmente na pergunta antes de promover (ex.: *"Deseja promover o teste `tests/features/.../test_exemplo.sh` para `tests/core/`?"*).
       - Após confirmação do desenvolvedor, executar a promoção com validação automática:
         ```bash
         ./scripts/pipeline/promote-core-test.sh --promote <caminho_do_teste>
         ```
       - Se a validação da suíte core falhar, o script executa rollback automático, preservando o arquivo original em `tests/features/` sem quebrar a integridade do repositório.
   - Executar `./scripts/pipeline/sync-project-context.py .` para validar e manter o contexto arquitetural estável em `PROJECT_CONTEXT.md` (sem estado Git volátil, que é injetado dinamicamente pelo `session-start-context.sh`).
   - Executar `./scripts/pipeline/metrics-collector.py` para calcular o consumo de tokens da esteira.
   - Gerar o artefato consolidado `walkthrough.md`.
   - Comitar as alterações e abrir o Pull Request no GitHub (via MCP ou `gh pr create`) vinculando a Issue (`Fixes #<numero>`).
   - **Transição de Status no Project v2 ('In Review')**:
     Transite o status da Issue e/ou Pull Request para `'In Review'` no Kanban View 2 via `project-status-sync.sh`:
     ```bash
     ./scripts/pipeline/project-status-sync.sh "<pr_url_ou_numero_da_issue>" "In Review"
     ```
     *(Nota: Se configurado, o workflow de automação `.github/workflows/project-v2-automation.yml` também realiza essa transição reativamente no GitHub Actions).*
2. **Conclusão & Handoff**:
   - Apresente ao usuário o link do Pull Request aberto, a tabela de telemetria de consumo/cota e a documentação gerada em `walkthrough.md`.
   - Após a aprovação e o merge do Pull Request (ou fechamento da issue), o status transita para `'Done'`, acionado automaticamente pelo CI ou pelo comando operacional:
     ```bash
     ./scripts/pipeline/project-status-sync.sh "<numero_ou_url>" "Done"
     ```
   - Em auditorias periódicas, execute a reconciliação com `./scripts/pipeline/reconcile-github-governance.sh --include-closed` para consolidar todas as issues concluídas.

---

## 🚀 Fluxo 2: Modo Maestro (Multi-Issue Orchestration)

> [!IMPORTANT]
> **Governança Multiagente e Segregação de Planos (Manifesto AIDD - Seção 7.4)**:
> No Modo Maestro, a sessão principal atua estritamente como **Control Plane**. É expressamente proibido ao Maestro executar ciclos TDD, codificar na raiz ou editar arquivos na raiz. Todo o trabalho de código deve ser delegado a subagentes workers via `invoke_subagent` com isolamento estrito.

O **Modo Maestro** coordena o ciclo de vida completo de batches de issues ou épicos inteiros, eliminando gargalos de concorrência e garantindo integridade estrita por isolamento físico de workspaces.

### ⚙️ Backends de Execução & Política Explícita de `Workspace`
O Modo Maestro suporta dois backends determinísticos (`MaestroExecutionBackend: "run_workflow" | "worktree_manager_fallback"`):
- **Backend Primário (`run_workflow`)**: Orquestração em Python utilizando `parallel(*wave_worker_tasks)` (teto `len(wave_worker_tasks) <= 3`) para Execution Waves concorrentes e `pipeline(rebase_sync, run_accumulated_suite, ff_merge, cleanup_worktree)` para a Merge Queue estritamente sequencial.
- **Fallback Determinístico (`worktree_manager_fallback` / `WORKFLOW_RUNTIME_UNAVAILABLE`)**: Caso `run_workflow` ou os modos isolados de `Workspace` (`"share"` / `"branch"`) não estejam disponíveis no runtime do CLI, o Maestro aciona automaticamente o fallback determinístico via `./scripts/pipeline/worktree-manager.sh <create|rebase-sync|remove> <issue_id> [--base <branch>]`, preservando 100% de compatibilidade operacional.

**Política de `Workspace` no `invoke_subagent` (`invoke_subagent(agent=<role>, workspace="inherit" | "share" | "branch")`)**:
| Modo (`WorkspaceMode`) | Comportamento | Uso Recomendado no Modo Maestro |
| :--- | :--- | :--- |
| **`"inherit"`** *(padrão)* | Compartilha o workspace do pai | Leitura, pesquisa e auditoria sem mutação concorrente (`research`, `planner`, inspeção de `gatekeeper`). |
| **`"share"`** | Workspace isolado compartilhando o storage Git do pai | Workers de escrita e build concorrente leve em Execution Waves (análogo nativo a Git worktree). |
| **`"branch"`** | Workspace isolado clonado/ramificado do pai | Isolamento total de branch/repositório para mutações pesadas, experimentos de alto risco ou reconciliações sensíveis. |

### 📍 M1. Pre-flight & Wave Partitioning
Antes de qualquer despacho de código, o Maestro realiza a etapa de **Pre-flight** de `Target Files` e análise de precedências (`depends_on`), construindo a configuração de onda (`WaveConfig: { max_concurrency: 3, disjoint_target_files: true, backend }`):
1. **Mapeamento de Blast Radius**: Para cada issue do lote, inspeciona o escopo pretendido e extrai a lista de `Target Files`.
2. **Partição em Ondas (Execution Waves)**:
   - **Regra de Capacidade Máxima**: Cada onda possui teto de no máximo 3 workers simultâneos (concurrency cap <= 3 workers por onda; ondas com mais de 3 workers são rejeitadas antes do despacho com `CONCURRENCY_CAP_EXCEEDED`).
   - **Regra de Arquivos Disjuntos**: É obrigatório que haja arquivos disjuntos (`Target Files` com interseção nula / sem sobreposição) entre todas as issues de uma mesma onda.
   - Se `TargetFiles(Issue_A) ∩ TargetFiles(Issue_B) != ∅`, a Issue B é obrigatoriamente alocada em uma onda subsequente (`Wave(B) > Wave(A)`).

### 📍 M2. Criação da Branch Intermediária
O Maestro cria e valida a branch intermediária de integração como base de todo o ciclo:
- Para batches de issues explícitas: `integration/batch-<timestamp_ou_hash>` (ex.: `integration/batch-20261106`).
- Para épicos: `epic/issue-<id>-<slug>` (ex.: `epic/issue-10-auth-system`).

### 📍 M3. Despacho Concorrente de Workers Isolados (`run_workflow` `parallel()` & Fallback Worktrees)
Para cada onda ativa (`len(wave_worker_tasks) <= 3`):
1. **Via Backend Primário (`run_workflow` + `parallel()`)**:
   - O Maestro atualiza o status de cada issue da onda para `'In Progress'` via `./scripts/pipeline/project-status-sync.sh "<id>" "In Progress"`.
   - Despacha os workers da onda em paralelo via `run_workflow` executando `parallel(*wave_worker_tasks)` (onde cada task invoca `invoke_subagent 'self'` com `workspace="share"` para escrita/build concorrente isolado compartilhando storage Git, ou `workspace="branch"` quando exigido isolamento total clonado/ramificado).
2. **Via Fallback Determinístico (`WORKFLOW_RUNTIME_UNAVAILABLE` -> `worktree-manager.sh`)**:
   - Caso o runtime não suporte `run_workflow` ou modos isolados de `Workspace`, o Maestro cria uma worktree estéril com lock exclusivo derivando da branch intermediária:
     ```bash
     ./scripts/pipeline/worktree-manager.sh create <id> --base <branch_intermediaria>
     ```
   - E despacha workers isolados realizando delegação via `invoke_subagent 'self'` mandatória (cada issue da onda ativa deve ser despachada para um subagente worker desacoplado).
3. Cada worker opera com contexto limpo em isolamento estrito (workspace isolado ou worktree estéril `.worktrees/issue-<id>`), executando seu planejamento, testes (RED), codificação (GREEN) e auditoria local sem interferir na raiz ou em workers simultâneos.

### 📍 M4 & M5. Merge Queue Sequencial (`pipeline()`) & Validação da Suíte Acumulada
À medida que os workers concluem suas tarefas, o Maestro gerencia a **Merge Queue** de forma estritamente sequencial via `run_workflow` com `pipeline(rebase_sync, run_accumulated_suite, ff_merge, cleanup_worktree)` (ou executando os mesmos 4 estágios determinísticos no fallback via `worktree-manager.sh`):
1. **`rebase_sync` (Rebase e Sincronização)**:
   ```bash
   ./scripts/pipeline/worktree-manager.sh rebase-sync <id> --base <branch_intermediaria>
   ```
2. **`run_accumulated_suite` (Validação da Suíte Acumulada)**:
   - Dentro da worktree sincronizada, o Maestro executa toda a suíte de testes acumulada (`tests/core/` + `tests/features/`).
   - Todos os testes legados somados aos testes introduzidos pelas issues anteriores já mescladas devem passar (**GREEN**).
3. **`ff_merge` & `cleanup_worktree` (Auto-Merge na Branch Intermediária e Limpeza)**:
   - Com o teste acumulado verde, o Maestro executa o auto-merge na branch intermediária (`git checkout <branch_intermediaria> && git merge --ff-only feature/issue-<id>`).
   - Realiza a limpeza da worktree de forma idempotente via `./scripts/pipeline/worktree-manager.sh remove <id>`.

### 📍 M6 & M7. Protocolo de Auto-Reconciliação e Travas Anti-Fraude
Se o comando de sincronização reportar conflito de rebase (Exit Code 4) ou se a suíte acumulada quebrar (RED):
1. **Loop de Auto-Reconciliação**:
   - O Maestro inicia a Auto-Reconciliação na worktree isolada `.worktrees/issue-<id>`.
   - Invoca o subagente `coder` concedendo um limite de **até 2 tentativas** (duas tentativas) para resolver os conflitos semânticos e fazer a suíte acumulada passar.
2. **Trava Anti-Fraude Inviolável**:
   - O subagente `coder` é proibido de alterar `tests/core/` e testes já integrados em `tests/features/` (testes pré-existentes na base branch intermediária).
   - O script `worktree-manager.sh rebase-sync` verifica a integridade desses arquivos e barra tentativas de fraude com Exit Code 3.
3. **Fail-Safe em Esgotamento**:
   - Se as 2 tentativas se esgotarem sem sucesso (ou em caso de fraude), a issue é marcada imediatamente com o status `FAILED_RECONCILIATION`.
   - O mecanismo de fail-safe isola a falha sem quebrar a branch intermediária, mantém a worktree correspondente intacta para auditoria humana e permite que a Merge Queue continue processando as demais issues da fila normalmente.

### 📍 M8. Gatekeeper Final & PR Consolidado
Ao finalizar todas as ondas de execução:
1. O Maestro aciona o subagente `gatekeeper` com `--base origin/main` na branch intermediária:
   - Valida a suíte global completa (`tests/core/` + `tests/features/`).
   - Audita a ausência de alterações em `tests/core/`.
   - Sincroniza o contexto estável via `./scripts/pipeline/sync-project-context.py .`.
   - Coleta métricas consolidadas de tokens de todos os subagentes envolvidos.
2. Abre um **Pull Request consolidado** (PR consolidado / PR único) da branch intermediária diretamente para a branch `main`:
   ```bash
   gh pr create --base main --head <branch_intermediaria> \
     --title "feat(epic): batch integration of issues #A, #B, #C" \
     --body-file walkthrough.md
   ```
3. **Transição de Status e Reconciliação Contínua**:
   - Atualiza o status de cada issue do lote para `'In Review'` no Kanban View 2 via `./scripts/pipeline/project-status-sync.sh "<id>" "In Review"` (ou deixa o workflow de CI sincronizar reativamente).
   - Após o merge do PR consolidado na branch `main`, execute a reconciliação final de encerramento para transitar todas as issues para `'Done'`:
     ```bash
     ./scripts/pipeline/reconcile-github-governance.sh --include-closed
     ```

---

## 📊 Governança de Status no GitHub Projects v2 (Kanban View 2)

O ecossistema AIDD mantém a rastreabilidade contínua do ciclo de desenvolvimento no GitHub Projects v2 fundamentando-se em 4 estados canônicos de Kanban:
- **`Planned`**: Issue criada, decomposta ou refinada, aguardando início de execução.
- **`In Progress`**: Desenvolvimento ativo em andamento (planejamento, testes TDD e implementação por workers em worktrees isoladas).
- **`In Review`**: Pull Request aberto e pronto para inspeção, acionando o portão de gatekeeping.
- **`Done`**: Issue fechada e Pull Request integrado com sucesso.

### 🛠️ Utilitários de Sincronização e Reconciliação
1. **Transição Pontual e Resiliente (`scripts/pipeline/project-status-sync.sh`)**:
   - Acionado a cada transição de estado no pipeline local.
   - Auto-inclui o item no Project v2 se ainda não existir (`gh project item-add`) antes da mutação de status.
   - Aplica degradação graciosa não-bloqueante se o token não possuir privilégios de projeto.
2. **Reconciliação Idempotente de Backlog (`scripts/pipeline/reconcile-github-governance.sh`)**:
   - Inicializa issues abertas sem status como `'Planned'`, eliminando cartões órfãos em *"No Status"*.
   - Transita issues fechadas para `'Done'` via `--include-closed`.
   - Suporta `--dry-run` para auditoria sem mutações reais.
3. **Reatividade Orientada a Eventos (`.github/workflows/project-v2-automation.yml`)**:
   - CI/CD no GitHub Actions que reage instantaneamente aos eventos de `issues` e `pull_request`, sincronizando o quadro Kanban sem intervenção manual.

---

## 🔄 Espelhamento de Progresso (update_steps <-> task.md)

Durante a execução de `/run-issue` (Modo Unitário ou Modo Maestro), o orquestrador espelha em tempo real as transições de estado na checklist nativa do Antigravity CLI via `update_steps`, obedecendo ao seguinte contrato determinístico:

- **Fonte de Verdade Persistente**: O arquivo `task.md` permanece como **fonte de verdade persistente** em disco (`source_of_truth: "task.md"`). A chamada `update_steps` opera estritamente como espelho visual em tempo real (`mirror_tool: "update_steps"`) e nunca substitui a gravação em `task.md`.
- **Mapeamento Determinístico de Estados** (alinhado ao enum real da tool `update_steps`: `pending | in_progress | done | skipped | failed`):
  - `[ ]` -> `pending`
  - `[/]` -> `in_progress`
  - `[x]` -> `done`
  - Estados condicionais ignorados (ex.: bypass de UI/UX quando `UI_UX_REQUIRED: false`) podem ser refletidos como `skipped`; falhas ou acionamento de Circuit Breaker como `failed`.
- **Degradação Graciosa (Non-Blocking)**: Caso a tool `update_steps` não esteja disponível no runtime (`TOOL_UNAVAILABLE`), o agente aplica **degradação graciosa** executando um **no-op silencioso e não-bloqueante** (`noop_non_blocking`) e continua operando exclusivamente via `task.md` sem interromper a esteira.
