# Contribuindo com my-agents (`mya`)

Obrigado por contribuir. Mantenha as mudanças focadas, compatíveis com a estrutura existente e alinhadas aos invariantes de [PROJECT_CONTEXT.md](PROJECT_CONTEXT.md).

## Pré-requisitos

- Go `>= 1.22`
- Git

## Verificação local

Execute os comandos aplicáveis antes de abrir um pull request:

```bash
make vet          # go vet ./...
make test         # testes com -race em ./... e cobertura agregada >= 85% em ./internal/...
make demo         # build e cenários de verificação isolados do harness
go test -race ./... # testes Go diretamente, sem o gate de cobertura
```

## Invariantes de arquitetura

`arch_test.go`, executado por `make test`, verifica invariantes como:

- **Somente biblioteca padrão:** `go.mod` não declara dependências externas.
- **Sem `os.Exit` em `internal/`:** retorne erros; o encerramento do processo pertence a `cmd/mya/`.
- **Regras e documentos enxutos:** `rules/AGENTS.md`, `agents/*/agent.md` e `skills/*/SKILL.md` devem permanecer entre 800 B e 8 KB.
- Inventários canônicos de `agents/` e `skills/`, isolamento de `MYA_DEV_MODE` em `internal/cli/` e ausência de diretórios legados `scripts/` e `archive/` na raiz.

## Golden Rule

Durante trabalho de funcionalidade, não altere testes protegidos (`internal/**/*_test.go` por padrão, ou conforme `protected_tests` em `.mya.json`). O guard aplica essa regra com `mya guard --golden-rule`. Para uma refatoração intencional de testes, use explicitamente:

```bash
MYA_ALLOW_TEST_EDIT=1 <comando>
```

## Hook opcional de pre-push e E2E live

Para executar localmente a verificação E2E antes do push, configure o hook somente neste clone:

```bash
make install-e2e-hook
make remove-e2e-hook
```

Os perfis live são opcionais e necessários apenas para mudanças nos caminhos de runtime, workflow ou prompts:

```bash
make e2e-live PROFILE=runtime-hooks
make e2e-live PROFILE=agent-workflow
```

Consulte [docs/testing/live-cli-plan-usage.md](docs/testing/live-cli-plan-usage.md) para o escopo, uso e requisitos de evidência de cada perfil.

## Observabilidade

`mya audit` registra decisões locais e oferece comandos para consultar resumos, eventos e pontos cegos. Consulte `mya audit help` para as ações disponíveis.

## Commits e pull requests

- Escreva mensagens de commit em inglês usando [Conventional Commits](https://www.conventionalcommits.org/), por exemplo `feat: add workflow summary` ou `docs: clarify local checks`.
- Preencha [.github/PULL_REQUEST_TEMPLATE.md](.github/PULL_REQUEST_TEMPLATE.md), incluindo resultados de verificação e o estado da evidência E2E.
- Preserve os invariantes de [PROJECT_CONTEXT.md](PROJECT_CONTEXT.md): núcleo sem dependências externas, execução local e sem integração com serviços externos, e regras/agentes/skills independentes de domínio.

### Checklist de PR

- [ ] A mudança tem escopo claro e está alinhada com os invariantes do projeto.
- [ ] Executei as verificações aplicáveis e registrei os resultados no PR.
- [ ] Não alterei testes protegidos sem usar o bypass explícito da Golden Rule.
- [ ] Registrei o perfil e a evidência E2E, ou expliquei por que não se aplicam.
- [ ] Atualizei a documentação relacionada, quando necessário.
