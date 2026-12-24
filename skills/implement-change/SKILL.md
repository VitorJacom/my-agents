---
name: implement-change
description: Executa Bolts já aprovados em worktrees isoladas, despacha implementação e qualidade em contextos separados e devolve evidências e findings ao orquestrador.
---

# Implement Change

Use somente quando o workflow confirmar que Inception e o plano do Bolt atual foram aprovados. Esta skill coordena Construction; o papel `implementer` escreve o código. Ela não substitui `orchestrate-development` como interlocutor do usuário.

## Ciclo por Bolt

1. Leia o Bolt e suas aprovações do estado local. Confirme objetivo, regra de domínio, critérios, bordas, dependências, arquivos-alvo, evidência de teste e Definition of Done. Se houver alteração material, retorne a especificação ao gate humano.
2. Crie a worktree pelo comando `{CLI} sandbox create <nome-curto>` na etapa autorizada. Reporte o caminho retornado; o engine só libera implementação em uma worktree Git existente, registrada e aprovada.
3. Despache `implementer` em contexto novo com o contrato, a worktree e somente os arquivos-alvo necessários. O implementer faz a menor mudança que satisfaz os critérios, executa os checks permitidos e informa um identificador de contexto, resumo, arquivos alterados, evidências e bloqueios.
4. Em `quick --two-decisions`, sem Ideation, instrua o implementer a registrar a mudança antes do report e de QA. Use `git add -- <alvos>` e `git commit -m "mensagem" -- <alvos>` no sandbox, listando explicitamente os arquivos alterados entre os alvos aprovados em ambos os comandos. Confira a worktree limpa e preserve o snapshot verificado até a aprovação final.

   Reporte a conclusão ao workflow com `stage`, `outcome` e `context_id`. O engine calcula e vincula o snapshot de implementação ao sandbox; omita fingerprints. Não aceite um report de QA como prova do que foi executado.
5. Despache `quality-engineer` em contexto novo, sem histórico privado do implementer. Entregue critérios aprovados, bordas, diff/sandbox e comandos de verificação. QA verifica o comportamento a partir do contrato, relata saída e limites, e não altera implementação. A evidência reportada inclui `gate`, `verdict` e `checks` executados; omita `fingerprint`, que o engine associa ao snapshot atual. O guard define quais arquivos de teste podem ser escritos.
6. Reporte o resultado de QA para avançar o workflow à etapa Review. Antes de reportar a conclusão do reviewer, execute o gate determinístico no sandbox ativo e vincule o resultado ao workflow:

   ```sh
   {CLI} contract-integration-gate --workflow-id <id> --workflow-repo <caminho-absoluto-da-raiz> --repo <caminho-absoluto-da-worktree> --go-test-packages './...' --go-cover-packages './internal/...' --min-coverage 85 --json
   ```

   Para projetos Go, use `--go-test-packages` e `--go-cover-packages`: o gate executa `go test -race` na worktree e calcula a cobertura de um perfil temporário. Para outras stacks, use `--test-cmd '<cmd>'` para executar o comando real com higiene e `coverage: null`. Em ambos os modos, o gate vincula checks, commit e fingerprint ao workflow e rejeita `--test-exit-code`, `--coverage` manual em Go e `--skip-hygiene`. Um PASS relatado por agente continua `reported_unverified` até essa execução.
7. Despache `reviewer` em outro contexto novo com objetivo, contrato, diff e evidências, incluindo o resultado do gate já persistido. O reviewer procura defeitos, critérios faltantes, riscos de integração e mudanças fora do alvo. Seu veredito é uma revisão independente, não um gate LLM.
8. Integre os relatos curtos, confira os critérios e reporte `complete`, `needs-revision` ou `failed` ao engine. Se QA, gate ou revisão encontrar falhas, devolva os achados ao implementer em contexto novo e reexecute verificações. Se não houver progresso ou o escopo precisar mudar, pause e peça decisão ao usuário.
9. Mostre diff, evidências e findings ao usuário. No fluxo habitual, aguarde a aprovação explícita do Bolt antes de prosseguir. Com `quick --two-decisions`, a aprovação em Inception cobre o plano completo do único Bolt. Após revisão, entregue ao orquestrador o SHA do sandbox, o diff e as evidências verificadas para o resumo e a aprovação final em Operation. Se o plano ou os alvos mudarem, peça nova aprovação do plano. Se o resultado mudar, repita as verificações e a aprovação final.

## Contexto e execução

Cada especialista recebe uma tarefa bounded com objetivo, contexto aprovado, modo read/write, arquivos permitidos, dependências, saída e aceite. Use os mecanismos nativos de subagentes de Codex ou AGY. Não misture implementação, QA e revisão no mesmo contexto.

### Paralelismo por runtime

- O engine suporta dispatch de wave multi-bolt quando `workflow next` expõe múltiplos Bolts disjuntos com sandbox e contrato próprios por worker (`(workflow_id, bolt_id, cwd, target)`).
- Para trabalho read-only, Codex pode usar subagentes em paralelo; seus contextos separados reduzem poluição de contexto, mas não provam isolamento de arquivos.
- No AGY, escrita paralela exige Dynamic Workflow com `parallel()` e `workspace="branch"` para cada worker.
- No Codex, escrita paralela só fica habilitada se cada worker tiver um checkout/worktree distinto confirmado. Se o cliente não permitir atribuir worktree/cwd a cada subagente, use chats separados em worktrees gerenciadas pelo Codex ou mantenha um único implementer ativo.
- Cada contrato de wave fixa `bolt_id`, dependências, `target_files`, worktree, aceite e schema de resultado. `target_files` sobrepostos são serializados antes do dispatch. Escritores não compartilham índice Git nem fazem merge/commit simultâneo; a integração ocorre serialmente via `{CLI} sandbox integrate`.
- Ao fim de uma wave, colete todos os resultados estruturados; uma falha pausa a integração da wave. Confira cada diff contra seu contrato, integre serialmente e execute gates no snapshot combinado. Não aceite a palavra “done” como evidência.

Branches, worktrees e commits são locais ao ciclo. Não abra PR, sincronize tracker, publique ou faça deploy automaticamente. Se um runtime não disponibilizar a separação ou o sandbox exigido, reporte o bloqueio ao orquestrador e pare.
