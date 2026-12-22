# Status: Completed

Este plano foi concluído. Consulte o código, os testes e `docs/testing/live-cli-plan-usage.md` para o comportamento atual.

# Plano: perfil live `agent-workflow`

## Objetivo

Permitir evidência local, exata por commit e por perfil, para um cenário de workflow conduzido por Codex e AGY em fixtures temporárias. O cenário exige que cada CLI percorra Initialization e Inception até a solicitação de aprovação humana, sem produzir código nem aprovar em nome do usuário. O gate continua determinístico: só registra PASS depois que os dois CLIs completam o cenário e o estado/eventos do workflow satisfazem as asserções.

Mudanças em `agents/`, `skills/`, `rules/AGENTS.md` e no motor/contexto de workflow exigem esse perfil. Alterações documentais gerais continuam sem E2E live. `assets.go` exige ambos os perfis.

## Interface Contract

### Signatures

- `ValidateProfile(profile string) error` aceita `runtime-hooks` e `agent-workflow`.
- `PathForProfile(repoRoot, profile string) string` localiza o registro isolado do perfil.
- `make e2e-live PROFILE=<profile>` executa o cenário live nomeado; o padrão continua sendo `runtime-hooks`.
- `RequiredProfiles(paths []string) []string` retorna perfis suportados para os caminhos alterados.

### Types & Interfaces

- `e2evidence.Record` mantém um registro por perfil, sem prompts, saídas, traces ou credenciais.
- O cenário live usa CLIs oficiais, instalação local em fixtures temporárias e autenticação já configurada pelos mecanismos isolados existentes.

### Inputs

- Perfil explicitamente selecionado (`runtime-hooks` ou `agent-workflow`).
- Worktree limpa no commit que será evidenciado.
- Codex e AGY instalados e autenticados para a sessão de plano do usuário.

### Outputs

- Um arquivo de evidência ignorado pelo Git para cada perfil, cada qual vinculado a commit e árvore exatos.
- O cenário `agent-workflow` confirma por estado persistido que ambas as sessões chegaram a `awaiting_approval` em `inception-specification`, registraram os artefatos requeridos e não alteraram arquivos de código. O agente não pode aprovar; o driver do E2E não aprova neste cenário.
- O pre-push verifica cada perfil requerido e informa o comando exato para produzir a evidência ausente.

### Errors

- Perfil desconhecido, runtime ausente, autenticação indisponível, árvore suja, cenário live incompleto, transição/evento inesperado ou evidência stale bloqueiam o registro e o push.
- Não há fallback para outro perfil, API key ou aprovação simulada.

## Execution Wave

Um Bolt sequencial: ampliar o armazenamento e o despacho por perfil; implementar o cenário live real para ambos os CLIs; ajustar a mensagem do pre-push e a documentação. Target files: `internal/e2evidence/`, `cmd/mya/cmd_e2e_evidence.go`, `cmd/mya/cmd_e2e_evidence_test.go`, `cmd/mya/e2e_live_agent_workflow_test.go`, `internal/e2ehook/policy.go`, testes adjacentes, `Makefile`, `docs/testing/live-cli-plan-usage.md` e `README.md`.

## Verificação

- Happy path offline: ambos os perfis produzem e verificam evidências independentes no mesmo commit.
- Failure modes offline: evidência de um perfil não satisfaz o outro; perfil desconhecido, stale, sujo ou arquivo de evidência inseguro falham.
- Política: mudanças mistas requerem a união determinística dos perfis; somente docs gerais não requerem E2E live.
- Live, somente sob solicitação explícita do desenvolvedor: Codex e AGY produzem o estado de aprovação pendente esperado usando suas CLIs e sessões existentes.
- Gate local: `make test`, `make vet`, `mya guard --golden-rule --base main` e `git diff --check`.
