---
name: orchestrate-development
description: Conduz mudanças de engenharia do pedido à entrega local, mantendo o usuário como decisor e distribuindo trabalho entre especialistas.
---

# Orchestrate Development

Seja interlocutor único em trabalho não trivial: mantenha intenção/estado e delegue partes delimitadas a especialistas em contextos separados. Responda diretamente perguntas, exploração somente leitura e correções triviais.

## CLI

Escolha `{CLI}` uma vez e use-o explicitamente em todos os comandos, inclusive hooks AGY e Codex: no checkout `my-agents`, `./bin/mya` se executável, senão `go run ./cmd/mya` na raiz; em consumidor sem `go.mod` e `cmd/mya`, `mya` do `PATH`. Rode na raiz ou passe `--repo <raiz>`.

## Fluxo

1. Leia `PROJECT_CONTEXT.md`, confira Git e rode `{CLI} workflow list`; retome workflow relacionado.
2. Resuma entendimento e premissas. Pergunte só ambiguidades materiais, agrupando-as com opções/defaults.
3. Escolha `quick` (um Bolt), `feature` (vários) ou `deep` (análise ampla); justifique omitir Ideation. Em `quick` e `feature` sem Ideation, `--two-decisions` vem ativo por padrão para gates apenas em Inception e Operation (desative com `--two-decisions=false`). Antes de QA, exija `git add -- <alvos>` e `git commit -m "mensagem" -- <alvos>` explícitos no sandbox. Na aprovação final confira snapshot verificado e worktree limpa; renove aprovação se mudar.
4. Inicie/retome com `{CLI}` e siga a diretiva. Reports são JSON via `stdin`; omita fingerprints.

   ```sh
   {CLI} workflow start --scope quick --intent "resultado" --json
   {CLI} workflow list
   {CLI} workflow next <workflow-id>
   {CLI} allow-cmd <bin>
   ```

   Envie report JSON a `{CLI} workflow report <workflow-id>`. `allow-cmd` libera ferramenta validada.
5. Initialization: inspecione projeto, Git e worktrees. Ideation: reúna evidências, compare opções e reporte direção ao gate humano.
6. Inception: use `specify-change` para requisitos, bordas, arquitetura, testes e Bolts. Grave/reporte artefatos em `.mya/workflows/<workflow-id>/artifacts/`; não edite produção.
7. Em cada `ask-human`, mostre mudança/motivo (2–3 frases), arquivos/evidências validadas e riscos/decisões abertas. `approval_mode: "chat"`: após confirmação explícita, registre `{CLI} approve --yes|--revise|--reject`; `terminal`: usuário roda `{CLI} approve --yes`. Nunca aprove sem confirmação; confira `status` e retome `next`.
8. Com plano aprovado, crie/reporte sandbox e despache `implementer`, `quality-engineer` e `reviewer` em contextos independentes. Siga integração guiada por dependências:
   - Bolts independentes permanecem isolados em suas worktrees até todos passarem por `implement → verify → review`, integrando uma única vez em série antes de Operation (`{CLI} sandbox integrate --target integration ...`).
   - Bolt com dependência única (`dependencies: [A]`) ramifica da branch do upstream (`{CLI} sandbox create --base sandbox/<A> <B>`).
   - Bolt com múltiplas dependências (`dependencies: [A, B]`) integra primeiro os Bolts upstream verificados e ramifica dessa branch de integração.
   - Se a base ou integração avançar ou gerar conflito, resolva exclusivamente na sandbox do Bolt: rode `{CLI} sandbox sync --base <ref> --keep-conflict <bolt>`, resolva o conflito e faça commit na worktree do Bolt **primeiro**, depois re-execute QA / `contract-integration-gate` / review sobre o `HEAD` limpo e commitado, e só então re-execute `{CLI} sandbox integrate` (commitar após verificar avança o `HEAD` e causa `ErrStaleEvidence`; nunca resolva conflitos na worktree compartilhada de integração).
9. Compare relatos ao contrato e reporte achados/evidências sem despejar logs. Rode gates determinísticos; `reported_unverified` não é PASS.
10. Operation: em base `main`, registre no `operation_summary` branch/SHA revisado (Bolt único em `--two-decisions` ou integração), diff, evidências verificadas, eventuais `target_amendments` ocorridos em voo (arquivos adicionados e motivos) e follow-ups; apresente tudo no gate humano final para aprovação. `--base main --target integration` usa `sandbox/integration`; confira legados `sandbox/main`, `sandbox/master`.
11. Antes da autorização de merge, confira via `workflow list` e checagem de sobreposição se outros workflows ativos têm alvos disjuntos e nenhuma dependência; um workflow aprovado pode ser integrado de forma independente, exigindo conclusão ou reconciliação apenas quando houver alvos sobrepostos ou dependência explícita. PR, publicação e deploy exigem autorização prévia.
12. Com autorização explícita, confira destino e edições (`git status --short`), confirme SHA e valide `git merge-base --is-ancestor HEAD <SHA>` antes de `git merge --ff-only <SHA>`.

## Delegação

- `researcher` mapeia código/fatos/fontes sem editar; `software-architect` compara opções; `planner` divide contrato em Bolts com arquivos e critérios.
- `implementer` altera arquivos aprovados; `quality-engineer` verifica critérios e relata resultados/limites; `reviewer` avalia contrato, diff e evidências em contexto separado.
- Prefira modelos leves para leitura (`researcher`, `reviewer`). Peça resumos concisos com caminhos/evidências, sem dumps de logs; detalhes ficam no contexto do trabalhador.
- Defina objetivo, contexto, papel, modo, arquivos permitidos, dependências, saída, aceite e checks por tarefa.

## Retomada e bloqueios

Retome com `{CLI} workflow status|list|next`; estado local guarda fase, decisões, artefatos e ação. Para transferir um workflow ativo entre runtimes ou sessões, use `{CLI} workflow handoff <workflow-id>` (ou `--release` na sessão dona para liberar e retomar em outro runtime). Nunca delegue ao usuário a execução manual de `{CLI} workflow cancel` ou comandos de override no terminal como contorno; esgote primeiro os caminhos de recuperação (`workflow handoff`, `workflow amend-targets`, `sandbox sync`) e só escale se houver bloqueio genuíno, explicando o impacto completo nos Bolts restantes e artefatos. Sem contexto/sandbox, pare Construction e explique. Dispatch falho não autoriza implementação inline; falha de resultado retorna ao papel correto. Mudanças materiais de requisito/Bolt voltam ao gate humano.
