# my-agents (`mya`)

[![CI](https://github.com/VitorJacom/my-agents/actions/workflows/ci.yml/badge.svg)](https://github.com/VitorJacom/my-agents/actions/workflows/ci.yml)
[![CLI Install Smoke](https://github.com/VitorJacom/my-agents/actions/workflows/cli-install-smoke.yml/badge.svg)](https://github.com/VitorJacom/my-agents/actions/workflows/cli-install-smoke.yml)
[![Release](https://github.com/VitorJacom/my-agents/actions/workflows/release-mya.yml/badge.svg)](https://github.com/VitorJacom/my-agents/actions/workflows/release-mya.yml)
[![Go 1.22+](https://img.shields.io/badge/Go-%3E%3D%201.22-00ADD8?logo=go)](go.mod)
[![MIT License](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**Engenharia de software guiada por agentes, com isolamento e evidência verificável.** O `my-agents` adapta o AWS AI-DLC para desenvolvimento solo com skills e agentes especialistas em contextos separados. O harness `mya`, escrito em Go e sem dependências externas, aplica invariantes por código de saída e mantém o estado do workflow local.

Funciona com **OpenAI Codex CLI** e **Antigravity (AGY)**. A metodologia organiza mudanças em cinco fases; o CLI reforça limites de escopo, integridade dos testes, execução de verificações e integração de worktrees.

![Sessão real do Codex CLI com hooks mya, sandbox em worktree, gate e verify](docs/assets/demo.gif)

## Por que skills e harness?

Prompts orientam o trabalho, mas não são uma barreira determinística. Guardrails bloqueiam operações perigosas, mas não organizam a engenharia nem separam implementação, QA e revisão. O projeto combina as duas camadas: skills definem um processo enxuto; `mya` verifica invariantes por mecanismos executáveis.

| Necessidade | Só prompt | Só guardrail | my-agents: Skills + `mya` |
| :--- | :--- | :--- | :--- |
| Requisito ambíguo | Depende da disciplina do agente | Não cobre especificação | `specify-change` estrutura requisitos, casos de borda e Bolts antes da implementação |
| Auto-revisão | O mesmo contexto pode escrever e aprovar | Não cobre viés de revisão | Implementação, QA e revisão usam papéis e contextos separados |
| Teste alterado para passar | Instrução pode ser ignorada | Depende de regra textual | Golden Rule bloqueia alterações protegidas, com bypass explícito para refatoração intencional |
| Ação destrutiva | Exige inspeção manual | Pode bloquear comandos perigosos | `mya guard` avalia chamadas de ferramenta antes da execução |
| Resultado de teste alegado | Conferência manual | Não executa a suíte | `mya gate` executa verificações reais e registra evidências locais |

## AI-DLC adaptado: cinco fases

O AI-DLC usa ciclos curtos chamados **Bolts**. Aqui, o trabalho passa por cinco fases e pode ser dimensionado conforme o risco e o tamanho da mudança.

| Fase | Trabalho | Apoio do projeto |
| :--- | :--- | :--- |
| **1. Initialization** | Ler contexto, estado Git e workflows ativos | `mya context` fornece contexto vivo; o workflow registra estado inicial |
| **2. Ideation** *(opcional)* | Pesquisar alternativas e explicitar trade-offs | `researcher` e `software-architect` apoiam decisões antes da especificação |
| **3. Inception** | Definir requisitos, bordas, arquitetura, plano de testes e Bolts | `specify-change` produz artefatos versionáveis; gates humanos controlam a transição |
| **4. Construction** | Implementar Bolts em worktrees isoladas e verificar cada resultado | `implement-change`, `mya sandbox`, `mya guard` e `mya gate` sustentam execução e QA |
| **5. Operation** | Revisar o diff, evidências e riscos para decidir a entrega | `review-change` prepara a decisão; merge, PR e deploy seguem sob comando humano |

Nos escopos `quick` e `feature` sem Ideation, o modo `--two-decisions` vem ativado por padrão (`mya workflow start --scope quick --intent "resultado desejado"`): aprove o plano completo em Inception e, após revisão e resumo, o resultado verificado no sandbox. Sem `--runtime` e `MYA_RUNTIME`, `mya workflow start` detecta automaticamente os runtimes Codex e AGY (`ANTIGRAVITY_*` / `AGY_*`). Para desativar o modo, use `--two-decisions=false` ou defina `runtime_defaults.<runtime>.two_decisions: false` em `~/.config/mya/config.json`.

Em `--two-decisions`, ajustes de escopo no meio da execução com `amend-targets --comment` não bloqueiam o fluxo e expõem os arquivos adicionados e os motivos em `workflow status`, na revisão e no gate final de Operation. Demais alterações no plano ou no resultado exigem nova aprovação; com `--two-decisions=false` (ou em `deep` / com Ideation), valem os gates habituais.

A camada semântica mantém as instruções curtas e construtivas. A camada determinística em Go aplica os limites observáveis: estado de workflow, escopo das worktrees, comandos autorizados, Golden Rule e gates.

```mermaid
flowchart LR
    subgraph S["Skills e papéis especialistas"]
        A["Initialization e Ideation"] --> B["Inception: especificar e planejar Bolts"]
        B --> C["Construction: implementar e verificar"]
        C --> D["Operation: revisar evidências e diff"]
    end
    subgraph H["Harness determinístico mya"]
        W["workflow: estado e aprovações"]
        G["guard: hooks, escopo e Golden Rule"]
        T["gate: testes e higiene"]
        I["sandbox: worktrees e integração"]
    end
    A -. contexto .-> W
    B -. artefatos .-> W
    C -. limites .-> G
    C -. isolamento .-> I
    D -. evidências .-> T
```

## Paralelismo em 2 níveis e integração segura

O workflow oferece dois modos complementares de paralelismo, sempre com atenção aos caminhos que cada tarefa pode alterar.

- **Entre workflows:** workflows independentes podem avançar em terminais diferentes, como desenvolvedores em paralelo no mesmo repositório. `OverlappingWorkflowTargets` identifica alvos sobrepostos entre workflows ativos e fornece avisos para coordenar o trabalho.
- **Dentro de um workflow:** `BuildExecutionWaves` agrupa Bolts independentes em waves e serializa dependências ou alvos conflitantes. Cada worker recebe isolamento de escrita por workflow, Bolt, diretório e alvo.
- **Integração serial** com `mya sandbox integrate --base main --target integration <sandbox>` usa `main` como base e reúne as mudanças em `sandbox/integration`. A aprovação de Operation usa o SHA revisado nesse sandbox. O guard bloqueia o fast-forward enquanto houver workflows ativos e indica como retomá-los. Após o encerramento de todos, o merge exige autorização explícita e conferência do SHA, das edições locais e da ancestralidade.

`ErrIntegrationStaleBase` indica uma base desatualizada. `ErrIntegrationConflict` identifica conflitos que precisam de resolução antes de prosseguir. Consulte [workflow e integração](docs/workflow.md) para estados, contratos e comandos.

## Adoção progressiva

### Nível 1: guardrails em 30 segundos, em múltiplas stacks

Requer Go `>= 1.22` e Git. O binário incorpora os assets necessários; o detector reconhece manifests de sete ecossistemas: Go, Node.js, Python, Rust, Java, .NET e Godot. Ferramentas MCP que não escrevem arquivos passam pelos hooks como pass-through.

```bash
go install github.com/VitorJacom/my-agents/cmd/mya@latest
mya install --runtime codex
# ou: mya install --runtime agy
cd /caminho/do/seu/repositorio
mya init
```

A instalação registra hooks e assets do runtime e memoriza os runtimes configurados em `~/.config/mya/install.json`. Nas atualizações seguintes, execute `mya install` sem `--runtime`. Sem configuração salva, o comando detecta `~/.gemini` e o diretório do Codex. Em seguida, `mya init` cria a política local inicial.

No Codex, o destino segue a ordem `--target`, `CODEX_HOME` e `~/.codex`. A instalação mantém a cópia em `rules/AGENTS.md` e atualiza apenas o bloco entre `<!-- mya:begin -->` e `<!-- mya:end -->` no `AGENTS.md` da raiz. Um `AGENTS.override.md`, marcadores ambíguos ou links simbólicos nas regras interrompem a instalação.

No AGY, o plugin global recebe `rules/AGENTS.md`. Para um workspace, use `mya install --runtime agy --target .agents` para projetar as regras em `.agents/rules/my-agents.md` com `trigger: always_on`. A reinstalação preserva hooks de terceiros nos dois runtimes.

Use `--binary CAMINHO` para indicar um arquivo executável. O instalador valida esse caminho antes de alterar arquivos ou remover duplicatas, inclusive com `--dry-run`. Erros de instalação retornam código diferente de zero, também com `--json`.

`mya doctor` verifica os eventos, handlers, executáveis e regras de AGY e Codex separadamente. Use `--json` para consultar os resultados em `checks`. Um cliente ausente é opcional. Uma instalação parcial ou inválida retorna código 1. A inspeção lê a configuração local sem executar hooks. A confirmação de uso pelo cliente exige evidência de uma sessão real.

### Nível 2: metodologia completa para mudanças maiores

Use `orchestrate-development` para coordenar o ciclo e `specify-change`, `implement-change` e `review-change` nas fases apropriadas. O workflow persiste estado e artefatos localmente; Bolts podem ser implementados e verificados em worktrees isoladas, com QA e revisão em contextos próprios.

## Como o repositório prova a própria qualidade

Os mecanismos abaixo tornam a qualidade e a compatibilidade inspecionáveis no próprio código-fonte.

| Evidência | Caminho | O que demonstra |
| :--- | :--- | :--- |
| CI, instalação e releases | [`.github/workflows/`](.github/workflows/) (`ci.yml`, `cli-install-smoke.yml`, `release-mya.yml`) | Vet, suíte, demo, smoke dos CLIs e artefatos de release com checksums |
| Limites arquiteturais e testes | [`arch_test.go`](arch_test.go), [`internal/`](internal/) (`*_test.go`) | Restrições entre pacotes e testes unitários/integrados do harness |
| Contratos dos hooks | [`cmd/mya/e2e_*_test.go`](cmd/mya/), [`hooks_integration_test.go`](cmd/mya/hooks_integration_test.go) | Comportamento ponta a ponta e integração com os runtimes |
| Entradas representativas | [`internal/adapter/testdata/`](internal/adapter/testdata/) | Fixtures seguras, perigosas, de sessão e de pass-through MCP |
| Dependências de runtime | [`go.mod`](go.mod) | Módulo Go sem dependências externas |
| Gate local de push | [`.githooks/pre-push`](.githooks/pre-push) | Verificação opcional de evidências E2E locais |
| Verificação reproduzível | [`Makefile`](Makefile), `mya verify` | Comandos documentados de teste, demo e cenários determinísticos |
| E2E live | [`docs/testing/live-cli-plan-usage.md`](docs/testing/live-cli-plan-usage.md) | Perfis locais autenticados, escopo e política de evidência |
| Desktop | [`docs/testing/desktop-local.md`](docs/testing/desktop-local.md) | Sessões descartáveis no Codex desktop e no Antigravity |

## Verificar localmente

A demo e a suíte não precisam de API keys nem de acesso à rede depois de obter o código e as ferramentas Go.

```bash
git clone https://github.com/VitorJacom/my-agents.git
cd my-agents
make demo
make test
make install   # compila bin/mya e atualiza ~/.local/bin/mya + runtimes configurados/detectados (alias: make update)
```

`make demo` compila `mya` e executa cenários em um repositório Git temporário. `make test` roda `go test -race` em `./...` e aplica o gate de cobertura agregada de pelo menos 85% em `internal/`. Para instalar ou atualizar o binário global e os assets dos runtimes a partir de um checkout local sem repetir `--runtime`, use `make install` ou `make update` (ou `make install RUNTIME=codex` / `RUNTIME=agy` para fixar um runtime específico).

Exemplo de entrada via stdin para o guard do Codex:

```bash
printf '%s\n' '{"tool_name":"Bash","tool_input":{"command":"git push --force origin main"}}' \
  | ./bin/mya guard --runtime codex
# decisão block; código de saída 2
```

Para conferir alterações nos testes protegidos contra uma base Git:

```bash
./bin/mya guard --golden-rule --repo . --base origin/main
```

## Releases e verificação de checksums

Releases versionadas publicam binários e `checksums.txt`. Depois de baixar o manifesto e o binário correspondente, execute a verificação no diretório dos arquivos:

```bash
sha256sum -c checksums.txt
```

A workflow de release também valida os checksums gerados antes da publicação. Consulte [release-mya.yml](.github/workflows/release-mya.yml) para a matriz de builds e detalhes do processo.

## Configuração por repositório (`.mya.json`)

`mya init` cria a configuração local. Os campos suportados permitem ajustar aprovação, proteção de testes, comandos e auditoria:

```json
{
  "approval_mode": "terminal",
  "protected_tests": ["**/*.test.ts", "**/*.spec.ts", "tests/**/test_*.py", "internal/**/*_test.go"],
  "allowed_commands": [],
  "auto_detect_commands": true,
  "audit_log": false,
  "disable_golden_rule": false
}
```

| Campo | Uso |
| :--- | :--- |
| `approval_mode` | `terminal` ou `chat`; define onde aprovações humanas do workflow são aceitas. |
| `protected_tests` | Padrões de arquivos protegidos pela Golden Rule. O bypass intencional usa `MYA_ALLOW_TEST_EDIT=1`. |
| `allowed_commands` | Executáveis autorizados nas verificações de comando do projeto. Gerencie entradas com `mya allow-cmd`. |
| `auto_detect_commands` | Detecta comandos de toolchains a partir de manifests conhecidos; padrão `true`. |
| `audit_log` | Controla a auditoria local e global para este projeto. Se omitido, vale a preferência global, desligada por padrão. |
| `disable_golden_rule` | Desativa a Golden Rule para o projeto quando `true`. |

## Privacidade em AGY e Codex

O workflow mantém o estado, as decisões e as evidências necessárias para retomar a execução. O guard aplica as mesmas regras com os diagnósticos opcionais desligados. Auditoria, trace e métricas exigem escolhas independentes para limitar a exposição de comandos, caminhos e dados de conversas.

Use `mya audit status --repo .` para consultar a configuração efetiva. Ative a auditoria com `mya audit on` e desative com `mya audit off`. A opção `audit_log` do projeto prevalece sobre a global e `MYA_AUDIT=1` ou `0` tem prioridade sobre ambas. Para trace, use `--dev-mode` ou `MYA_DEV_MODE=1`. Para métricas de agentes, informe `--agents` e `--brain-dir` ou defina `MYA_BRAIN_DIR`. O comando `mya verify --metrics` usa uma transcrição sintética.

Use `mya metrics --workflow ID --repo .` para consultar tempos, decisões, devoluções e achados a partir dos eventos locais. Acrescente `--json` para obter dados estruturados. Para incluir rótulos, indique `--audit` e `--labels` juntos. Para incluir tokens de AGY ou Codex, passe `--token-map` com os vínculos entre contextos do workflow e transcrições.

As métricas opcionais ajudam quem desenvolve o mya a reproduzir erros, identificar bloqueios indevidos e entender onde o fluxo gera retrabalho. A consulta ocorre sob demanda e os dados permanecem no seu computador. Você decide se quer compartilhar um relatório e pode revisar o conteúdo antes de enviá-lo.

Consulte os locais, a retenção e os comandos de limpeza no [guia de guardrails e auditoria](docs/guardrails-and-audit.md).

## CLI: comandos visíveis e operacionais

`mya --help` apresenta a interface principal. Alguns comandos são operacionais e não aparecem no help geral, mas podem ser chamados diretamente.

| Comando | Disponibilidade | Função |
| :--- | :--- | :--- |
| `mya guard` | Visível | Avalia chamadas de ferramentas, políticas e Golden Rule. |
| `mya gate` | Visível | Executa verificações de integração, testes e higiene. |
| `mya sandbox create` / `list` / `clean` / `sync` / `integrate` | Visível | Cria, lista, limpa, sincroniza com a base e integra worktrees de Bolts. |
| `mya context` | Visível | Carrega contexto local para o início de sessão; omite `PROJECT_CONTEXT.md` em eventos SessionStart de resume/compact (ou `MYA_SESSION_SOURCE=resume|compact`) e limita a saída de `git status` a 20 linhas. |
| `mya validate-interface-contract` | Visível | Valida o contrato de interface do projeto. |
| `mya install` / `mya init` | Visível | Instala assets no runtime e inicializa política do repositório. |
| `mya verify` | Visível | Executa verificações e cenários locais do harness. |
| `mya trace` / `mya metrics` | Visível | Consulta trace de desenvolvimento e métricas locais. |
| `mya version` | Visível | Exibe a versão do binário. |
| `mya workflow` | Operacional | Gerencia estado, ownership e artefatos do workflow local. |
| `mya approve` | Operacional | Registra uma aprovação humana do workflow. |
| `mya audit` | Operacional | Consulta auditoria FIFO versionada e relatórios locais/globais. |
| `mya allow-cmd` | Operacional | Adiciona um executável permitido em `.mya.json` na raiz do repo (com lock). |

## Escopo e limitações conhecidas

- `mya` aplica invariantes estruturais e operacionais; não substitui testes de domínio, critérios de aceitação nem revisão especializada do comportamento do produto.
- A extração automática de cobertura é específica para Go. Outras stacks podem executar a verificação real com `--test-cmd '<comando>'`; nesse caso, o resultado de cobertura é `null`.
- `make e2e-live` é local e opcional. Ele usa CLIs autenticados na máquina para executar perfis live; não faz parte de `make test` nem representa comportamento de agente em CI.
- `make e2e-live PROFILE=runtime-hooks` verifica regras, contexto e bloqueios nos CLIs. `make e2e-live PROFILE=agent-workflow` verifica delegação e o gate humano de Inception. Para conferir o uso pelo aplicativo, siga o [protocolo desktop](docs/testing/desktop-local.md) e registre o resultado de cada cliente separadamente.
- Hooks do Codex cobrem chamadas `Bash` e ferramentas de escrita `apply_patch`, `Edit`, `Write`, `NotebookEdit` e `MultiEdit`. Os hooks AGY também declaram ferramentas de escrita suportadas pelo runtime.

## Documentação aprofundada e comunidade

- [Skills e agentes](docs/skills-and-agents.md) — responsabilidades, handoffs e uso dos papéis especialistas.
- [Workflow e integração](docs/workflow.md) — fases, paralelismo, gates e integração de sandboxes.
- [Guardrails e auditoria](docs/guardrails-and-audit.md) — regras, detecção multi-stack e logs de decisão.
- [Uso de planos nos testes live](docs/testing/live-cli-plan-usage.md) — perfis autenticados, evidências e limites dos testes E2E.
- [Contribuindo](CONTRIBUTING.md) — desenvolvimento e validação do projeto.
- [Licença MIT](LICENSE) — termos de uso e redistribuição.
