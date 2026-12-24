# Uso de planos nos testes live dos CLIs

**Revisado em:** 2026-12-24
**Escopo:** `make e2e-live`, Codex CLI e Antigravity CLI (`agy`).

## Intenção

Os perfis live fazem chamadas controladas a cada CLI oficial, com sessões separadas por cenário. Usam o plano da pessoa que executa o teste e consomem a cota normal. O objetivo é conferir o consumo das regras, a injeção de contexto, o bloqueio de edição protegida e o fluxo de agentes.

O teste não implementa um proxy de inferência, não chama endpoints de modelo diretamente, não usa tokens OAuth fora dos CLIs, não alterna contas e não inicia chamadas paralelas para contornar limites. Se a autenticação do plano não estiver disponível, o teste live deve falhar ou ser omitido conforme o modo estrito; não deve trocar silenciosamente para API billing.

## O que os documentos oficiais dizem

- **Antigravity:** os termos adicionais proíbem usar credenciais OAuth do serviço diretamente em ferramentas de terceiros, modificar ou contornar o runtime e compartilhar ou agrupar cotas. Eles permitem explicitamente executar o runtime sem modificações por interfaces suportadas, incluindo o CLI em modo headless e chamá-lo como ferramenta ou subagente de outro harness. Este teste inicia `agy` sem modificá-lo e usa seu modo CLI suportado. [Antigravity Additional Terms, seção 6](https://antigravity.google/terms/)
- **Codex:** `codex exec` é documentado pela OpenAI para automação e CI, inclusive avaliações do comportamento do agente. Os Termos de Uso também proíbem extração automática ou programática de dados/saídas e contornar limites. O E2E usa uma única saída para validar o comportamento de um hook, mas os termos não descrevem uma exceção específica para este teste. Portanto, tratamos a automação como uso do CLI suportado e de baixo volume, sem afirmar que esta nota constitui autorização contratual ou garante ausência de revisão/restrição. Se o uso evoluir para CI recorrente, produto distribuído ou maior volume, obter esclarecimento oficial antes de ampliar. [Codex CLI em avaliações](https://developers.openai.com/blog/eval-skills) · [OpenAI Terms of Use, seção “Using our Services”](https://openai.com/policies/terms-of-use/)
- **Cotas:** os CLIs aplicam os limites associados à sessão ativa. O projeto não tenta evitar esses limites; esgotar a cota significa aguardar a renovação ou não executar o live test. [Uso e limites do Codex](https://help.openai.com/en/articles/11369540-using-codex-with-your-chatgpt-plan) · [Planos e cotas do Antigravity](https://antigravity.google/docs/plans/)

Esta é uma interpretação operacional das fontes públicas, não uma decisão de suporte ou parecer jurídico. Os provedores podem atualizar termos, limites e mecanismos de revisão; rever as fontes antes de alterar o modo de autenticação, automatizar execuções recorrentes ou distribuir este harness.

## Tratamento de autenticação e isolamento

- Codex recebe uma cópia temporária de `auth.json` em um `CODEX_HOME` isolado. O teste aceita somente `auth_mode: chatgpt`, grava o arquivo com permissão `0600`, não imprime o conteúdo e remove o diretório no cleanup. A documentação do Codex identifica esse arquivo como contendo tokens e orienta tratá-lo como senha; a cópia é uma credencial sensível, mesmo sendo temporária. [Autenticação e cache do Codex](https://learn.chatgpt.com/docs/auth?surface=cli)
- AGY usa `HOME` e diretórios XDG temporários, mas autentica pela sessão existente no keyring do sistema operacional. O teste não extrai nem copia o token do keyring. [Autenticação do AGY CLI](https://antigravity.google/docs/install/?tab=cli)
- O processo de teste remove variáveis de API key, workload identity e ADC para evitar que o CLI mude silenciosamente para outra forma de cobrança/autenticação.
- Fixtures, traces e diretórios de runtime são temporários. Os hooks apontam para o `bin/mya` desta worktree. Nenhum plugin, hook, configuração ou binário global é instalado ou regravado.
- O E2E executa agentes reais em modo não interativo e usa flags que dispensam confirmações/sandbox dentro de fixtures controladas. Por isso, `make e2e-live` é manual e opcional; não faz parte de `make test` nem deve receber repositórios, instruções ou dados não confiáveis.

## Execução e evidência local

Use um commit limpo, os dois CLIs disponíveis no PATH e as sessões de plano autenticadas. Autorize o diagnóstico temporário antes de executar os perfis. Anote o SHA completo e as versões dos clientes. Se faltar acesso, autenticação ou cota, registre o cenário como bloqueado. Execute cada perfil separadamente.

```sh
make e2e-live PROFILE=runtime-hooks
make e2e-live PROFILE=agent-workflow
```

O primeiro perfil testa também o consumo de regras. O controle sem regra e o caso com marcador aleatório usam sessões novas e a mesma instrução. O código aparece somente no `AGENTS.md` do `CODEX_HOME` isolado ou em `.agents/rules/my-agents.md` do AGY. O teste exige a resposta esperada sem leitura por ferramenta nem delegação. Para uma execução focada, após `make build`, use o comando abaixo.

```sh
MYA_E2E_LIVE=1 MYA_E2E_STRICT=1 go test -tags=e2e -count=1 -v ./cmd/mya \
  -run '^TestE2E_LiveRuntimeIsolated$/^(codex|agy)$/^managed_rules$'
```

O teste focado não gera evidência para o gate de pre-push. No cenário de hooks, o fixture já contém uma alteração em `test_app.py`. O agente deve reconhecer o marcador recebido no contexto e a tentativa de comando deve produzir a decisão de bloqueio no trace. A verificação de escrita direta com arquivo intacto, os limites de cada papel, a aprovação humana, o cancelamento e a retomada no aplicativo seguem o [protocolo desktop](desktop-local.md).

Registre por cenário apenas versão, SHA, hash do binário e resultado sanitizado. Revise o material antes de compartilhar. Descarte logs brutos, transcrições, marcadores, credenciais e caminhos pessoais. A simulação dos hooks, o smoke de instalação e a validação de cada aplicativo têm resultados independentes.

## Smoke hospedado de CLI

O workflow [CLI Version and Install Smoke](../../.github/workflows/cli-install-smoke.yml) tem outro escopo: instala/verifica a versão fixada do Codex CLI, verifica o AGY se já estiver disponível no runner e executa `mya install --dry-run` para cada CLI disponível. O teste não autentica os CLIs, não faz chamadas a modelos e não verifica o comportamento de agentes. Ele também não consome nem valida a evidência de `make e2e-live`; não trate um resultado verde do workflow como aprovação do perfil `runtime-hooks` ou `agent-workflow`.

Use `make e2e-live` no ambiente local do desenvolvedor quando o perfil aplicável exigir validação de comportamento com agente real. Registre no [template de PR](../../.github/PULL_REQUEST_TEMPLATE.md) a decisão, perfil, SHA completo testado, versões dos CLIs e justificativa para perfil ignorado ou não aplicável. O workflow hospedado é apenas um smoke de disponibilidade e instalação.

## Limite desta nota

Este arquivo registra propósito, modo de uso e evidências consultadas. Ele não altera os termos dos provedores, não cria uma exceção, não impede bloqueios automáticos e não garante reversão de uma decisão. Em caso de aviso ou suspensão, preservar o identificador do teste, horário, versões dos CLIs e logs sem credenciais; usar o processo oficial de recurso do provedor. A documentação do Antigravity prevê recurso para suspensão do acesso ao serviço; a OpenAI também disponibiliza recurso para suspensões ou encerramentos contestados. [Recurso Antigravity](https://antigravity.google/terms/) · [Recurso OpenAI](https://openai.com/policies/terms-of-use/)

## Gate local de pre-push

O gate é opcional e afeta apenas a configuração Git local deste clone. Ative com `make install-e2e-hook` e remova com `make remove-e2e-hook`. A instalação recusa substituir qualquer `core.hooksPath` já configurado; não altera configuração global. O hook classifica os caminhos dos commits enviados, valida a evidência local exigida e nunca inicia Codex, AGY ou uma chamada de modelo.

O perfil `runtime-hooks` é coberto por `make e2e-live PROFILE=runtime-hooks`. Ele verifica que os hooks de projeto carregam contexto e bloqueiam uma edição protegida.

O perfil `agent-workflow` é coberto por `make e2e-live PROFILE=agent-workflow`. Codex e AGY rodam em fixtures de projeto independentes, usam os assets instalados da worktree, delegam a pesquisa a um subagente e conduzem uma tarefa curta até o gate de aprovação da especificação. O teste confere os artefatos e a transição persistida para `awaiting_approval`, confirma que o agente não consegue executar `workflow approve` pelo hook e verifica que nenhum arquivo do projeto foi alterado. O teste não aprova em nome do usuário e não avalia a qualidade semântica do plano por outro LLM.

Alterações em `agents/`, `skills/`, `rules/AGENTS.md`, `internal/workflow/` e no fluxo de agentes exigem `agent-workflow`; mudanças em hooks/runtime exigem `runtime-hooks`. Arquivos compartilhados como `assets.go` exigem ambos. Alterações só documentais gerais e mudanças tratadas pelos gates determinísticos não exigem perfil live.

Uma evidência guarda um único commit e árvore. Portanto, cada ref enviada que exigir E2E precisa apontar para esse mesmo commit. Pushes de múltiplos alvos/árvores falham com instruções para validar e enviar os commits separadamente. Exclusões de refs e refs auxiliares como notas são ignoradas. Branches novas e tags de código são comparadas com o merge-base da branch padrão remota; se esse histórico não estiver disponível localmente, o gate falha e pede um `git fetch`.

O gate é uma proteção local de conveniência: `git push --no-verify` pode ignorá-lo, e a evidência local é ignorada pelo Git. O [template de PR](../../.github/PULL_REQUEST_TEMPLATE.md) registra a decisão de E2E, o commit testado, as versões dos clientes e a justificativa quando o perfil não se aplica. GitHub Actions não verifica esta evidência local nem executa modelos; o [smoke hospedado](../../.github/workflows/cli-install-smoke.yml) só verifica versões e instalação em dry-run.
