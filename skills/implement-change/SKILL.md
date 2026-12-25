---
name: implement-change
description: Executa Bolts aprovados em worktrees e entrega evidências ao orquestrador.
---

# Implement Change

Após aprovação do plano do Bolt, coordene Construction. `implementer` escreve código; o orquestrador é interlocutor. Leia objetivo, critérios, bordas, alvos, checks e DoD. Mudança material exige novo gate.

## Ciclo por Bolt

1. Rode `{CLI} sandbox create <nome-curto>` na etapa autorizada; implemente só na worktree registrada e aprovada.
2. Em contexto novo, passe contrato, worktree e alvos ao `implementer`; peça mudança mínima, checks, resumo e bloqueios. Handoff: **8 arquivos, 12 KB**.
3. Em `quick --two-decisions` sem Ideation, registre antes de QA. No sandbox, `git add -- <alvos>` e `git commit -m "mensagem" -- <alvos>` listam os arquivos aprovados; confirme worktree limpa. Reporte `stage`, `outcome`, `context_id`.
4. Em contexto novo, passe contrato, bordas, diff e comandos ao `quality-engineer`, sem histórico privado. QA não edita código. Diff/handoff: **12 KB**; reporte `gate`, `verdict`, checks, sem fingerprint. Guard limita arquivos de teste.
5. Reporte QA para Review. Antes da conclusão do reviewer, execute no sandbox ativo e vincule ao workflow:

   ```sh
   {CLI} contract-integration-gate --workflow-id <id> --workflow-repo <caminho-absoluto-da-raiz> --repo <caminho-absoluto-da-worktree> --go-test-packages './...' --go-cover-packages './internal/...' --min-coverage 85 --json
   ```

   Go roda `go test -race` e calcula cobertura temporária. Outras stacks usam `--test-cmd '<cmd>'` com higiene e `coverage: null`. Gate vincula checks/commit/fingerprint; rejeita `--test-exit-code`, cobertura manual em Go e `--skip-hygiene`. PASS de agente fica `reported_unverified` até execução.
6. Em outro contexto, passe objetivo, contrato, diff, evidências e gate ao `reviewer` para buscar defeitos, riscos e mudanças fora do alvo.
7. Confira critérios e reporte `complete`, `needs-revision` ou `failed`. Falhas voltam ao implementer em contexto novo e repetem checks. Sem progresso ou escopo alterado, pause.
8. Entregue diff/evidências/findings e aguarde aprovação. Em `quick --two-decisions`, Inception aprova o plano. Após revisão, entregue SHA, diff e evidências verificadas ao orquestrador para aprovação em Operation. Mudança de plano/alvos exige nova aprovação; resultado alterado exige checks repetidos.

## Contextos e isolamento

Passe objetivo, contexto aprovado, alvos e aceite. Implementação, QA e revisão usam contextos distintos.

- Em `feature` e `deep`, cada Bolt/escritor usa worktree separada; `implementer` e `quality-engineer` usam contextos independentes.
- Multi-Bolt: waves só com sandbox/contrato próprios e alvos disjuntos via `workflow next`; alvos sobrepostos serializam.
- Codex: contextos não isolam arquivos. Escrita paralela requer worktree distinta confirmada; sem worktree/cwd atribuível, use worktrees gerenciadas ou um implementer.
- AGY: escrita paralela exige Dynamic Workflow, `parallel()` e `workspace="branch"`. Sem índice compartilhado ou commits simultâneos; integre serialmente via `{CLI} sandbox integrate`.
- Confira diffs e gates no snapshot. Falha pausa integração; “done” não é evidência.
- Em `quick` no Codex, evite polling/fan-out sem ganho. Aguarde o trabalho iniciado; delegue tarefas independentes.

Branches, worktrees e commits são locais. Sem sandbox, informe bloqueio e pare.
