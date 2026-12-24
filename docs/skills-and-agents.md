# Skills e agentes: um processo de engenharia guiado

O projeto combina instruções de trabalho com verificações executáveis. Skills organizam o processo e agentes recebem responsabilidades delimitadas; `mya` mantém estado e aplica guardrails observáveis. Isso oferece referências concretas para decisões e revisões, sem prometer qualidade automática.

## Skills

### `orchestrate-development`

**Quando usar.** É a entrada para trabalho de engenharia não trivial: mudança de produto, integração, refatoração ou bug que exija decisão e acompanhamento. Perguntas, exploração read-only e correções triviais podem dispensar o ciclo completo.

**Passo a passo.** O interlocutor lê contexto do projeto, Git e workflows ativos; confirma entendimento e pergunta apenas sobre lacunas materiais. Escolhe `quick`, `feature` ou `deep`, inicia ou retoma o workflow, conduz ideação quando aplicável e usa `specify-change` na Inception. Salva artefatos, apresenta o gate humano e aguarda aprovação. Depois coordena worktrees, implementação, QA, gate determinístico e revisão em contextos separados. Compara relatos com o contrato e apresenta resultado integrado para aprovação.

**Por que ajuda.** Mantém a intenção do usuário, decisões aceitas e estado persistente juntos. Ajusta o custo do processo ao escopo e coloca critérios antes da implementação.

**Como evita deriva.** Cada etapa usa artefatos aprovados, relatórios estruturados e gates explícitos. Mudança material retorna ao gate humano; alegações de agentes permanecem não verificadas até a checagem determinística.

### `specify-change`

**Quando usar.** Use para transformar uma ideia, bug ou refatoração ainda indefinida em especificação revisável. Também pode encerrar no planejamento, sem iniciar implementação.

**Passo a passo.** Inspecione contexto, contratos, Git e workflows; peça pesquisa delimitada, arquitetura e planejamento quando necessário. Descreva o resultado e resolva dúvidas de comportamento e trade-offs com o usuário. Registre requisitos, bordas, arquitetura, plano de testes e Bolts. Torne aceite observável, defina arquivos-alvo e dependências, salve os artefatos e apresente o pacote para aprovação da Inception.

**Por que ajuda.** Converte intenção em comportamento, limites e evidência verificável antes de mexer em produção.

**Como evita deriva.** Decisões materiais de segurança, compatibilidade, dados e reversibilidade não são assumidas silenciosamente. O contrato aprovado restringe arquivos e critérios; implementação não começa antes do gate.

### `implement-change`

**Quando usar.** Somente depois de aprovados Inception e plano do Bolt atual. A skill coordena Construction; o agente `implementer` escreve o código.

**Passo a passo.** Confirme objetivo, critérios, bordas, dependências, alvos e checks. Crie sandbox registrada e aprovada; despache implementer com contrato e alvos mínimos. Registre etapa, resultado e contexto. Despache QA em novo contexto, sem histórico privado da implementação. Rode o `contract-integration-gate` no sandbox ativo; depois despache reviewer com diff e evidências persistidas. Integre achados e reporte `complete`, `needs-revision` ou `failed`. Apresente diff e evidências ao usuário.

**Por que ajuda.** Divide construção, verificação e revisão em entregas verificáveis, cada uma ligada ao Bolt e ao sandbox correspondente.

**Como evita deriva.** QA parte do contrato, não da narrativa do implementer; gate LLM não substitui gate determinístico. Mudança de escopo retorna ao gate humano. Falhas voltam a um implementer em contexto novo.

### `review-change`

**Quando usar.** Para revisar diff local contra intenção aprovada, contrato e evidências, em contexto independente.

**Passo a passo.** Leia intenção e diff completo. Verifique comportamento, erros, segurança, compatibilidade, escopo e critérios. Separe o que foi observado no código, o que um agente alegou e o que o harness verificou. Relate achados com severidade, localização, reprodução, impacto e correção sugerida; se não houver achados, declare áreas examinadas e limites. Retorne a revisão ao workflow.

**Por que ajuda.** Dá ao resultado uma leitura independente centrada em defeitos concretos e aceite observável.

**Como evita deriva.** A revisão usa contrato e evidência como referência; opinião do reviewer não é gate determinístico nem aprovação humana.

## Fluxo entre contextos e worktrees

O orquestrador mantém a conversa e os gates. Os seis especialistas recebem tarefas delimitadas; implementação, QA e revisão usam contextos novos. Para escrita concorrente, contexto separado não basta: cada worker precisa de worktree/cwd isolado e alvos sem conflito.

```mermaid
flowchart LR
  U[Usuário] --> O[Orchestrator]
  O --> R[Researcher]
  O --> A[Software architect]
  O --> P[Planner]
  R --> O
  A --> O
  P --> O
  O -->|aprovação + contrato| I[Implementer / contexto novo]
  I -->|diff + relato| Q[Quality engineer / contexto novo]
  Q -->|checks + lacunas| G[mya gate determinístico]
  G --> V[Reviewer / contexto novo]
  V --> O
  I -. Bolt aprovado .-> W1[(Worktree do Bolt)]
  Q -. verificação independente .-> W1
  V -. inspeção .-> W1
  O -->|achado| I
  O -->|resultado integrado| U
```

## Os seis agentes e seus limites

As ferramentas da tabela correspondem ao frontmatter do AGY.

| Agente | Ferramentas | Pode fazer | Não pode fazer |
|---|---|---|---|
| `researcher` | `read_file`, `search_web` | Comparar formatos de config e citar evidência para uma pergunta delimitada. | Editar arquivos ou decidir arquitetura/aceite. |
| `software-architect` | `read_file`, `search_web` | Recomendar interface e invariantes proporcionais a uma mudança. | Implementar, agendar Bolts ou assumir resposta a trade-off material. |
| `planner` | `read_file`, `search_web` | Dividir direção aprovada em Bolts, dependências, alvos e aceite. | Alterar requisitos aceitos ou escrever implementação. |
| `implementer` | `read_file`, `edit_file`, `write_file`, `run_command`, `manage_task` | Implementar um Bolt aprovado na worktree atribuída e relatar checks executados. | Expandir escopo, enfraquecer checks ou declarar QA/revisão/aprovação por terceiros. |
| `quality-engineer` | `read_file`, `write_file`, `run_command`, `manage_task` | Executar checks derivados do contrato; adicionar teste focado se necessário e permitido. | Corrigir código de produção ou substituir o contrato por preferências próprias. |
| `reviewer` | `read_file` | Inspecionar diff, avaliar evidências de reprodução e relatar risco/defeito. | Modificar arquivos, atuar como gate determinístico ou aprovar pelo usuário. |

## Assets, runtimes e resolução do CLI

`assets.go` incorpora hooks, regras, skills e agentes canônicos ao binário. A instalação projeta os mesmos conteúdos conforme o runtime.

- **AGY:** instala `plugin.json`, hooks, regras, skills e `agents/*/agent.md` no plugin. O `hooks.json` raiz configura guard para `run_command` e ferramentas de escrita, além de carregamento de contexto na sessão.
- **Codex:** usa `adapters/codex/hooks.json`, combina eventos de hooks, copia regras e skills e projeta cada agente Markdown para TOML. A projeção preserva `name`, `description` e `developer_instructions`; campos AGY `mainAgent` e `tools` não entram no TOML. `plugin.json` é exclusivo da instalação AGY.

Ambas as configurações resolvem o executável em quatro passos: (1) executável `$root/bin/mya`; (2) `go run ./cmd/mya` no checkout que contenha `go.mod` e `cmd/mya`; (3) executável `~/.local/bin/mya`; (4) `mya` encontrado no `PATH`. `$root` vem de `git rev-parse --show-toplevel`, com diretório atual como fallback. Sem resolução, o hook retorna falha não-zero.


### Como usar as ferramentas declaradas

No AGY, `read_file` consulta arquivos e `search_web` busca informação externa. O implementer e o quality-engineer usam `run_command` para executar checks. O reviewer analisa o diff e os resultados fornecidos pelo orquestrador.

No Codex, a projeção define `shell_tool`, `apps`, `plugins` e `request_permissions_tool` como `false` em `[features]` para os quatro papéis de leitura. O sandbox e a política de aprovação vêm da sessão pai. Uma sessão pai com escrita pode permitir alterações por outras ferramentas, como `apply_patch`. O hook PreToolUse carece de identidade confiável por papel e o `session_id` não serve para conceder privilégios. [Configuração de subagentes do Codex](https://learn.chatgpt.com/docs/agent-configuration/subagents#custom-agent-file-schema)

Para isolamento forte, use uma sessão de leitura com aprovação que impeça elevação e restrinja os conectores, inclusive servidores MCP, a operações sem efeitos externos. Confira os controles disponíveis no cliente. Se a sessão pai permitir escrita ou faltar algum controle, registre a limitação e use uma sessão separada de leitura quando disponível. Forneça o diff completo, o estado Git, os trechos de código relacionados e os resultados dos checks no contrato. Se faltar acesso a uma fonte, informe a lacuna no relatório.

### Contrato curto de handoff

Uma atribuição útil inclui objetivo aprovado, contexto mínimo, modo de leitura/escrita, arquivos permitidos, dependências, comandos autorizados, formato do resultado e condição de aceite. Exemplo: “Implemente o Bolt `parser-csv` na worktree indicada; altere somente `internal/parser/csv.go`; preserve o formato de erro existente; rode o check listado; reporte arquivos, comandos, resultado e bloqueios.” Isso permite comparar resultado com uma fronteira explícita.

Cada etapa devolve evidência apropriada ao seu papel: implementer lista o que mudou; QA lista checks executados, saída e lacunas; gate registra verificação determinística ligada ao snapshot; reviewer relata achados concretos. Um `PASS` narrado pelo agente não substitui a execução do gate.

### Worktrees e paralelismo

O dispatch paralelo multi-Bolt só se aplica a itens prontos e disjuntos. O engine calcula ondas a partir de dependências e alvos; trabalhadores recebem `workflow_id`, `bolt_id`, `cwd` e `target` próprios. Se dois Bolts alteram o mesmo arquivo ou caminhos pai/filho, o agendamento os separa. No Codex, escrita paralela requer checkout/worktree distinto por worker; se o runtime não permite fixar cwd/worktree, use uma worktree gerenciada por chat separado ou um implementer ativo. No AGY, a escrita paralela requer Dynamic Workflow com `parallel()` e `workspace="branch"` para cada worker.

Os relatórios da onda são coletados antes da integração. Uma falha pausa a integração da onda; o orquestrador confere cada diff, integra em série e roda gates no snapshot combinado. Contextos independentes ajudam a separar responsabilidades, mas não isolam o filesystem sem checkout distinto.

### Projeção não duplica a fonte canônica

A instalação é uma projeção de assets empacotados. Em AGY, o runtime consome os arquivos Markdown canônicos dos agentes e a metadata `plugin.json`. Em Codex, cada agente recebe arquivo TOML gerado a partir do Markdown: a projeção coloca instruções em `developer_instructions` e omite metadados de ferramenta específicos do AGY. Skills e regras continuam como arquivos de instrução copiados; hooks usam formatos do runtime. Ao atualizar uma função, a fonte canônica é alterada e embutida no binário antes da instalação.

A resolução de CLI é igual nos dois runtimes e prioriza o binário da raiz do checkout. Isso permite que um checkout use a versão local construída; em seguida há fallback para `go run`, binário global e `PATH`. Uma instalação global pode colocar o binário em `~/.local/bin/mya`; o plugin AGY também garante link `bin/mya` para esse binário.

### Tamanho do processo e evidência

O processo deve ser proporcional. Uma mudança trivial não precisa de seis especialistas nem de uma decomposição artificial; uma feature com decisões e arquivos múltiplos se beneficia de Inception, contratos, Bolts e gates. O papel do orquestrador é preservar intenção e obter decisões materiais, não criar cerimônia sem resultado.

Nos contratos, critérios observáveis descrevem uma saída ou condição que pode ser conferida: por exemplo, “entrada vazia retorna erro `ErrEmptyInput`” é verificável; “parser robusto” não define fronteira. Um Bolt delimita dependência e arquivos para reduzir mudanças laterais. A revisão pode então perguntar se o comportamento foi implementado e se a evidência cobre a borda acordada.

O artefato aprovado continua sendo a referência ao longo dos handoffs. Se uma descoberta exigir mudar semântica, aceite, risco, compatibilidade ou escopo, o especialista relata a lacuna em vez de decidir silenciosamente. O orquestrador leva a decisão ao usuário, atualiza especificação/plano e só então retoma o trabalho.

A aprovação humana fecha cada decisão de produto ou entrega prevista pelo workflow. O especialista informa evidência e limites; o usuário mantém autoridade sobre direção e aceite final.
