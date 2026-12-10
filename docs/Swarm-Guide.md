# 🐝 Guia Opcional do `/swarm` & Matriz de Decisão de Orquestração

Este guia estabelece o suporte opcional ao recurso nativo `/swarm` do **Antigravity CLI**, define a **matriz de decisão canônica** entre as primitivas de orquestração (`invoke_subagent`, `run_workflow` e `/swarm`) e formaliza a **política estrita anti-autonomia** que protege as esteiras determinísticas do ecossistema `my-agents`.

> [!IMPORTANT]
> O `/swarm` é uma capacidade **estritamente opcional e exploratória**, acionada **exclusivamente por solicitação explícita do usuário** (`human_explicit_only`). As esteiras oficiais do `my-agents` continuam operando sob governança determinística com [`invoke_subagent`](Subagents) e `run_workflow`.

---

## 🧭 1. Matriz de Decisão Canônica de Orquestração

No ecossistema **Antigravity CLI + `my-agents`**, existem três primitivas distintas de orquestração multiagente (`OrchestrationPrimitive`). A escolha correta depende do nível de determinismo exigido (`strict` vs `exploratory`) e de quem controla o gatilho (`skill_controlled` vs `human_explicit_only`):

| Primitiva (`primitive`) | Determinismo (`determinism`) | Gatilho (`trigger`) | Caso de Uso Primário (`primary_use_case`) |
| :--- | :--- | :--- | :--- |
| `invoke_subagent` | `strict` (Determinístico) | `skill_controlled` | Delegação pontual ou por papéis especializados (`product-owner`, `system-architect`, `planner`, `qa-engineer`, `coder`, `gatekeeper`) dentro de máquinas de estado auditáveis, com permissões confinadas e isolamento de worktree. |
| `run_workflow` | `strict` (Determinístico) | `skill_controlled` | Orquestração programática em Python (`fan-out`, pipelines em estágios, agregação e cross-check sobre muitos arquivos, módulos ou ângulos de revisão) quando a própria lógica de coordenação precisa ser código versionável e repetível. |
| `/swarm` | `exploratory` (Exploratório) | `human_explicit_only` | Colaboração aberta em quadro compartilhado (*message board*) sob demanda explícita do desenvolvedor para brainstorming, investigação livre multi-perspectiva ou prototipação não-determinística fora das esteiras formais. |

### Fluxo Rápido de Escolha

```mermaid
flowchart TD
    START["Nova Demanda Multiagente"] --> Q1{"O usuário invocou<br/>/swarm explicitamente?"}
    Q1 -- "Sim (Exploração Livre)" --> SWARM["/swarm<br/>determinism: exploratory<br/>trigger: human_explicit_only"]
    Q1 -- "Não (Fluxo Controlado por Skill)" --> Q2{"A coordenação exige<br/>fan-out/pipeline em código<br/>sobre muitos itens?"}
    Q2 -- "Sim" --> WORKFLOW["run_workflow<br/>determinism: strict<br/>trigger: skill_controlled"]
    Q2 -- "Não" --> SUBAGENT["invoke_subagent<br/>determinism: strict<br/>trigger: skill_controlled"]

    style SWARM fill:#451a03,stroke:#f59e0b,stroke-width:2px,color:#fef3c7
    style WORKFLOW fill:#1e1b4b,stroke:#818cf8,stroke-width:2px,color:#ede9fe
    style SUBAGENT fill:#022c22,stroke:#10b981,stroke-width:2px,color:#dcfce7
```

---

## 🛠️ 2. Cenários de Uso Opcional do `/swarm` (Acionados pelo Usuário)

O `/swarm` nativo é útil quando o desenvolvedor deseja coordenação emergente em um quadro compartilhado onde múltiplos workers trocam mensagens entre si sem um grafo rígido pré-programado. Exemplos legítimos — sempre iniciados manualmente pelo humano:

1. **Exploração Arquitetural e Brainstorming**: Comparar abordagens técnicas concorrentes antes de formalizar um planejamento em [`plan-feature`](Skill-plan-feature).
2. **Investigação Aberta de Incidentes**: Despachar especialistas temporários para investigar hipóteses distintas em paralelo (logs, performance, dependências) compartilhando achados no board.
3. **Prototipação Experimental Livre**: Testar spikes exploratórios em workspaces isolados (`workspace: "share"` ou `"branch"`) antes de abrir issues atômicas no backlog.

### Boas Práticas ao Usar `/swarm` Manualmente
- **Isolamento de Escrita**: Sempre que múltiplos workers editarem arquivos simultaneamente, utilize `workspace: "share"` ou `"branch"` para evitar colisões na working tree.
- **Encerramento Limpo**: Ao finalizar a sessão exploratória, integre os resultados desejados antes de encerrar workers com `kill`, pois o encerramento remove o workspace isolado do worker.
- **Promoção para o Fluxo AIDD**: Após concluir a exploração, formalize requisitos e entregas através das esteiras determinísticas ([`plan-feature`](Skill-plan-feature) e [`issue-pipeline`](Skill-issue-pipeline)), garantindo TDD, cobertura >= 85% e auditoria do `gatekeeper`.

---

## 🚫 3. Política Estrita Anti-Autonomia (`SwarmAutonomyPolicy`)

Para preservar os 4 valores do [`AIDD-Manifesto`](AIDD-Manifesto) (**Método sobre o Modelo**, **Responsabilidade sobre Delegação**, **Compreensão sobre Aceitação** e **Resultado sobre Volume**), vigora a seguinte política inegociável:

> [!CAUTION]
> **Proibição de Invocação Autônoma (`allowed_in_deterministic_skills: false`)**:
> É **estritamente proibido** que qualquer agente ou skill determinística do `my-agents` invoque, inicialize ou inspecione `/swarm` de forma autônoma (sem comando explícito `/swarm` do usuário).

### Skills Determinísticas Protegidas

As seguintes skills centrais de engenharia **nunca** devem conter instruções de invocação autônoma de `/swarm`:

- `skills/issue-pipeline/SKILL.md` ([`Skill-issue-pipeline`](Skill-issue-pipeline)) — utiliza exclusivamente `invoke_subagent` (e worktrees isoladas no Modo Maestro) para execução TDD e Merge Queue.
- `skills/plan-feature/SKILL.md` ([`Skill-plan-feature`](Skill-plan-feature)) — utiliza exclusivamente `invoke_subagent` no modelo Elephant-Goldfish com gate humano obrigatório.
- `skills/pr/SKILL.md` ([`Skill-pr`](Skill-pr)) — utiliza fluxo determinístico em 5 fases com auditoria da Golden Rule e gate humano obrigatório.

### Por que a Invocação Autônoma é Vedada?
1. **Determinismo e Auditabilidade**: Esteiras formais dependem de transições de estado rastreáveis (`task.md`, `implementation_plan.md`, `walkthrough.md`) e contratos congelados.
2. **Confinamento de Permissões e Worktrees**: O Modo Maestro em [`System-Architecture`](System-Architecture) garante isolamento físico por worktree e locks atômicos sem sobreposição de `Target Files`.
3. **Eficiência de Contexto (*Zero Token Waste*)**: Spawns livres em quadro compartilhado podem multiplicar consumo de tokens sem ganho determinístico em tarefas já especificadas.

---

## 🧪 4. Validação Determinística e Governança Contínua

A conformidade desta política é verificada automaticamente pela suíte de governança [`Test-governance`](Test-governance) em `tests/features/governance/test_swarm_policy.sh`:

```bash
bash tests/features/governance/test_swarm_policy.sh
```

Em caso de ausência da matriz de decisão em `docs/Swarm-Guide.md`, omissão das skills determinísticas na política ou detecção de qualquer instrução de invocação autônoma de `/swarm` nas skills protegidas, a suíte falha imediatamente (fail-fast) reportando `AUTONOMOUS_SWARM_VIOLATION` com `exit code 1`.

---

## 🔗 Referências Relacionadas

- [🏠 Início da Wiki](Home)
- [🏛️ Arquitetura do Sistema & Modo Maestro](System-Architecture)
- [📜 Manifesto AIDD](AIDD-Manifesto)
- [🤖 Catálogo de Subagentes](Subagents)
- [🧰 Catálogo de Skills](Skills-Catalog)
