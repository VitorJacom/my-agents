# Status: Historical

Este documento registra uma proposta de planejamento; decisões e implementação atuais devem ser conferidas no código e em `PROJECT_CONTEXT.md`.

# AI-DLC solo com orquestração adaptativa

## Objetivo

Dar a um desenvolvedor solo um **orquestrador principal** que preserve intenção e estado, decomponha tarefas e delegue microtarefas a contextos/agentes especialistas isolados. A separação de especificação, implementação e revisão é obrigatória; paralelizar tarefas independentes é opcional. O desenvolvedor continua sendo a única autoridade sobre produto, risco e entrega; não presumimos equipe humana.

O MYA deve acompanhar a evolução atual do AI-DLC sem copiar sua implementação ou acoplar-se a um runtime. A proposta usa as cinco fases da implementação atual — **Initialization, Ideation, Inception, Construction e Operation** — agrupáveis para apresentação em três macrofases: preparar/intender, construir, operar. Tarefas simples pulam estágios desnecessários.

## Pesquisa e implicações de arquitetura

- A formulação inicial AWS de 2025 apresentava Inception, Construction e Operations. A implementação open-source atual detalha Initialization, Ideation, Inception, Construction e Operation, com estágios condicionais e scopes adaptativos.
- A arquitetura atual separa um **engine determinístico** que decide o próximo estágio e mantém estado/auditoria de um **conductor/orquestrador** que executa a instrução, conversa com o usuário e despacha especialistas. A maioria dos estágios é inline; agentes separados são usados em alguns estágios, quando agregam valor.
- A implementação oferece diferentes scopes e níveis de profundidade/teste, e um composer que estima incerteza/entropia para propor o menor fluxo útil. Isso combate excesso de processo sem perder estágios importantes.
- Embora o AI-DLC permita execução inline ou com colaboradores, este projeto escolhe uma política mais estrita para preservar independência entre especificação, implementação, qualidade e revisão. Não exige paralelismo quando as tarefas dependem umas das outras.
- O MYA já separa decisões determinísticas em Go e protocolo de runtime em adapters, mas seus adapters atuais cobrem hooks, não despacho de agentes. O lifecycle engine deve continuar independente; a skill/conductor usa as capacidades nativas do runtime.
- A tag `v1-legacy` contém papéis genéricos reaproveitáveis (`system-architect`, `planner`, `qa-engineer`, `coder`) e papéis de domínio/produto (`product-owner`, `uiux-designer`), além do `gatekeeper` e dos fluxos `plan-feature`/`issue-pipeline`.
- A recuperação será seletiva: papéis genéricos podem ser normalizados para o núcleo; Product Owner e UI/UX ficam fora do pacote universal como extensões opt-in; a função determinística do gatekeeper pertence ao CLI. Não reativar literalmente regras legadas de GitHub Projects, diretórios `src/`/`tests/features/`, teto universal de três passos, QA+Coder sempre paralelos, criação automática de PR ou scripts que a v2 substituiu pelo CLI Go.

## Modelo para uma pessoa e vários agentes

### Orquestrador principal

É o único interlocutor que acompanha o objetivo do começo ao fim. Não é o executor universal. Deve:

- manter um resumo canônico da intenção, decisões, critérios de aceite, plano atual e evidências;
- decidir quais estágios e especialistas são necessários e explicar a proposta quando o escopo não for trivial;
- decompor trabalho em contratos pequenos, com contexto suficiente, arquivos/fronteiras, saída e definição de pronto;
- despachar, acompanhar e retomar agentes; sintetizar resultados e resolver incompatibilidades;
- verificar cada resultado contra critérios e gates objetivos, pedindo revisão independente quando apropriado;
- iniciar cada workflow investigando contexto e fazendo uma entrevista curta, em vez de esperar que o desenvolvedor escreva um prompt completo; agrupar perguntas materiais e propor opções concretas.
- manter resumo de longo prazo alinhado com as decisões do desenvolvedor: intenção, critérios aceitos, decisões e follow-ups não podem desaparecer quando o contexto da conversa é compactado.

### Agentes especialistas

- `researcher`: explora código/docs e retorna mapa de evidências sem inflar o contexto principal; cobre pesquisa externa quando necessária.
- `software-architect`: compara opções e limites antes de congelar contratos.
- `planner`: decompõe em microtarefas ordenadas ou paralelas com contratos de saída.
- `implementer`: implementa uma unidade delimitada no sandbox indicado.
- `quality-engineer`: deriva cenários e verifica comportamento a partir do contrato aprovado. O guard Go aplica a proteção a arquivos de teste.
- `reviewer`: recebe objetivo, critérios, diff e evidências em contexto independente; procura comportamento ausente, premissas erradas e riscos.

O orquestrador conduz a entrevista de requisitos usando `specify-change`; não depende de uma persona Product Owner. A especificação, implementação, qualidade e revisão rodam em contextos distintos. Cada Bolt de código usa uma worktree isolada. Tarefas dependentes rodam em sequência e só tarefas com contratos e arquivos disjuntos podem ser paralelizadas. A saída de cada agente é estruturada, curta, com caminhos de evidência; o histórico completo do trabalhador não é despejado no contexto do orquestrador.

## Fases e escopo proporcional

### 0. Initialization

Detectar raiz/runtime, ler `PROJECT_CONTEXT.md`, estado Git e workflows em andamento. Criar/resumir estado do workflow. Sem pergunta ou gate quando o contexto existente basta.

### 1. Ideation

Condicional para nova capacidade ou escolhas com alternativas relevantes. Reunir evidências locais e comparar alternativas (por exemplo, monitor vs. televisão com contexto de uso e restrições). Pesquisa externa pode ser solicitada ao runtime pelo usuário, mas não é dependência do núcleo nem do binário. Pular em correção local claramente definida.

### 2. Inception

Transformar intenção em requisitos verificáveis, histórias/cenários, fronteiras, arquitetura/contratos e plano de Bolts. O conteúdo é proporcional ao scope, mas os campos mínimos existem em toda tarefa, nem que cada um tenha uma linha.

### 3. Construction

Orquestrar implementação e testes em papéis/contextos separados e worktrees isoladas. Execução paralela ou sequencial depende das dependências e fronteiras de arquivo, mas a separação de papéis não é opcional. O gate MYA valida evidência real. Ciclos de implementação/revisão são limitados e reportam findings restantes; não declarar pronto só porque um trabalhador disse “done”.

### 4. Operation

Registrar entrega, resultado e follow-up localmente. Merge, publicação ou deploy são ações externas executadas pelo usuário/runtime, fora do núcleo, e exigem gate humano separado quando forem realizadas.

### Scopes iniciais

- `quick`: bug/local change com especificação curta, um Bolt e gates essenciais; continua exigindo contexto isolado para implementação e contexto independente para qualidade/revisão.
- `feature`: brief de requisitos, arquitetura/contratos, plano de unidades, implementação e revisão independente.
- `deep`: pesquisa/adversarial review em paralelo, riscos altos, integração/Operation detalhada.

O orquestrador pode propor um scope a partir de ambiguidade, risco, incerteza arquitetural, custo de verificação e tamanho do diff. Deve justificar skips e preservar o mínimo de validação. O desenvolvedor pode ajustar. Não se começa com os 5 estágios completos em toda demanda.

## Roteamento de skills

- `orchestrate-development`: única entrada recomendada para trabalho não trivial. Conduz lifecycle, estado e approvals; chama as skills de estágio e os agentes conforme necessários.
- `specify-change`: subfluxo de Inception. Também pode ser chamado sozinho para entender, comparar ou aprovar um plano sem começar a codificar.
- `implement-change`: subfluxo de Construction, só depois de Inception aprovado; isola quando precisa, implementa Bolts, roda gates e retorna evidências ao orquestrador.
- `review-change`: revisão local de diff e preparo de entrega; abrir PR ou usar serviço externo é sempre uma ação opcional do usuário/runtime.
- Agentes `researcher`, `software-architect`, `planner`, `implementer`, `quality-engineer` e `reviewer` são unidades chamadas pelo orquestrador, não skills sequenciais que o usuário precise invocar uma por uma.
- Convenções de branch, worktree e commit ficam junto ao fluxo que as executa (`implement-change` ou `review-change`) e em regras curtas do harness, sem skill genérica `git-workflow` duplicando esses fluxos.
- Skills de UI/UX, game-dev, frameworks e demais domínios ficam em extensões instaladas explicitamente por projeto. Não são empacotadas, carregadas nem descobertas globalmente pelo núcleo.

## Convenção canônica de nomes

- IDs públicos de skills e agentes usam somente palavras completas em inglês, `kebab-case`, minúsculas e estáveis entre runtimes. Não usar siglas, abreviações, barras ou sinônimos alternativos nos IDs. Nome de diretório, campo `name` do frontmatter e nome de arquivo de projeção devem corresponder ao mesmo ID; `SKILL.md` permanece o nome fixo do arquivo de skill.
- Texto de exibição pode ser localizado ou formatado livremente; ele não é identificador e não deve ser usado para roteamento.
- O ID canônico é independente do comando de invocação de cada runtime. Codex e AGY podem expor sintaxes diferentes, mas ambas devem resolver para o mesmo ID e papel.
- Nomes canônicos das skills do núcleo: `orchestrate-development`, `specify-change`, `implement-change`, `review-change`.
- Nomes canônicos dos agentes do núcleo: `researcher`, `software-architect`, `planner`, `implementer`, `quality-engineer`, `reviewer`.
- Normalizar termos alternativos da v1 ao recuperar o conteúdo: `architect`/`system-architect` → `software-architect`; `coder` → `implementer`; `qa`/`qa-engineer` → `quality-engineer`; `critic` → `reviewer`.
- `product-owner` e `uiux-designer` são papéis de extensão, não nomes canônicos do núcleo. Extensões usam o mesmo padrão de ID completo em inglês e são instaladas explicitamente por projeto.
- Não criar agente `gatekeeper`: o CLI/engine executa gates determinísticos e reporta evidência; `implement-change` chama esses comandos. Isso evita um agente redundante e impede confundir gate técnico com aprovação humana.
- Skills legadas específicas de domínio ficam fora do núcleo. `issue-pipeline` será absorvido por `orchestrate-development`/`implement-change`, sem alias invocável separado. `git-workflow` e `pr` deixam de ser skills independentes: suas regras úteis são absorvidas por `implement-change` e `review-change`.
- O instalador projeta os mesmos IDs em cada runtime e mantém, quando necessário, um manifesto de aliases legados apenas para compatibilidade de descoberta; agentes novos devem se referir ao ID canônico.

## Invariantes do processo

### Barreira entre especificar e codificar

- Inception é read-only em relação ao código de produção: pode ler e escrever artefatos; não despacha `implementer` nem modifica produção. O engine Go bloqueia a diretiva de implementação e o `guard` nega ferramentas conhecidas de escrita fora dos artefatos/sandbox autorizados.
- Antes de Construction, o pacote aprovado contém **objetivo/escopo, critérios de aceite, casos de borda, desenho técnico proporcional, plano de teste e Bolts**. Para um quick fix, estes itens podem caber numa nota curta; a profundidade muda, a existência do conteúdo não.
- O engine não emite diretiva de implementação enquanto faltarem artefatos obrigatórios ou aprovação humana válida ligada ao fingerprint da versão aprovada.
- Uma alteração material em requisitos, arquitetura, Bolts ou target files invalida a aprovação anterior e retorna o workflow à decisão humana.

### Iniciativa da IA e entrevista

- No início, o orquestrador consulta `PROJECT_CONTEXT.md`, estado Git e arquivos relevantes; não pergunta ao usuário por informações que o repositório já responde.
- Em seguida, pergunta o mínimo necessário sobre problema, usuário/situação, resultado desejado, limites e trade-offs. Prefere uma entrevista em lote e apresenta defaults explícitos.
- Para alternativas ambíguas, investiga e mostra opções com critérios. Ex.: para “monitor ou TV”, perguntar distância, uso, resolução/taxa de atualização, espaço, orçamento e conexões; não decidir “monitor” por padrão.
- O usuário pode dizer “assuma os defaults e mostre as premissas”; o agente registra essas premissas e só para quando houver risco ou impacto difícil de reverter.

### Gates humanos

- **Initialization:** automático; sem gate.
- **Ideation → Inception:** aprovação explícita da direção/objetivo quando Ideation executou ou produziu alternativas.
- **Inception → Construction:** aprovação explícita e obrigatória do pacote de especificação, incluindo Bolts e critérios verificáveis.
- **Dentro de Construction:** cada Bolt tem plano aprovado antes da primeira alteração de código. No modo padrão `gated`, o desenvolvedor revisa o Bolt integrado após os gates automáticos; pode pedir mudança ou aprovar o próximo Bolt.
- **Construction → Operation:** aprovação explícita do resultado integrado, com resumo de diff e evidências do gate vinculados ao commit.
- **Ação externa:** merge em branch protegida, publicação ou deploy em produção sempre pede autorização explícita separada, imediatamente antes da ação.
- O engine registra aprovação, pessoa/runtime que a coletou, stage/Bolt, fingerprint de artefatos/commit e timestamp. O approval gate é um controle de processo e trilha de auditoria; não pretende autenticar criptograficamente a identidade humana.

### Bolts curtos com DDD/BDD

- Um **Bolt** é uma fatia vertical curta de valor ou comportamento, podendo conter uma ou mais Units dependentes. A conclusão deve ser verificável sem esperar o produto inteiro.
- Todo Bolt declara objetivo de usuário/domínio, regra ou comportamento, `Given/When/Then` para caminho feliz e casos de borda, dependências, arquivos-alvo, evidência de teste e Definition of Done.
- Aplicar DDD para nomear conceitos, invariantes e limites de domínio quando o comportamento de negócio exigir isso. Não inventar bounded contexts ou entidades para bugfix trivial.
- Aplicar BDD aos comportamentos observáveis: exemplos de aceite viram cenários; QA e coder partem do mesmo contrato congelado. Cenários de implementação interna permanecem testes técnicos, não Gherkin artificial.
- “Curto” significa uma mudança pequena o bastante para entender, revisar e validar como unidade; não impõe duração fixa em horas nem teto universal de passos.
- A palavra Bolt vem da terminologia atual do AI-DLC; DDD/BDD são práticas complementares escolhidas para este projeto, não uma exigência universal da metodologia AWS.

## Contrato de delegação

Cada tarefa delegada inclui:

- objetivo e por que a tarefa existe;
- contexto de produto e decisão já aprovada, sem instruções contraditórias;
- tipo de trabalho (`read-only`, implementação, teste, revisão);
- arquivos/pacotes permitidos, dependências e interface congelada;
- artefato de saída e formato esperado;
- critérios de aceite, checks exigidos e condições para parar/escalar.

O resultado do trabalhador informa conclusão, arquivos tocados, evidências/comandos executados, questões abertas e confiança limitada. O orquestrador compara com o contrato e reconcilia resultados antes de avançar.

## Estado, contexto e gates

- Estado por tarefa em diretório local do repositório: fase/stage atual, scope, próximos passos, decisões humanas, tickets, status de agentes, caminhos dos artefatos, gates e timestamps.
- Log append-only de eventos importantes (`stage_started/completed`, `decision_requested/approved/rejected`, `agent_dispatched/completed`, `gate_passed/failed`, `workflow_paused/resumed/closed`). Isso permite reconstruir a tarefa sem depender da janela original.
- Artefatos principais curtos: `intent.md`, `requirements.md`, `design.md`, `bolt-plan.md`, `operation.md`, criados conforme scope. Um quick workflow pode consolidar os mesmos campos em um único arquivo.
- Cada SessionStart injeta apenas contexto global + resumo do workflow ativo + próxima ação. O orquestrador busca detalhes nos artefatos conforme necessário; os agentes recebem apenas o pacote da própria tarefa.
- Fases/bolts só avançam com o gate humano requerido e evidência técnica válida. Resultados de testes são automáticos; aceitar resultado, mudar escopo e autorizar ação externa são decisões humanas. Nenhum agente pode criar aprovação humana por inferência.
- Estado do workflow e dados de agente não serão confundidos com telemetria de tokens; retenção e exportação devem ser legíveis e locais.

## Compatibilidade AGY e Codex

- O engine, schema de estado, contratos de tarefa, fases, artifacts e veredictos são agnósticos a runtime e ficam no CLI Go.
- Skills e descrições canônicas de agentes são distribuídas pelo instalador, com pequenos manifests/adapters de runtime quando o formato de descoberta/dispatch divergir.
- Projetar os mesmos agentes genéricos em definições Markdown do AGY e arquivos TOML do Codex. Não instalar `product-owner` nem `uiux-designer` no núcleo; extensões de domínio são explicitamente instaladas pelo projeto.
- A skill de AGY traduz diretivas em subagents/dynamic workflows disponíveis; a skill do Codex usa agentes/subagentes nativos. A implementação só começa quando o runtime consegue criar contextos separados e o sandbox existe. Se faltar essa capacidade, o fluxo pausa e informa a limitação; não há fallback inline para escrever código.
- Hooks atuais continuam com guard/context. Não colocar decomposição, discussão entre agentes ou lifecycle em shells duplicados nos JSON de hooks.
- MVP continua sem dependências Go externas; não construir protocolo de chamada LLM dentro do binário `mya`.

## Interface Contract

### Signatures

- `workflow.Open(repoDir string) (*Engine, error)`
- `(*Engine).Start(req StartRequest, now time.Time) (WorkflowState, Directive, error)`
- `(*Engine).Next(id string) (Directive, error)`
- `(*Engine).Report(id string, result StageResult, now time.Time) (Directive, error)`
- `(*Engine).Approve(id string, decision HumanDecision, now time.Time) (Directive, error)`
- `(*Engine).RecordGateEvidence(id, fingerprint, commit, verdict string, checks []EvidenceCheck, coverage, minimumCoverage *float64, now time.Time) (WorkflowState, error)` persists verified integration output and returns failed Bolts to implementation.
- `(*Engine).AuthorizeWrite(targetPath string) error` checks active workflow policy before a runtime write tool is allowed.
- `(*Engine).State(id string) (WorkflowState, error)`
- `(*Engine).List() ([]WorkflowState, error)`
- `(*Engine).VerifyImplementationFingerprint(id string) (string, WorkflowState, error)` rechecks the active sandbox before a gate result can be bound to it.
- `workflow.BuildExecutionWaves(bolts []Bolt, maxConcurrent int) ([][]string, error)` forms a stable topological schedule and serializes overlapping target-file boundaries.
- `workflow.RunCLI(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int`
- `ctxloader.Collect(ctx, repoDir, timeout)` inclui sumário ativo e próxima ação; `ctxloader.Render` mantém formato neutro antes da codificação pelo adapter.

### Types & Interfaces

- `Phase string`: `initialization`, `ideation`, `inception`, `construction`, `operation`.
- `WorkflowState`: `SchemaVersion`, `ID`, `Intent`, `Scope`, `Phase`, `Stage`, `Status`, `Decisions`, `Bolts`, `ExecutionWaves`, `Artifacts`, `Evidence`, `ExecutionContexts`, timestamps.
- `Bolt`: objetivo vertical, regra de domínio quando houver, cenários BDD, dependencies, target files, sandbox/worktree, commit-base capturado ao preparar a worktree, identificadores distintos dos contextos de implementação e qualidade/revisão, evidência de teste e Definition of Done.
- `Directive`: próxima ação tipada (`run-stage`, `ask-human`, `dispatch-agent`, `wait`, `finish`), papel, tarefa, inputs/outputs requeridos, precondições e event ID.
- `Evidence`: fingerprint do snapshot de implementação calculado pelo engine, commit, resultado de gate, checks executados, cobertura e status de verificação (`reported_unverified` até o gate determinístico).
- `TaskContract`: papel canônico, objetivo, modo read/write, inputs, target files, sandbox/worktree, identificador de contexto de execução, saída, acceptance criteria, checks e limites.
- `StageResult`: status, identificador do contexto/worker e sandbox associados, artefatos, evidências, findings e blockers.
- `HumanDecision`: approve/revise/reject com `gate`, `event_id` e fingerprint pendentes.
- `AgentRuntime`: não implementado no core Go; o conductor mapeia diretivas para a ferramenta nativa de cada runtime.

### Inputs

- Solicitação/brief original, repositório atual, contexto de projeto e capabilities do harness.
- Scope explícito ou proposta do orquestrador com justificativa e opção de ajuste.
- Relatórios estruturados de agentes e resultados reais de gates.
- Decisões humanas ligadas ao stage/event ID correto.
- Artefatos de Inception e Bolt plan com fingerprints, cenários BDD, arquitetura proporcional e cases de borda.

### Outputs

- Próxima diretiva determinística baseada no estado, artifacts, reports e policy do scope.
- Estado atual e log de eventos persistidos atomicamente.
- Diretivas de aprovação/recusa que identificam próximo stage real; geração de código fica bloqueada antes do `INCEPTION_APPROVED`.
- Plano de Bolts verificáveis com cenários BDD e critérios de DDD proporcionais ao domínio.
- Pacotes de tarefa bounded para workers e resumos curtos para o contexto principal.
- `mya context` com fase/stage e próxima ação do workflow, no AGY e Codex.

### Errors

- Solicitação inválida, repository/workflow ausente, estado corrompido ou versão incompatível.
- Transição inválida, report duplicado/inconsistente, aprovação sem evento pendente.
- Tentativa de gerar/editar código antes do gate Inception, requisito/caso de borda/arquitetura ausente, approval stale após mudança material.
- Diretiva sem inputs/outputs requeridos, contrato de delegação incompleto, contexto de worker duplicado ou evidência gate stale/ausente.
- Agent report que excede escopo, modifica arquivos proibidos ou não satisfaz acceptance criteria vira `needs-revision`, nunca `complete`.
- Falta de runtime com contextos isolados, worktree ou evidência obrigatória bloqueia Construction; não há fallback inline ou warning-only.
- Escrita interceptada fora dos artefatos do workflow ou da worktree/arquivos autorizados pelo Bolt ativo é negada pelo hook Go.
- Falha de armazenamento não deixa estado parcial; erros não previstos falham fechados.

## Validação técnica realizada (2026-12-15)

### Resultados executados nesta worktree

| Comando | Resultado | O que comprova |
|---|---|---|
| `make test` | PASS; cobertura agregada `internal/` de 85.422%, mínimo 85% | Suíte Go e cálculo automático de cobertura pelo perfil real |
| `make vet` | PASS | Análise estática padrão do Go |
| `go run ./cmd/mya validate-interface-contract plans/aidlc-orchestrator-solo.md` | PASS | Contrato de interface do plano é parseável e completo |
| `MYA_E2E_STRICT=1 make e2e-live` (suíte anterior à isolada) | PASS em 37.55s; não valida esta worktree | Executou hooks globais e o binário do checkout `main` |
| `go test -tags=e2e ./cmd/mya -run '^$'` | PASS | Compila a suíte E2E isolada |
| `go test -tags=e2e ./cmd/mya -run '^TestInstallIsolatedProjectHarnessUsesOnlyFixtureFiles$' -count=1` | PASS | Confirma que hooks e binário são copiados somente para fixtures temporárias |
| `make e2e-live` (suíte isolada) | PASS em 19.25s, sem API keys | Codex e AGY usaram as sessões de plano; hooks de fixture chamaram o binário desta worktree e bloquearam a alteração do teste protegido |

**Limite do E2E live original:** a suíte antiga carregava hooks globais que apontavam para o binário do checkout `main`, portanto aquele PASS não validava esta worktree. `TestE2E_LiveRuntimeIsolated` corrige essa lacuna: usa `bin/mya` da worktree copiado em fixtures descartáveis, hooks de projeto locais e traces exclusivos. Codex roda com `CODEX_HOME` temporário fora de `/tmp` contendo somente uma cópia do cache `auth.json`; AGY roda com `HOME`/`XDG` temporários e usa a sessão do plano presente no keyring do sistema. Nenhum plugin, hook ou binário global é instalado ou alterado. Variáveis de API key são removidas dos processos live. A resolução dos hooks prioriza o binário da raiz Git, inclusive quando o runtime executa o comando a partir de `.agents/`; quando o instalador recebe `--binary`, ele fixa esse caminho no hook. A suíte antiga permanece para compatibilidade manual, mas não é usada pelo target `make e2e-live`.

### Achados de conformidade que os testes atuais não detectam

- A árvore fonte ainda contém `agents/coder`, `agents/gatekeeper`, `agents/qa-engineer` e `agents/system-architect` junto dos IDs canônicos. `copyAgentFiles` copia todos os diretórios para AGY; assim, uma instalação nova continua expondo papéis que o plano removeu do núcleo. A projeção Codex ignora definições sem `subagent: true`, mas uma instalação existente pode conservar TOMLs antigos. Corrigir o filtro de instalação e testar o inventário instalado para ambos os runtimes.
- `mya sandbox clean` pode remover uma worktree referenciada por workflow ativo e usa remoção forçada. Antes de automatizar limpeza, preservar worktrees ativas e mudanças locais sem commit; testar recusa/retensão.
- A store já usa event log como write-ahead log, snapshot atômico e sequência para detectar update concorrente. Ainda faltam testes explícitos de reabrir o engine entre stages e recuperar estado quando o evento foi persistido antes do snapshot.
- Schema permanece em versão 1 e versões incompatíveis são rejeitadas; ainda não existe política de migração. Definir e testar leitura/migração antes de adicionar estado persistido de workers.
- Retry existe para uma stage inteira, mas ainda não há identidade/tentativa de worker, cancelamento individual, timeout recuperável ou idempotência de report. A wave precisa conseguir pausar e retomar só o Bolt que falhou sem perder resultados dos demais.
- Não há merge entre worktrees, rollback de integração ou medição local de tempo/retrabalho/conflitos. Esses itens precisam de testes de integração serial e critérios para o piloto solo.

### Critérios para validar o dispatcher de waves

1. Dois Bolts independentes recebem `task_id`/`bolt_id`, worktrees diferentes e limites de escrita distintos; o checkout base não muda.
2. Overlap de target ou worktree repetida impede dispatch antes de criar workers.
3. Reports podem chegar em qualquer ordem; duplicados, stale ou de tarefa errada não avançam a wave nem sobrescrevem estado.
4. Falha, cancelamento, timeout e restart deixam a wave retomável sem repetir tarefas já concluídas.
5. Integração ocorre uma worktree por vez; conflito interrompe o processo sem destruir os outros resultados; os gates rodam sobre o snapshot integrado.
6. Limpeza recusa worktrees ativas e preserva alterações locais não integradas.
7. E2E opt-in usa explicitamente assets/binário da worktree; Codex e AGY devem provar CWD/worktree por worker. Smoke test de hooks não conta como validação de dispatch.
8. Piloto local registra tempo fim-a-fim, retrabalho, conflitos, defeitos encontrados e quantidade de intervenções humanas por scope; sem telemetria automática.

### Documentação de runtime conferida

- [Antigravity Dynamic Workflows](https://antigravity.google/docs/dynamic-workflows/) documenta fases `parallel()`/`pipeline()`, resultados estruturados e `workspace="branch"` para workspaces isolados.
- [Migração de workflows Antigravity para skills](https://antigravity.google/docs/migration/workflows-to-skills/) marca os workflows legados como deprecated e recomenda Agent Skills; nosso plano já usa skills para instruções duráveis e `/run-workflow` só para orquestração dinâmica.
- [Codex subagents](https://developers.openai.com/codex/subagents) recomenda paralelizar trabalho independente e alerta para o custo adicional de tokens; o CLI local expõe `codex exec --worktree`, mas isso cria isolamento por sessão, e ainda precisamos provar como o dispatcher associa cada worker à worktree aprovada.

## Implementação incremental

### Etapa 0 — Cobertura Go aferida pelo gate (implementada)

- O modo Go do integration gate executa `go test -race` e calcula a cobertura agregada a partir do perfil criado em diretório temporário, sem aceitar um percentual manual no mesmo modo.
- A execução genérica `--test-cmd` continua para outras linguagens; cada adapter de cobertura deve reportar evidência calculada a partir de um artefato, sem confiar em percentuais fornecidos por agente.
- `make test` executa toda a suíte `./...`, instrumenta `./internal/...` e impõe o mínimo agregado de 85% sem rodar os testes duas vezes.
- Target Files: `internal/gate/go_coverage.go`, `internal/gate/go_coverage_test.go`, `internal/gate/integration_gate.go`, `internal/gate/integration_gate_workflow_test.go`, `Makefile`, `README.md`, `PROJECT_CONTEXT.md`.
- Isolamento: branch de implementação `sandbox/aidlc-engine`.
- Cenários verificados: cobertura agregada de vários pacotes; perfil ausente ou inválido bloqueia o gate; baixa cobertura pede reconciliação; cobertura manual é rejeitada no modo Go e em gate ligado a workflow; perfil temporário não altera o repositório.

### Etapa 1 — Engine e estado tipado (MVP sequencial; waves calculadas, dispatch pendente)

- Modelar lifecycle state machine, scopes, stage directives, approvals e event log sem LLM/runtime calls; ligar o guard aos estados ativos para bloquear ferramentas de escrita fora do escopo autorizado.
- Fazer `mya workflow start|next|report|approve|status` serializar diretivas/estado como JSON e resumir no modo humano.
- Execução paralela: validar dependências como DAG sem ciclos; formar waves topológicas estáveis com no máximo dois implementers por padrão; Bolts na mesma wave precisam ter `target_files` disjuntos. Caminhos sobrepostos ficam em waves separadas. Cada worker de escrita recebe contrato e worktree próprios. A integração é serial: integrar um resultado por vez em worktree de integração, parar em conflito, validar o diff combinado e só então seguir.
- Proteção já adicionada antes do dispatcher: o engine serializa a atribuição de worktrees com lock compartilhado e rejeita uma worktree já atribuída a outro Bolt em workflow ativo. O guard também confere se o CWD do hook pertence ao sandbox que autorizou o alvo. Isso elimina compartilhamento acidental de checkout, mas ainda não representa reserva por worker nem habilita fan-out.
- Próximo incremento de paralelismo: adicionar `bolt_id` obrigatório nos reports de Construction; estado persistido por worker (`pending`, `active`, `reported`, `failed`); `Directive.Tasks` com sandbox e contrato por Bolt; autorização por `(workflow_id, bolt_id, cwd, target)`; aceitar reports em qualquer ordem e avançar somente após a wave inteira terminar. QA, review, integração e aprovação humana seguem seriais na primeira versão.
- Fronteira de runtime: AGY usa Dynamic Workflow com workspace `branch`; Codex só faz escrita paralela quando o dispatcher comprovar worktree/cwd distinto por worker. Subagentes Codex sem isolamento comprovado ficam em leitura/revisão ou Construction usa um implementer por vez. Nunca assumir isolamento apenas porque o contexto é separado.
- Target Files: `internal/workflow/state.go`, `internal/workflow/engine.go`, `internal/workflow/waves.go`, `internal/workflow/store.go`, `internal/workflow/write_policy.go`, `internal/workflow/cli.go`, `internal/workflow/engine_test.go`, `internal/workflow/waves_test.go`, `internal/workflow/cli_test.go`, `internal/workflow/write_policy_test.go`, `cmd/mya/cmd_workflow.go`, `internal/cli/registry.go`, `internal/guard/guard.go`, `internal/guard/workflow_guard.go`, `internal/guard/workflow_guard_test.go`, `internal/adapter/adapter.go`, `internal/adapter/agy.go`, `internal/adapter/codex.go`, `hooks.json`, `adapters/codex/hooks.json`, `README.md`, `PROJECT_CONTEXT.md`.
- Isolamento: `mya sandbox create aidlc-engine`.
- Cenários: quick e feature; resume após restart; codegen bloqueado sem artefatos/gate/sandbox; aprovação/revisão; stage skip justificado sem quebrar isolamento de papéis; aprovação inválida após edição; estado/event log inválidos ou transição fora de ordem.

### Etapa 2 — Orquestrador, agentes e contratos portáveis (implementação parcial; validação runtime pendente)

- Criar `orchestrate-development` e definir formatos de Bolt/relatório.
- Recuperar/adaptar o fluxo legado de `plan-feature` (descoberta -> arquitetura -> auditoria independente -> decisão humana) e `issue-pipeline` (planner -> qualidade/implementação conforme dependência -> integração/gates -> auditoria independente) como `specify-change`, `implement-change` e partes de `orchestrate-development`.
- As definições de Product Owner e UI/UX não são copiadas para o pacote universal; podem ser extraídas futuramente como extensões opt-in fora do núcleo e fora da descoberta global padrão.
- Ajustar os papéis genéricos mantidos para contratos de microtarefas explícitos. A especificação, implementação, qualidade e revisão sempre rodam em contextos separados; sem handoffs inline.
- Manter a definição canônica do papel e projetar os formatos de instalação de AGY e Codex sem duplicar regras de negócio.
- Target Files: `skills/orchestrate-development/SKILL.md`, `skills/specify-change/SKILL.md`, `skills/implement-change/SKILL.md`, `skills/review-change/SKILL.md`, `skills/plan-feature/SKILL.md` (remove after migration), `skills/harness-loop/SKILL.md` (remove after migration), `skills/git-workflow/SKILL.md` (remove after consolidation), `skills/pr/SKILL.md` (remove after consolidation), `rules/AGENTS.md`, `agents/researcher/agent.md`, `agents/software-architect/agent.md`, `agents/planner/agent.md`, `agents/implementer/agent.md`, `agents/quality-engineer/agent.md`, `agents/reviewer/agent.md`, `internal/installer/installer.go`, `internal/installer/agent_projection.go`, `internal/installer/agent_projection_test.go`, `cmd/mya/e2e_live_runtime_test.go`, `README.md`, `PROJECT_CONTEXT.md`.
- Isolamento: `mya sandbox create aidlc-conductor`.
- Cenários: entrevista proativa; investigação/revisão isoladas; microtask detalhada; duas Bolts não conflitantes executadas em worktrees distintas e integradas em sequência; Bolt conflitante serializado; falha de worker cancela/pausa sua wave; Codex sem cwd isolado bloqueia escrita paralela; E2E opt-in `MYA_E2E_LIVE_AGENTS=1` valida dispatch real sem entrar em `make test`.

### Etapa 3 — Contexto, evidências e gates do loop (engine implementado; E2E runtime pendente)

- Mostrar apenas sumário e próxima ação no SessionStart; linkar eventos/resultados existentes a gates de contrato, higiene e cobertura.
- Garantir que reports de agentes não substituam evidência de execução.
- Target Files: `internal/ctxloader/ctxloader.go`, `internal/ctxloader/workflow_context_test.go`, `internal/workflow/engine.go`, `internal/workflow/engine_test.go`, `internal/gate/integration_gate.go`, `internal/gate/integration_gate_workflow_test.go`, `README.md`, `PROJECT_CONTEXT.md`.
- Isolamento: `mya sandbox create aidlc-evidence`.
- Cenários: mesma retomada AGY/Codex; gate PASS/FAIL ligado a commit; resultado antigo não aprova HEAD novo; vários reports integrados.

## Limites e filtro de entrada no núcleo

1. **Markdown ensina o trabalho; Go aplica restrições verificáveis.** Skills descrevem objetivo, entradas, saídas e como executar uma tarefa. Restrições que podem ser verificadas mecanicamente — arquivos protegidos, diretórios autorizados, estado de aprovação, worktree, evidência, exit status — pertencem a `mya guard`/gates. Evitar listas extensas de proibições ou duplicar no Markdown regras já garantidas pelo Go.
2. **Local-first, sem acoplamento externo.** O núcleo e o binário não integram boards, issue trackers, wikis, webhooks, provedores de deploy ou APIs externas. Pesquisa na web pode ser uma ação opcional do runtime solicitada pela tarefa, nunca uma dependência para o harness funcionar.
3. **Núcleo agnóstico de domínio.** Personas e skills de UI/UX, game development, frameworks ou operações de produto ficam em extensões opt-in por repositório. Não são empacotadas nem descobertas globalmente pelo núcleo.
4. **Gates sem escrita.** Go e o agente que executa gate só inspecionam, validam e reportam; não alteram código, testes, imports ou configuração para obter PASS. Correções pertencem ao implementer na worktree de implementação.
5. **Binário pequeno e rápido.** Manter Go stdlib-only, sem parsing semântico pesado, dependências externas ou trabalho prolongado em hooks de alta frequência.
6. **Papéis e contextos separados.** Especificação, implementação, qualidade e revisão não podem ser acumuladas no mesmo contexto. Cada Bolt de código exige sandbox/worktree própria; paralelizar somente contratos independentes e arquivos sem conflito. Se o runtime não oferece isolamento, Construction para e reporta o bloqueio.
7. **Gates binários, determinísticos e fail-closed.** Falha retorna código diferente de zero; warning não equivale a aprovação. Juízo de LLM pode gerar achados para revisão humana, nunca substituir critério determinístico de aceite.

Filtro para novas funcionalidades: se ensina prática de engenharia, entra em skill/agente genérico e conciso; se bloqueia uma falha verificável, entra no Go; se depende de serviço externo, domínio/framework específico ou burocracia de tracker, fica fora do núcleo.

- Não chamar APIs proprietárias de modelo dentro de `mya`; runtime executa agentes.
- Não construir 33 stages imediatamente. Começar com um conjunto pequeno que cubra requisitos, arquitetura/contrato, implementação/teste/revisão e feedback, sem relaxar isolamento, validar em tarefas solo reais e expandir por evidência.
- Sem boards de equipe, papéis humanos fictícios, deploy acoplado a provedor ou dependências Go externas.
