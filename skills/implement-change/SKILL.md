---
name: implement-change
description: Executa Bolts aprovados em worktrees e entrega evidências ao orquestrador.
---

# Implement Change

Após aprovação do plano do Bolt, coordene Construction. `implementer` escreve código; o orquestrador é interlocutor. Leia objetivo, critérios, bordas, alvos, checks e DoD. Mudança material exige novo gate.

## Ciclo por Bolt

1. Rode `{CLI} sandbox create <nome-curto>` na etapa autorizada; implemente só na worktree registrada e aprovada.
2. Em contexto novo, passe contrato, worktree e alvos ao `implementer`; peça mudança mínima, checks, resumo e bloqueios. Handoff: **8 arquivos, 12 KB**.
3. Durante Construction, o `implementer` pode preparar e commitar de forma autônoma dentro da própria worktree do Bolt usando `git add -- <alvos>`, `git rm -- <alvos>` e `git commit -m "mensagem" -- <alvos>`, confirmando worktree limpa antes de QA. Reporte `stage`, `outcome`, `context_id`. Se surgir arquivo fora de `target_files`, em `--two-decisions` amplie sem bloqueio via `{CLI} workflow amend-targets <id> --bolt <bolt> --add <caminho> --comment "<motivo>"` (registrado para revisão e gate final; limpa o fingerprint para repetir QA e review); no modo legado (`--two-decisions=false`), peça aprovação humana antes de alterar alvos.
4. Em contexto novo, passe contrato, bordas, diff e comandos ao `quality-engineer`, sem histórico privado. QA não edita código. Diff/handoff: **12 KB**; reporte `gate`, `verdict`, checks, sem fingerprint. Guard limita arquivos de teste.
5. Reporte QA para Review. Antes da conclusão do reviewer, execute no sandbox ativo e vincule ao workflow:

   ```sh
   {CLI} contract-integration-gate --workflow-id <id> --workflow-repo <caminho-absoluto-da-raiz> --repo <caminho-absoluto-da-worktree> --go-test-packages './...' --go-cover-packages './internal/...' --min-coverage 85 --json
   ```

   Go roda `go test -race` e calcula cobertura temporária. Outras stacks usam `--test-cmd '<cmd>'` com higiene e `coverage: null`. Gate vincula checks/commit/fingerprint; rejeita `--test-exit-code`, cobertura manual em Go e `--skip-hygiene`. PASS de agente fica `reported_unverified` até execução.
6. Em outro contexto, passe objetivo, contrato, diff, evidências e gate ao `reviewer` para buscar defeitos, riscos e mudanças fora do alvo.
7. Confira critérios e reporte `complete`, `needs-revision` ou `failed`. Falhas voltam ao implementer em contexto novo e repetem checks. Sem progresso ou escopo alterado, pause.
8. Entregue diff/evidências/findings e aguarde aprovação. Em `--two-decisions`, Inception aprova o plano e, após revisão, entregue SHA, diff, `target_amendments` (se houver) e evidências verificadas ao orquestrador para aprovação em Operation. Conflitos ou avanço da base/integração são resolvidos sempre dentro da sandbox do Bolt: execute `{CLI} sandbox sync --base <ref> --keep-conflict <bolt>`, resolva o conflito e faça commit na worktree do Bolt **primeiro**, depois re-execute QA, `contract-integration-gate` e revisão sobre o `HEAD` limpo e commitado, e só então re-execute `{CLI} sandbox integrate` (commitar após verificar avança o `HEAD` e causa `ErrStaleEvidence`). Mudança material de plano exige nova aprovação; resultado alterado exige checks repetidos.

## Contextos e isolamento

Passe objetivo, contexto aprovado, alvos e aceite. Implementação, QA e revisão usam contextos distintos.

- Em `feature` e `deep`, cada Bolt/escritor usa worktree separada; `implementer` e `quality-engineer` usam contextos independentes.
- Multi-Bolt: waves só com sandbox/contrato próprios e alvos disjuntos via `workflow next`; alvos sobrepostos serializam.
- Codex: contextos não isolam arquivos. Escrita paralela requer worktree distinta confirmada; sem worktree/cwd atribuível, use worktrees gerenciadas ou um implementer.
- AGY: escrita paralela exige Dynamic Workflow, `parallel()` e `workspace="branch"`. Sem índice compartilhado ou commits simultâneos; integre serialmente via `{CLI} sandbox integrate`.
- Confira diffs e gates no snapshot. Falha pausa integração; “done” não é evidência.
- Em `quick` no Codex, evite polling/fan-out sem ganho. Aguarde o trabalho iniciado; delegue tarefas independentes.

Branches, worktrees e commits são locais. Sem sandbox, informe bloqueio e pare.
