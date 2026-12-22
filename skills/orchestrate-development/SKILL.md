---
name: orchestrate-development
description: Conduz uma mudança de engenharia do pedido à entrega local, mantendo o usuário como decisor e distribuindo exploração, implementação, qualidade e revisão entre contextos especializados.
---

# Orchestrate Development

Use esta skill como entrada e interlocutor único do usuário em trabalho de engenharia não trivial. Ela mantém a intenção e o estado; especialistas executam partes delimitadas em contextos novos. Para perguntas, exploração somente leitura ou correções triviais, responda diretamente sem iniciar o ciclo completo.

## Seleção do CLI

Antes da primeira chamada ao CLI, selecione o prefixo e use-o explicitamente em cada comando desta skill, inclusive `list`, `start`, `status`, `next`, `report`, `cancel`, `amend-targets` e `approve`. Não dependa de alias ou função definidos em outro bloco de shell:

- No checkout `my-agents`, use `./bin/mya` se estiver disponível; caso contrário, execute `go run ./cmd/mya` a partir da raiz do checkout.
- Em projetos consumidores sem a fonte do harness (`go.mod` e `cmd/mya`), use `mya` encontrado no `PATH`.

Nos exemplos, `{CLI}` representa o prefixo literal selecionado: substitua-o em cada comando por `./bin/mya`, `go run ./cmd/mya` ou `mya`, conforme o projeto. Execute os comandos a partir da raiz correspondente; use `--repo <raiz>` quando o processo não estiver nela.

## Condução

1. Leia `PROJECT_CONTEXT.md`, verifique o estado Git e procure workflows ativos com `{CLI} workflow list`. Recupere um workflow relacionado antes de abrir outro.
2. Resuma o resultado que entendeu e as premissas encontradas no repositório. Faça uma entrevista curta sobre dúvidas materiais que o código não responde; agrupe perguntas e proponha opções/defaults. Não peça ao usuário fatos que já estão no repositório.
3. Proponha um scope proporcional: `quick` para uma mudança local com um Bolt; `feature` para uma mudança com várias decisões ou unidades; `deep` quando riscos, alternativas ou validação ampla justificarem. Ideation é condicional; explique o que está pulando e preserve a validação mínima.
4. Inicie ou retome o estado com o prefixo `{CLI}` selecionado acima e siga a diretiva retornada. Envie reports como um único JSON em `stdin`; omita fingerprints e deixe o engine vinculá-los aos artefatos e ao sandbox:

   ```sh
   {CLI} workflow start --scope quick --intent "resultado desejado" --json
   {CLI} workflow start --scope feature --intent "resultado desejado" --ideation --json
   {CLI} workflow list
   {CLI} workflow status --json <workflow-id>
   {CLI} workflow next <workflow-id>
   {CLI} workflow cancel <workflow-id>
   {CLI} workflow amend-targets <workflow-id> --bolt <bolt-id> --targets a,b
   {CLI} audit status|summary|tail|export
   {CLI} allow-cmd <bin>
   ```

   Reports são um único objeto JSON enviado por `stdin` a `{CLI} workflow report <workflow-id>`. Use `{CLI} audit status|summary|tail|export` para inspecionar decisões de guard/gate e `{CLI} allow-cmd <bin>` para liberar ferramentas validadas do projeto em `.mya.json`.

5. Em Initialization, inspecione projeto, Git e worktrees. Em Ideation, quando solicitada, reúna evidências e compare alternativas relevantes; reporte a direção para o gate humano.
6. Em Inception, conduza `specify-change`. Entregue requisitos, casos de borda, arquitetura proporcional, plano de teste e Bolts pequenos. Escreva os artefatos somente em `.mya/workflows/<workflow-id>/artifacts/` e reporte-os. Nenhum código de produção é editado nesta fase.
7. Em cada gate `ask-human`, **nunca** peça aprovação vaga ("você aprova?") nem mande o usuário caçar arquivos ou revisar diffs brutos. Apresente direto no chat um resumo autocontido e curto:
   - **O que muda e por quê** (em 2–3 frases, sem repetir o que já foi decidido no planejamento);
   - **Arquivos tocados** e **evidências já validadas** pelos gates determinísticos;
   - **Riscos ou decisões abertas** que realmente exigem julgamento humano.

   Se o repositório usa `"approval_mode": "chat"` em `.mya.json`, assim que o usuário confirmar no chat, o orquestrador registra `{CLI} approve --yes` (ou `{CLI} approve --revise`/`{CLI} approve --reject`) diretamente. No modo estrito `"terminal"`, o usuário executa `{CLI} approve --yes` no terminal dele. Nunca aprove sem confirmação explícita do usuário. Depois, confira com `{CLI} workflow status` e retome com `{CLI} workflow next`.
8. Em Construction, aprove cada plano de Bolt antes de criar o sandbox. Prepare a worktree indicada pelo workflow, reporte seu caminho e só então despache `implementer` em um contexto novo. Despache `quality-engineer` e `reviewer` em contextos novos, independentes do implementer. Quando `execution_waves` retornar múltiplos Bolts disjuntos na mesma wave, o engine suporta dispatch paralelo com worktree e contrato próprios por worker; cada Bolt ainda é integrado serialmente via `{CLI} sandbox integrate` após aprovação. Paralelize pesquisa, análise e revisão read-only sempre que fizer sentido.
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

## Resolução do CLI nos hooks Codex

Os hooks Codex localizam a raiz do repositório a partir do diretório atual e seguem a mesma seleção do CLI descrita acima:

1. Use `root/bin/mya` quando existir e for executável.
2. Sem esse binário, execute `go run ./cmd/mya` a partir da raiz do checkout `my-agents`.
3. Em projetos consumidores sem a fonte do harness, use o `mya` global encontrado no `PATH`.

Assim, a worktree do harness usa seu próprio código, enquanto projetos consumidores sem a fonte continuam usando a instalação global.

## Retomada e bloqueios

Use `{CLI} workflow status`, `{CLI} workflow list` e `{CLI} workflow next` para retomar após compactação ou reinício; o estado local é a fonte de fase, decisões, artefatos, findings e próxima ação. Se o runtime não puder criar contexto separado ou usar o sandbox requerido, pare Construction e explique o bloqueio. Se um dispatch falhar, não escreva o código inline como fallback. Se um resultado falhar, registre findings e volte ao papel correto em contexto novo. Mudanças materiais em requisitos ou Bolt retornam ao gate humano.
