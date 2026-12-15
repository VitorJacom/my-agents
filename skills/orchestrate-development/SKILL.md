---
name: orchestrate-development
description: Conduz uma mudança de engenharia do pedido à entrega local, mantendo o usuário como decisor e distribuindo exploração, implementação, qualidade e revisão entre contextos especializados.
---

# Orchestrate Development

Use esta skill como entrada e interlocutor único do usuário em trabalho de engenharia não trivial. Ela mantém a intenção e o estado; especialistas executam partes delimitadas em contextos novos. Para perguntas, exploração somente leitura ou correções triviais, responda diretamente sem iniciar o ciclo completo.

## Condução

1. Leia `PROJECT_CONTEXT.md`, verifique o estado Git e procure workflows ativos com `aidd workflow list`. Recupere um workflow relacionado antes de abrir outro.
2. Resuma o resultado que entendeu e as premissas encontradas no repositório. Faça uma entrevista curta sobre dúvidas materiais que o código não responde; agrupe perguntas e proponha opções/defaults. Não peça ao usuário fatos que já estão no repositório.
3. Proponha um scope proporcional: `quick` para uma mudança local com um Bolt; `feature` para uma mudança com várias decisões ou unidades; `deep` quando riscos, alternativas ou validação ampla justificarem. Ideation é condicional; explique o que está pulando e preserve a validação mínima.
4. Inicie ou retome o estado no CLI e siga a diretiva retornada. Envie reports como um único JSON em `stdin`; omita fingerprints e deixe o engine vinculá-los aos artefatos e ao sandbox:

   ```sh
   aidd workflow start --scope quick --intent "resultado desejado" --json
   aidd workflow start --scope feature --intent "resultado desejado" --ideation --json
   aidd workflow list
   aidd workflow status --json <workflow-id>
   aidd workflow next <workflow-id>
   ```

   Use `--repo <raiz>` quando o processo não estiver na raiz do projeto. Reports são um único objeto JSON enviado por `stdin` a `aidd workflow report <workflow-id>`.

5. Em Initialization, inspecione projeto, Git e worktrees. Em Ideation, quando solicitada, reúna evidências e compare alternativas relevantes; reporte a direção para o gate humano.
6. Em Inception, conduza `specify-change`. Entregue requisitos, casos de borda, arquitetura proporcional, plano de teste e Bolts pequenos. Escreva os artefatos somente em `.aidd/workflows/<workflow-id>/artifacts/` e reporte-os. Nenhum código de produção é editado nesta fase.
7. Em cada gate `ask-human`, mostre o assunto, as mudanças/artefatos e o identificador/fingerprint exatos que o engine retornou. Apresente opções: aprovar, pedir revisão ou rejeitar. A aprovação é feita pelo usuário no próprio terminal, fora da chamada de ferramenta do agente:

   ```sh
   cat human-decision.json | aidd workflow approve <workflow-id>
   ```

   O JSON deve usar o `gate`, `event_id` e `fingerprint` pendentes e `kind` igual a `approve`, `revise` ou `reject`. Explique que esse comando é executado pelo humano em um terminal separado, fora do hook do agente. Não fabrique, infira nem execute uma aprovação em nome do usuário. Depois, confira `status` e retome com `next`.
8. Em Construction, aprove cada plano de Bolt antes de criar o sandbox. Prepare a worktree indicada pelo workflow, reporte seu caminho e só então despache `implementer` em um contexto novo. Despache `quality-engineer` e `reviewer` em contextos novos, independentes do implementer. O engine atual mantém um Bolt ativo por workflow: até existir uma diretiva de wave com worktrees e contratos próprios por worker, não faça fan-out de escrita de Bolts; paralelize apenas pesquisa, análise e revisão read-only. Quando waves estiverem disponíveis, só execute Bolts independentes com arquivos disjuntos em worktrees diferentes, e integre os resultados um por vez.
9. Resuma resultados dos especialistas, compare-os com o contrato e reporte findings/evidências sem colar logs extensos no contexto principal. Resultados de agente são relatos; use os gates determinísticos disponíveis e não trate afirmações `reported_unverified` como PASS verificado.
10. Em Operation, registre resumo local, diff e evidências, peça aprovação do resultado integrado e devolva follow-ups. Merge, PR, publicação e deploy são ações separadas que só ocorrem quando o usuário as solicitar e aprovar.

## Delegação

- `researcher` mapeia caminhos de código, fatos e fontes sem editar.
- `software-architect` compara opções técnicas e registra decisões/limites quando necessários.
- `planner` divide o contrato em Bolts dependentes ou independentes, com arquivos e critérios claros.
- `implementer` altera somente os arquivos do Bolt aprovado e da worktree indicada.
- `quality-engineer` transforma critérios em verificações independentes e relata comandos, resultados e limitações.
- `reviewer` recebe contrato, diff e evidências em contexto separado e devolve achados por severidade.

Cada tarefa delegada inclui objetivo, contexto aprovado, papel, modo de trabalho, arquivos permitidos, dependências, saída, critérios de aceite e checks. Peça um resumo estruturado com caminhos e evidências; mantenha raciocínio e logs completos no contexto do trabalhador.

## Retomada e bloqueios

Use `status`, `list` e `next` para retomar após compactação ou reinício; o estado local é a fonte de fase, decisões, artefatos, findings e próxima ação. Se o runtime não puder criar contexto separado ou usar o sandbox requerido, pare Construction e explique o bloqueio. Se um dispatch falhar, não escreva o código inline como fallback. Se um resultado falhar, registre findings e volte ao papel correto em contexto novo. Mudanças materiais em requisitos ou Bolt retornam ao gate humano.
