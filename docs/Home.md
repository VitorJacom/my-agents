# Bem-vindo à Wiki do `my-agents` 🚀

[![Antigravity CLI](https://img.shields.io/badge/Antigravity-CLI_Plugin-blue.svg)](https://github.com/VitorJacom/my-agents)
[![AIDD Manifesto](https://img.shields.io/badge/Methodology-AIDD_Manifesto-success.svg)](AIDD-Manifesto)
[![Governance](https://img.shields.io/badge/Governance-Dual_Gate_&_Anti--Fraud-orange.svg)](AIDD-Manifesto)
[![Wiki Sync](https://img.shields.io/badge/Docs-Wiki_Automated_Sync-blueviolet.svg)](https://github.com/VitorJacom/my-agents/blob/main/.github/workflows/wiki-sync.yml)

Repositório central de padrões de engenharia, governança determinística, guardrails de segurança e automações para agentes de inteligência artificial (**Antigravity CLI / Gemini CLI**).

---

## 🏛️ Os 4 Valores do Manifesto AIDD (*AI-Driven Development*)

O ecossistema `my-agents` é regido pelos 4 valores inegociáveis do **Manifesto AIDD**:

1. **Método sobre o Modelo (*Method over Model*)**: O processo, o sandboxing, as travas de Git e a máquina de estados determinística importam mais do que qual LLM está sendo executado.
2. **Responsabilidade sobre Delegação (*Ownership over Delegation*)**: A IA acelera e gera, mas os contratos determinísticos e você garantem as regras inegociáveis.
3. **Compreensão sobre Aceitação (*Understanding over Acceptance*)**: Não se aceita código por presunção; aceita-se por testes determinísticos executados com evidências irrefutáveis no relatório de entrega (`walkthrough.md`).
4. **Resultado sobre Volume (*Outcome over Output*)**: Gerar milhares de linhas ou queimar tokens desnecessariamente é desperdício; o valor real reside na issue atômica resolvida com suíte 100% verde e zero regressão.

---

## 🤖 Taxonomia dos Subagentes Especializados

Para evitar agentes monolíticos sobrecarregados, o `my-agents` adota uma divisão rigorosa de responsabilidades com permissões confinadas (consulte a matriz completa em [`Subagents`](Subagents)):

| Subagente | Papel e Especialidade | Modo de Operação |
| :--- | :--- | :--- |
| **[`product-owner`](Agent-product-owner)** | Engenharia de requisitos, personas, critérios de aceitação Gherkin e priorização de valor. | Somente Leitura / Planejamento |
| **[`system-architect`](Agent-system-architect)** | Mapeamento de impacto técnico em `src/`, ADRs em [`ARCHITECTURE`](ARCHITECTURE) e decomposição em issues atômicas. | Somente Leitura / Planejamento |
| **[`uiux-designer`](Agent-uiux-designer)** | Hierarquia visual, ergonomia, contraste de luminância monocromático (Value Contrast / WCAG AA) e prova visual headless. | Design Tokens / Auditoria Headless |
| **[`planner`](Agent-planner)** | Triagem técnica de issues, validação de blast radius e criação do `implementation_plan.md` com *Interface Contract*. | Somente Leitura / Triagem |
| **[`qa-engineer`](Agent-qa-engineer)** | Engenharia de testes TDD em `tests/features/` garantindo estado inicial RED (falha determinística antes do código). | Confinado a `tests/features/` |
| **[`coder`](Agent-coder)** | Construção cirúrgica de código de produção em `src/` orientado a contratos, sem permissão de alterar testes. | Confinado a `src/` |
| **[`gatekeeper`](Agent-gatekeeper)** | Auditoria anti-fraude (*Golden Rule* em [`tests/core/`](Test-core)), checagem de integridade de testes, compilação de evidências e abertura de PR. | Auditoria / Git & GitHub CLI |

---

## 🚀 Navegação e Atalhos Rápidos

Explore os módulos e documentações completas do ecossistema:

- 🏁 **[Primeiros Passos](Getting-Started)**: Guia completo de instalação do plugin, configuração no Antigravity CLI e verificação de ambiente.
- 📜 **[Manifesto AIDD](AIDD-Manifesto)**: Princípios fundamentais, ciclo de arquivos efêmeros (`task.md`, `implementation_plan.md`, `walkthrough.md`) e Trava Dupla Anti-Fraude.
- 🏛️ **[Arquitetura do Sistema](System-Architecture)** & **[Especificação & ADRs](ARCHITECTURE)**: Visão estrutural de alto nível, ciclo de vida híbrido, Worktrees, Ondas de Execução e histórico de decisões técnicas.
- 🐝 **[Guia Opcional do `/swarm`](Swarm-Guide)**: Matriz de decisão de orquestração (`invoke_subagent` vs `run_workflow` vs `/swarm`), uso opcional sob demanda humana e política estrita anti-autonomia.
- 🤖 **[Sumário de Subagentes](Subagents)**: Matriz de permissões e **7 páginas dedicadas** detalhando cada persona (`product-owner`, `system-architect`, `uiux-designer`, `planner`, `qa-engineer`, `coder` e `gatekeeper`).
- 🧰 **[Sumário de Skills](Skills-Catalog)**: Índice das **10 habilidades sob demanda** (*Progressive Disclosure*), cada uma com página dedicada na Wiki (`plan-feature`, `issue-pipeline`, `pr`, `ui-ux-design`, `game-dev-patterns` e mais).
- 🛠️ **[Sumário de Scripts](Scripts-Catalog)**: Catálogo dos **21 utilitários e automações** (`hooks`, `pipeline`, `pr-reviewer`, `statusline` e `migrations`) com páginas dedicadas por categoria.
- 🧪 **[Sumário de Testes](Tests-Catalog)**: Mapa completo das **51 suítes determinísticas** (`core`, `governance`, `pipeline`, `wiki`, `ui-ux`, `pr-review` e `statusline`) executadas via `./tests/run.sh`.
- 🎨 **[Catálogo de Telas (Mockups)](mockups/README)**: Especificações vivas (*Mockup-as-Code*) e templates visuais do projeto.
- 🛠️ **[Troubleshooting e FAQ](Troubleshooting)**: Diagnóstico e resolução de problemas comuns de permissão, worktrees, hooks e execução de testes.
